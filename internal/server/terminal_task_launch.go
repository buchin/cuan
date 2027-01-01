package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	cuangit "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/mcp"
	projectpkg "github.com/buchin/cuan/internal/project"
	cuanPrompt "github.com/buchin/cuan/internal/prompt"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
	"github.com/buchin/cuan/internal/terminal"
)

type runTaskAgentPayload struct {
	RecoverySourceAttemptID string `json:"-"`
	// OwnerAuthorized is set only by orchestration that verified a later user
	// turn authorized this continuation.
	OwnerAuthorized bool `json:"-"`
	// ownerInteractive is set only by handleRunTaskAgent for direct Owner HTTP
	// launches, never by JSON input or background queue/Inbox dispatchers.
	ownerInteractive bool   `json:"-"`
	RequestID        string `json:"request_id"`
	Revision         string `json:"revision"`
	AgentID          string `json:"agent_id"`
	AccountID        string `json:"account_id,omitempty"`
	Prompt           string `json:"prompt"`
	Binary           string `json:"binary"`
	RunnerID         string `json:"runner_id,omitempty"`
	Cols             uint16 `json:"cols"`
	Rows             uint16 `json:"rows"`
}

// handleRunTaskAgent spawns an autonomous or interactive agent process bound to the task PTY.
// POST /api/v1/tasks/{id}/run-agent
func (s *Server) handleRunTaskAgent(w http.ResponseWriter, r *http.Request) {
	if !s.requireOAuthOwner(w, r) {
		return
	}
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		taskID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if taskID == "" {
		taskID = strings.TrimSpace(r.URL.Query().Get("task_id"))
	}
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}

	var payload runTaskAgentPayload
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 40000)).Decode(&payload); err != nil {
			respondJSONError(w, 400, "Invalid execution request")
			return
		}
	}
	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}
	payload.ownerInteractive = true
	s.runTaskAgent(w, r, taskID, payload, ownerID)
}

type taskLaunchFlight struct {
	OwnerID   string
	RequestID string
}

// respondExistingTaskLaunch makes a duplicate run request observe a live
// owner-bound attempt or durable launch instead of turning that race into a
// retryable error. It never creates an attempt or changes the launch.
func (s *Server) respondExistingTaskLaunch(w http.ResponseWriter, ctx context.Context, taskID, ownerID string) bool {
	if s.taskSvc == nil {
		return false
	}
	if detail, err := s.taskSvc.GetTaskDetail(ctx, taskID); err == nil && detail != nil && detail.LatestAttempt != nil {
		attempt := detail.LatestAttempt
		if !attempt.CancelRequested && attempt.CanceledAt == nil && (attempt.Status == task.AttemptStatusQueued || attempt.Status == task.AttemptStatusRunning) {
			if launches, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
				launch, launchErr := launches.LaunchForAttempt(ctx, attempt.ID)
				if launchErr == nil && launch != nil && launch.TaskID == taskID && launch.OwnerID == ownerID {
					status := "queued"
					if attempt.Status == task.AttemptStatusRunning {
						status = "started"
					}
					respondJSON(w, http.StatusAccepted, map[string]any{
						"status":     status,
						"task_id":    taskID,
						"launch_id":  launch.ID,
						"request_id": launch.RequestID,
						"attempt_id": attempt.ID,
						"reused":     true,
					})
					return true
				}
			}
		}
	}
	launch, err := s.taskSvc.LatestLaunch(ctx, taskID)
	if err != nil || launch == nil || (ownerID != "" && launch.OwnerID != ownerID) {
		return false
	}
	if launch.State == "stopped" {
		// A retry may arrive before the periodic Inbox recovery sweep. If the
		// durable launch stopped before reserving an attempt, validate its saved
		// owner approval and requeue that same launch now instead of returning a
		// misleading concurrent-launch error or asking for a duplicate task.
		if detail, detailErr := s.taskSvc.GetTaskDetail(ctx, taskID); detailErr == nil && detail != nil && s.recoverUnstartedInboxTask(ctx, detail, *launch) {
			launch, err = s.taskSvc.LatestLaunch(ctx, taskID)
			if err != nil || launch == nil || (ownerID != "" && launch.OwnerID != ownerID) {
				return false
			}
		}
	}
	switch launch.State {
	case "queued", "claimed":
		if !launch.ExpiresAt.After(time.Now()) {
			return false
		}
		respondJSON(w, http.StatusAccepted, map[string]any{
			"status":    launch.State,
			"task_id":   taskID,
			"launch_id": launch.ID,
			"reused":    true,
		})
		return true
	case "started":
		respondJSON(w, http.StatusAccepted, map[string]any{
			"status":    launch.State,
			"task_id":   taskID,
			"launch_id": launch.ID,
			"reused":    true,
		})
		return true
	default:
		return false
	}
}

// Shared launch path: HTTP owner authentication stays in the public wrapper.
// Internal callers must obtain owner and task scope from a persisted inbox request.
func (s *Server) runTaskAgent(w http.ResponseWriter, r *http.Request, taskID string, payload runTaskAgentPayload, ownerID string) {
	if ownerID == "" || s.terminalManager == nil {
		respondJSONError(w, 503, "Execution is unavailable")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), inboxWorkRouteKey{}, true))
	payload.AgentID = strings.TrimSpace(payload.AgentID)
	if s.agentRepo != nil {
		if db.ResolveAgentAlias(payload.AgentID) == db.AgentIDCuan || payload.AgentID == "" {
			if public, err := s.agentRepo.GetAgentByID(r.Context(), db.AgentIDCuan); err == nil && public != nil {
				payload.AgentID = public.ID
			}
		}
	}
	payload.Prompt = strings.TrimSpace(payload.Prompt)
	payload.Revision = strings.TrimSpace(payload.Revision)
	// Handoff summary armed by a brain switch for this task's terminal;
	// peeked at prompt assembly and cleared only after a successful spawn.
	var handoffSummary string
	if len([]rune(payload.Revision)) > task.MaxTaskFeedbackRunes && !s.allowsSavedExecutionRevision(r.Context(), taskID, ownerID, payload.RequestID, payload.Revision) {
		respondJSONError(w, 400, "Revision feedback may contain up to 6000 characters")
		return
	}
	hashData, _ := json.Marshal([]string{payload.AgentID, payload.Prompt, payload.Revision, payload.Binary})
	requestHash := fmt.Sprintf("%x", sha256.Sum256(hashData))
	if s.taskSvc != nil && payload.RequestID != "" {
		previous, err := s.taskSvc.FindRequestAttempt(r.Context(), taskID, payload.RequestID, requestHash)
		if err != nil {
			code := 503
			if errors.Is(err, task.ErrInvalidTaskInput) {
				code = 400
			}
			if errors.Is(err, task.ErrRequestConflict) {
				code = 409
			}
			respondJSONError(w, code, err.Error())
			return
		}
		if previous != nil {
			result := map[string]any{"status": previous.Status, "attempt": previous, "task_id": taskID, "replayed": true}
			for _, h := range s.terminalManager.GetTaskHistory(taskID) {
				if h.AttemptID == previous.ID && h.Status == "running" {
					if live, ok := s.terminalManager.GetSession(taskID); ok && live.ID() == h.SessionID {
						result["session_id"] = live.ID()
						result["terminal_url"] = fmt.Sprintf("/api/v1/tasks/%s/terminal", taskID)
					}
				}
			}
			respondJSON(w, 200, result)
			return
		}
	}

	if _, busy := s.taskLaunches.LoadOrStore(taskID, taskLaunchFlight{OwnerID: ownerID, RequestID: payload.RequestID}); busy {
		if s.respondExistingTaskLaunch(w, r.Context(), taskID, ownerID) {
			return
		}
		if flight, ok := s.taskLaunches.Load(taskID); ok {
			if active, ok := flight.(taskLaunchFlight); ok && active.OwnerID == ownerID && payload.RequestID != "" && active.RequestID == payload.RequestID {
				// The first handler owns the process-local start lock before it has
				// persisted its durable launch. A same-owner duplicate is therefore
				// already being prepared, not a rejected task. Acknowledge that
				// in-flight work so callers do not retry by creating another task.
				response := map[string]any{"status": "starting", "task_id": taskID, "reused": true}
				if payload.RequestID != "" {
					response["request_id"] = payload.RequestID
					response["launch_id"] = task.LaunchID(taskID, payload.RequestID)
				}
				respondJSON(w, http.StatusAccepted, response)
				return
			}
		}
		respondJSON(w, 409, map[string]string{"error": taskSessionStartingLaunchError, "code": taskLaunchBusyCode})
		return
	}
	defer s.taskLaunches.Delete(taskID)
	if active, ownershipErr := s.terminalManager.TaskExecutionActive(taskID); ownershipErr != nil {
		respondJSONError(w, 503, "Could not verify the previous execution. No replacement was started.")
		return
	} else if active {
		respondJSON(w, 409, map[string]string{"error": taskActiveExecutionLaunchError, "code": taskExecutionActiveCode})
		return
	}
	if history := s.terminalManager.GetTaskHistory(taskID); len(history) > 0 && history[len(history)-1].Status == "running" {
		respondJSONError(w, 409, "This task already has an active session. Open its terminal.")
		return
	}
	var projID string
	taskCategory := task.ExecutionCategoryCode
	var tDetail *task.TaskDetailResponse
	if s.taskSvc != nil {
		if td, err := s.taskSvc.GetTaskDetail(r.Context(), taskID); err == nil && td != nil {
			tDetail = td
			projID = td.ProjectID
			if td.ExecutionCategory != "" {
				taskCategory = td.ExecutionCategory
			}
		}
	}
	if projID == "" && s.projectStudioRepo != nil {
		if pt, err := s.projectStudioRepo.GetTaskByID(r.Context(), taskID); err == nil && pt != nil {
			projID = pt.ProjectID
		}
	}
	cleanTaskTitle := ""
	if tDetail != nil {
		cleanTaskTitle = strings.TrimSpace(tDetail.Title)
	}
	if cleanTaskTitle == "" && s.projectStudioRepo != nil {
		if pt, err := s.projectStudioRepo.GetTaskByID(r.Context(), taskID); err == nil && pt != nil {
			cleanTaskTitle = strings.TrimSpace(pt.Title)
		}
	}
	isDedicatedTerminalTask := (cleanTaskTitle != "" && (strings.HasPrefix(cleanTaskTitle, "Terminal ") || strings.HasPrefix(cleanTaskTitle, "Terminal·") || strings.HasPrefix(cleanTaskTitle, "Terminal:") || strings.HasPrefix(cleanTaskTitle, "Terminal-") || strings.Contains(cleanTaskTitle, "Terminal ·"))) ||
		strings.HasPrefix(payload.Prompt, "Terminal")
	if isDedicatedTerminalTask && payload.ownerInteractive && projID != "" && terminal.ProjectSocketExists(projID, taskID) {
		respondJSONError(w, 409, "This task already has an active session. Open its terminal.")
		return
	}
	if !isDedicatedTerminalTask && projID != "" && s.isProjectLaneActive(r.Context(), projID, taskCategory, taskID) {
		status := task.TaskStatusQueued
		if s.taskSvc != nil {
			if _, err := s.taskSvc.UpdateTask(r.Context(), taskID, "runner", task.UpdateTaskRequest{Status: &status}); err != nil {
				log.Printf("[terminal-launch] task=%s set queued failed: %v", taskID, err)
			}
			if candidate, cErr := s.ensureTaskLaunchCandidate(r.Context(), taskID, payload.RequestID, ownerID, payload.AgentID, payload.Revision); cErr == nil && candidate != nil {
				if _, err := s.taskSvc.SaveLaunch(r.Context(), *candidate); err != nil {
					log.Printf("[terminal-launch] task=%s save launch candidate failed: %v", taskID, err)
				}
			}
		}
		if s.projectStudioRepo != nil {
			if err := s.projectStudioRepo.UpdateTaskStatus(r.Context(), taskID, "queued"); err != nil {
				log.Printf("[terminal-launch] task=%s sync studio status=queued failed: %v", taskID, err)
			}
		}
		respondJSON(w, http.StatusConflict, map[string]string{
			"error": "Another task is actively running in this project. This task is queued to run when it finishes.",
			"code":  "project_concurrency_busy",
		})
		return
	}
	agentID := strings.TrimSpace(payload.AgentID)
	if (agentID == "" || agentID == "default") && tDetail != nil {
		if tDetail.AssignedAgent != "" && tDetail.AssignedAgent != "default" {
			agentID = tDetail.AssignedAgent
		} else if tDetail.LatestAttempt != nil && tDetail.LatestAttempt.AgentName != "" && tDetail.LatestAttempt.AgentName != "default" {
			agentID = tDetail.LatestAttempt.AgentName
		}
	}
	if (agentID == "" || agentID == "default") && s.agentRepo != nil {
		if ags, e := s.agentRepo.ListAgents(r.Context(), db.AgentFilter{}); e == nil {
			for _, a := range ags {
				if a.Enabled && a.Status != "archived" && a.Status != "inactive" {
					agentID = a.ID
					break
				}
			}
		}
	}
	if agentID == "" || agentID == "default" {
		respondJSONError(w, http.StatusBadRequest, "Select a registered agent first")
		return
	}
	if s.agentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Agent registry unavailable")
		return
	}
	registeredAgent, err := s.runtimeAgent(r.Context(), agentID)
	if (err != nil || registeredAgent == nil) && s.agentRepo != nil {
		cleanID := strings.TrimPrefix(agentID, "@")
		if ag, e := s.agentRepo.GetAgentByID(r.Context(), "agent_"+cleanID); e == nil && ag != nil {
			registeredAgent = ag
			err = nil
		} else if ags, e := s.agentRepo.ListAgents(r.Context(), db.AgentFilter{}); e == nil {
			for _, a := range ags {
				if strings.EqualFold(a.ID, agentID) || strings.EqualFold(a.ID, "agent_"+cleanID) || strings.EqualFold(a.Name, agentID) || strings.EqualFold(strings.TrimPrefix(a.Name, "@"), cleanID) {
					agCopy := a
					registeredAgent = &agCopy
					err = nil
					break
				}
			}
			if registeredAgent == nil {
				for _, a := range ags {
					if a.Enabled && a.Status != "archived" && a.Status != "inactive" {
						agCopy := a
						registeredAgent = &agCopy
						err = nil
						break
					}
				}
			}
		}
	}
	if err != nil || registeredAgent == nil {
		respondJSONError(w, http.StatusNotFound, "Agent is not registered")
		return
	}
	if !registeredAgent.Enabled {
		if registeredAgent.Status == db.AgentStatusArchived && (isDedicatedTerminalTask || payload.AccountID != "") && s.agentRepo != nil {
			if cuanAgent, cErr := s.agentRepo.GetAgentByID(r.Context(), db.AgentIDCuan); cErr == nil && cuanAgent != nil && cuanAgent.Enabled {
				registeredAgent = cuanAgent
				agentID = cuanAgent.ID
			}
		}
		if !registeredAgent.Enabled {
			respondJSONError(w, http.StatusConflict, "Agent is disabled")
			return
		}
	}
	profileHome, err := s.ownedAgentProfileHome(r.Context(), ownerID, registeredAgent)
	if err != nil {
		if isDedicatedTerminalTask {
			profileHome = ""
			err = nil
		} else {
			respondJSONError(w, http.StatusConflict, err.Error())
			return
		}
	}
	expectedBinary := "agy"
	harness := db.NormalizeHarness(registeredAgent.Harness, registeredAgent.Provider)
	switch harness {
	case "claude":
		expectedBinary = "claude"
	case "codex":
		expectedBinary = "codex"
	case "grok":
		expectedBinary = "grok"
	case "commandcode":
		expectedBinary = "commandcode"
	case agent.HarnessOpenCode:
		expectedBinary = agent.HarnessOpenCode
	case "", "agy", "antigravity":
	default:
		respondJSONError(w, 409, "This agent type cannot run tasks")
		return
	}
	if payload.Binary != "" && payload.Binary != expectedBinary && !(expectedBinary == "agy" && payload.Binary == "antigravity") {
		respondJSONError(w, 400, "Use the agent type that matches its connection")
		return
	}
	payload.Binary = expectedBinary
	selectedModel := ""
	selectedAccountID := ""
	var selected *inboxAccountRoute
	routeNote := ""
	routeRelease := func() {}
	routeLaunched := false
	defer func() {
		if !routeLaunched {
			routeRelease()
		}
	}()
	// Execution admission asks the execution question (input-image reading);
	// a LiveInspection launch overrides it with the inspection classifier
	// just below.
	needsVision := s.taskExecutionRequiresVision(r.Context(), ownerID, tDetail, payload.Prompt, payload.Revision)
	if tDetail != nil && payload.RequestID != "" && s.taskSvc != nil {
		if launch, err := s.taskSvc.GetLaunch(r.Context(), task.LaunchID(taskID, payload.RequestID)); err == nil && launch != nil {
			if inspection, err := task.LiveInspectionForLaunch(&tDetail.Task, launch); err == nil && inspection != nil {
				needsVision = s.runnerClaimRequiresVision(r.Context(), &runner.ClaimTaskResponse{OwnerID: ownerID, LiveInspection: inspection}, tDetail, payload.Revision)
			}
		}
	}
	if !needsVision && tDetail != nil && tDetail.SourceRoomID != "" && s.projectStudioRepo != nil {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			if requests, e := store.ListInboxRequests(r.Context(), tDetail.SourceRoomID); e == nil {
				for _, q := range requests {
					if s.originMatchesTask(r.Context(), tDetail, q) && q.OwnerID == ownerID {
						for _, p := range s.inboxAttachmentPaths(r.Context(), q) {
							if isImageAttachmentNameOrType(p, "") {
								needsVision = true
								break
							}
						}
						break
					}
				}
			}
		}
	}
	nativePublicTask := !isDedicatedTerminalTask && expectedBinary == "agy" && registeredAgent.ID == db.AgentIDCuan && (payload.RunnerID == "" || payload.RunnerID == "cuan-runner")
	if nativePublicTask {
		// Admission must use the worker's selected-model and task-slot policy,
		// not the separate chat router's legacy model fallbacks. Release this
		// observation before publishing work so it cannot block the real worker.
		home, _, release, err := agent.LeaseHealthyBrainForTask(ownerID, nil, needsVision)
		if err != nil {
			respondJSON(w, 409, map[string]string{"error": agent.ErrBrainCapacity.Error(), "code": "provider_capacity"})
			return
		}
		release()
		profileHome = home
	} else if expectedBinary == "agy" {
		if payload.AccountID != "" {
			if targetAcct, aErr := agent.GetProviderAccount(ownerID, payload.AccountID); aErr == nil && targetAcct != nil && targetAcct.CredentialsPresent {
				if targetAcct.State == "quota_limited" && !strings.HasPrefix(targetAcct.ID, "byok_") && !agent.IsBYOKProvider(targetAcct.Provider) && !strings.EqualFold(targetAcct.Provider, agent.ProviderCommandCode) {
					usage := agent.FetchAccountModelUsage(r.Context(), ownerID, targetAcct.ID)
					if reconciled, recErr := agent.ReconcileQuotaLimitedFromUsage(ownerID, targetAcct.ID, usage); recErr == nil && reconciled != nil {
						targetAcct = reconciled
					}
				}
				if targetHome, hErr := agent.ProviderAccountHome(ownerID, targetAcct.ID); hErr == nil {
					targetModel := targetAcct.ModelID
					// A brain set to Auto (or pinned to an id its CLI no longer
					// serves) must launch Auto. Naming a retired id here sent it
					// to the CLI, which rejected the turn before inference started —
					// the same failure the Inbox path already had closed.
					if targetModel == "" || agent.IsRetiredModelID(targetModel) {
						targetModel = ""
					}
					if release, lErr := s.leaseProviderRoute(r.Context(), ownerID, registeredAgent, inboxAccountRoute{
						accountID: targetAcct.ID,
						home:      targetHome,
						model:     targetModel,
						provider:  targetAcct.Provider,
						primary:   true,
					}); lErr == nil {
						routeRelease = release
						selectedAccountID = targetAcct.ID
						selectedModel = targetModel
						profileHome = targetHome
						selected = &inboxAccountRoute{
							accountID: targetAcct.ID,
							home:      targetHome,
							model:     targetModel,
							provider:  targetAcct.Provider,
							primary:   true,
						}
					} else if isDedicatedTerminalTask {
						msg := "This AI brain is currently unavailable for a terminal session."
						code := "provider_unavailable"
						switch {
						case errors.Is(lErr, agent.ErrAccountBusy):
							msg = "This AI brain is currently busy in another session. Try again when it finishes."
							code = "provider_capacity"
						case accountQuotaWindowLive(targetAcct, time.Now()):
							msg = "This AI brain is currently waiting for capacity to reset."
							code = "provider_capacity"
						case targetAcct.State == "login_required" || targetAcct.State == "unavailable" || targetAcct.State == "setup_incomplete":
							msg = "Reconnect or check this AI brain before opening its terminal."
						}
						respondJSON(w, http.StatusConflict, map[string]string{"error": msg, "code": code})
						return
					}
				}
			}
		}
		if selected == nil {
			primary, _ := agent.ProviderAccountForConnection(ownerID, registeredAgent.ID, registeredAgent.ConnectionID)
			limited := accountQuotaWindowLive(primary, time.Now())
			routes := s.providerRoutes(r.Context(), ownerID, registeredAgent, profileHome, limited)
			// A route can only run on a CLI this launcher can start. A brain from
			// another provider without one must never be handed to the identity's
			// own binary with credentials it does not own.
			launchableRoutes := make([]inboxAccountRoute, 0, len(routes))
			for _, r := range routes {
				if strings.TrimSpace(r.provider) == "" || routeLaunchHarness(r.provider) != "" {
					launchableRoutes = append(launchableRoutes, r)
				}
			}
			routes = launchableRoutes
			if needsVision {
				visionRoutes := make([]inboxAccountRoute, 0, len(routes))
				for _, r := range routes {
					// A pooled route may name a brain from another harness, so the
					// vision check must use the CLI that will actually run it.
					routeHarness := routeLaunchHarness(r.provider)
					if routeHarness == "" {
						routeHarness = expectedBinary
					}
					if r.model == "" || agent.IsModelVisionCapable(routeHarness, r.model) {
						visionRoutes = append(visionRoutes, r)
					}
				}
				routes = visionRoutes
			}
			for i := range routes {
				release, err := s.leaseProviderRoute(r.Context(), ownerID, registeredAgent, routes[i])
				if err == nil {
					routeRelease = release
					selected = &routes[i]
					break
				}
			}
			if selected == nil && isDedicatedTerminalTask {
				if home, brain, rel, bErr := agent.LeaseHealthyBrainForTask(ownerID, nil, needsVision); bErr == nil && brain != nil {
					routeRelease = rel
					profileHome = home
					selectedModel = brain.ExecutionModelID()
					selectedAccountID = brain.ID
					selected = &inboxAccountRoute{
						accountID: brain.ID,
						home:      home,
						model:     selectedModel,
						provider:  brain.Provider,
						primary:   false,
					}
				}
			}
			if selected == nil {
				if isDedicatedTerminalTask {
					selected = &inboxAccountRoute{
						accountID: "",
						home:      "",
						model:     "",
						provider:  "shell",
						primary:   false,
					}
				} else {
					if len(routes) == 0 {
						msg := "No allowed account/model route is available. Check usage and fallback settings in Settings → Agents. The task has not started."
						code := "provider_unavailable"
						if needsVision {
							msg = fmt.Sprintf("Task requires image/visual inspection, but no vision-capable model route is available for agent %s.", registeredAgent.Name)
							code = "provider_vision_unsupported"
						}
						respondJSON(w, 409, map[string]string{"error": msg, "code": code})
						return
					}
					respondJSON(w, 409, map[string]string{"error": "All allowed AI account session slots are in use. The task has not started. Try again when a session finishes.", "code": "provider_capacity"})
					return
				}
			}
		}
		profileHome = selected.home
		selectedModel = selected.model
		selectedAccountID = selected.accountID
		source := "primary account"
		if !selected.primary {
			source = "allowed backup account"
		}
		model := selected.model
		if model == "" {
			model = "provider default"
		}
		provider := strings.TrimSpace(selected.provider)
		if provider == "" {
			provider = "provider default"
		}
		routeNote = fmt.Sprintf("Provider preflight selected %s; provider: %s; model: %s. Agent identity and task scope are unchanged.", source, provider, model)
	}
	// The public @cuan identity spans harnesses, so a pooled brain may belong to
	// another CLI than the identity's own. The harness that owns the selected
	// credentials must run the turn: launching agy with another brain's home and
	// model reports "not signed in" and burns the attempt without doing the work.
	if selected != nil {
		if routed := routeLaunchHarness(selected.provider); routed != "" && routed != expectedBinary {
			expectedBinary = routed
			payload.Binary = routed
		}
		if strings.TrimSpace(selected.model) != "" {
			selectedModel = selected.model
		}
		if strings.TrimSpace(selected.home) != "" {
			profileHome = selected.home
		}
	}
	var commandCodeKey string
	var harnessCustomKey string
	if expectedBinary == "claude" || expectedBinary == "codex" || expectedBinary == "grok" || expectedBinary == "commandcode" || expectedBinary == agent.HarnessOpenCode {
		var conn *db.AgentConnection
		if registeredAgent.ConnectionID != "" {
			conn, _ = s.agentRepo.GetConnectionByID(r.Context(), registeredAgent.ConnectionID)
		}
		if (conn == nil || conn.CredentialsEncrypted == "") && ownerID != "" {
			if userConn, err := s.agentRepo.GetConnectionByUserAndProvider(r.Context(), ownerID, expectedBinary); err == nil && userConn != nil && userConn.CredentialsEncrypted != "" {
				conn = userConn
			}
		}
		if conn != nil && conn.CredentialsEncrypted != "" {
			if key, err := agent.DecryptCredential(conn.CredentialsEncrypted); err == nil {
				harnessCustomKey = key
				if expectedBinary == "commandcode" {
					commandCodeKey = key
				}
			}
		}
		if harnessCustomKey == "" && s.AIProviderStore() != nil {
			if key, err := s.AIProviderStore().GetDecryptedAPIKey(expectedBinary); err == nil && key != "" {
				harnessCustomKey = key
			} else {
				switch expectedBinary {
				case "codex":
					if k, err := s.AIProviderStore().GetDecryptedAPIKey("openai"); err == nil && k != "" {
						harnessCustomKey = k
					}
				case "claude":
					if k, err := s.AIProviderStore().GetDecryptedAPIKey("anthropic"); err == nil && k != "" {
						harnessCustomKey = k
					}
				case "grok":
					if k, err := s.AIProviderStore().GetDecryptedAPIKey("xai"); err == nil && k != "" {
						harnessCustomKey = k
					}
				}
			}
		}
		selectedModel = registeredAgent.ModelID
		if idx := strings.Index(selectedModel, "#"); idx != -1 {
			selectedModel = selectedModel[idx+1:]
		}
		if selected != nil && strings.TrimSpace(selected.model) != "" {
			// A pooled route already carries the model its own account can serve;
			// the identity's model belongs to a different brain.
			selectedModel = selected.model
		}
		if selected == nil {
			// The brain settings page writes the model onto the provider
			// account, but the agent identity carries its own copy from
			// connect time. The two diverge the moment the owner changes the
			// brain's model: terminals kept launching the identity's stale
			// model (CommandCode stuck on its DeepSeek default after the
			// account was set to another model) while runner claims, which
			// lease the account, honored the new setting. The bound account
			// is the setting the owner actually edits, so it wins here too.
			if boundModel, bound := boundBrainModel(ownerID, registeredAgent); bound {
				selectedModel = boundModel
				if agent.IsRetiredModelID(selectedModel) {
					// A retired id must launch the CLI's Auto route, never be
					// pinned: the CLI rejects the turn before inference starts.
					selectedModel = ""
				}
			}
		}
		// A BYOK brain runs on the user's endpoint and chosen model. Prefer the
		// connection's own stored model so reconnects apply immediately.
		if harnessCustomKey != "" {
			if connCfg := s.AIProviderStore().GetConfig(expectedBinary); connCfg.DefaultModel != "" && (selectedModel == "" || selectedModel == "default") {
				selectedModel = connCfg.DefaultModel
			}
		}
	}
	if expectedBinary != "agy" && needsVision {
		if !agent.IsModelVisionCapable(expectedBinary, selectedModel) {
			fallbackID := strings.TrimSpace(registeredAgent.FallbackModelID)
			if idx := strings.Index(fallbackID, "#"); idx != -1 {
				fallbackID = fallbackID[idx+1:]
			}
			if fallbackID != "" && agent.IsModelVisionCapable(expectedBinary, fallbackID) {
				selectedModel = fallbackID
			} else {
				respondJSON(w, 409, map[string]string{
					"error": fmt.Sprintf("Task requires image/visual inspection, but agent %s (%s) does not support vision.", registeredAgent.Name, selectedModel),
					"code":  "provider_vision_unsupported",
				})
				return
			}
		}
	}
	agentName := registeredAgent.Name

	taskPrompt := strings.TrimSpace(payload.Prompt)
	workDir := ""
	sessionContext := ""
	var attachmentPaths []string
	taskFound := false
	sourceRoom := ""

	// 1. Check project tasks repository
	if s.projectStudioRepo != nil {
		if pt, err := s.projectStudioRepo.GetTaskByID(r.Context(), taskID); err == nil && pt != nil {
			taskFound = true
			if taskPrompt == "" {
				taskPrompt = pt.Description
				if taskPrompt == "" {
					taskPrompt = pt.Title
				}
			}
			pt.AssigneeID = &agentID
			pt.ExecutionStatus = "running"
			if err := s.projectStudioRepo.UpdateTask(r.Context(), pt); err != nil {
				log.Printf("[terminal-launch] task=%s update studio task failed: %v", taskID, err)
			}
			if err := s.projectStudioRepo.UpdateTaskExecution(r.Context(), taskID, "running", pt.AgentOutput); err != nil {
				log.Printf("[terminal-launch] task=%s update execution=running failed: %v", taskID, err)
			}
		}
	}

	// Canonical tasks persist an attempt before the process is launched.
	var attempt *task.TaskAttempt
	var detail *task.TaskDetailResponse
	if s.taskSvc != nil {
		var e error
		if detail, e = s.taskSvc.GetTaskDetail(r.Context(), taskID); e == nil && detail != nil {
			taskFound = true
			// A review produced by a successful attempt needs concrete feedback
			// before it can become a revision. If the latest execution itself
			// failed or was interrupted, however, the user is retrying that
			// execution and should not have to invent revision instructions.
			revision := strings.TrimSpace(payload.Revision)
			retryableFailure := detail.LatestAttempt != nil &&
				(detail.LatestAttempt.Status == task.AttemptStatusFailed ||
					detail.LatestAttempt.Status == task.AttemptStatusInterrupted ||
					detail.LatestAttempt.Status == task.AttemptStatusCanceled)
			if detail.Status == task.TaskStatusReview && revision == "" && !retryableFailure {
				respondJSONError(w, 400, "Describe the changes needed before starting a revision")
				return
			}
			if detail.Status == task.TaskStatusDone || detail.Status == task.TaskStatusCancelled || detail.Status == "canceled" {
				cleanTitle := strings.TrimSpace(detail.Title)
				if isDedicatedTerminalTask || strings.HasPrefix(cleanTitle, "Terminal") {
					doingStatus := task.TaskStatusDoing
					if _, err := s.taskSvc.UpdateTask(r.Context(), detail.ID, "runner", task.UpdateTaskRequest{Status: &doingStatus}); err != nil {
						log.Printf("[terminal-launch] task=%s reopen dedicated terminal to doing failed: %v", detail.ID, err)
					} else {
						detail.Status = task.TaskStatusDoing
					}
				} else if detail.Status == task.TaskStatusDone {
					respondJSONError(w, 409, "Reopen the completed task before starting a new session")
					return
				}
			}
			sourceRoom = detail.SourceRoomID
			if detail.SourceRoomID != "" {
				if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
					if requests, e := store.ListInboxRequests(r.Context(), detail.SourceRoomID); e == nil {
						for _, q := range requests {
							if s.originMatchesTask(r.Context(), detail, q) && q.OwnerID == ownerID {
								attachmentPaths = s.inboxAttachmentPaths(r.Context(), q)
								break
							}
						}
					}
				}
			}
			if detail.ProjectID != "" && s.projectSvc != nil {
				inspectionPath := ""
				var inspection *task.LiveInspectionIntent
				var inspectionErr error
				if strings.Contains(payload.Revision, "Cuan live-result inspection") {
					inspectionPath, inspection, inspectionErr = s.prepareLiveInspection(r.Context(), detail, payload.RequestID)
				}
				if inspectionErr != nil {
					code, status := "inspection_unavailable", http.StatusConflict
					if errors.Is(inspectionErr, cuangit.ErrVerificationTargetLacksSource) {
						// No snapshot can ever contain this source/target pair.
						code = "inspection_snapshot_unavailable"
					}
					if errors.Is(inspectionErr, cuangit.ErrRepositoryDownloadUnavailable) || errors.Is(inspectionErr, context.DeadlineExceeded) || errors.Is(inspectionErr, context.Canceled) {
						code, status = "repository_preparing", http.StatusServiceUnavailable
					}
					respondJSON(w, status, map[string]string{"error": inspectionErr.Error(), "code": code})
					return
				}
				if inspection != nil {
					workDir = inspectionPath
				} else {
					project, e := s.projectSvc.TaskContext(r.Context(), detail.ProjectID, detail.Instructions)
					if e != nil || project == nil {
						if e != nil {
							log.Printf("[RunTaskAgent] task=%s project=%s task context unavailable: %v", taskID, detail.ProjectID, e)
						} else {
							log.Printf("[RunTaskAgent] task=%s project=%s task context returned no project", taskID, detail.ProjectID)
						}
						respondJSONError(w, 409, "Task project is unavailable")
						return
					}
					if project.IsArchived && !projectpkg.IsSystemProjectID(project.ID) {
						respondJSONError(w, 409, "Restore the archived project before starting a task")
						return
					}
					if executionpolicy.StandaloneArtifactWork(detail.Instructions) {
						workDir, e = s.projectSvc.TaskExecutionWorkspace(r.Context(), taskID, detail.Instructions, project)
						if e != nil {
							respondJSONError(w, 503, "The task output workspace could not be prepared")
							return
						}
					} else if project.RepoURL != "" || project.LocalPath != "" {
						info, e := os.Stat(project.LocalPath)
						if project.RepoURL != "" && (project.LocalPath == "" || e != nil || !info.IsDir() || project.CloneStatus != "synced") {
							// Auto-sync repository workspace automatically before launching agent session
							if synced, syncErr := s.projectSvc.Sync(r.Context(), detail.ProjectID); syncErr == nil && synced != nil {
								project = synced
								info, e = os.Stat(project.LocalPath)
							}
						}
						if project.RepoURL == "" && (e != nil || !info.IsDir()) && project.LocalPath != "" {
							_ = os.MkdirAll(project.LocalPath, 0755)
							info, e = os.Stat(project.LocalPath)
						}
						if project.LocalPath == "" || e != nil || !info.IsDir() {
							respondJSONError(w, 409, "Project repository is not ready. Sync it before running the task.")
							return
						}
						if detail.LatestAttempt == nil || detail.LatestAttempt.ErrorMessage == "Project verification failed" {
							// A synced cache may predate later pushes. Refresh the bound
							// branch before the first attempt, and when recovering an old
							// verifier. This only moves refs; retained files stay intact.
							if e = s.projectSvc.RefreshExecutionBase(r.Context(), project); e != nil {
								respondJSON(w, 503, map[string]string{"error": e.Error(), "code": "repository_preparing"})
								return
							}
						}
						if isDedicatedTerminalTask {
							workDir, e = s.projectSvc.OwnerTerminalTaskExecutionWorkspace(r.Context(), taskID, detail.Instructions, project)
						} else {
							workDir, e = s.projectSvc.TaskExecutionWorkspace(r.Context(), taskID, detail.Instructions, project)
						}
						if errors.Is(e, projectpkg.ErrExecutionWorkspaceMissing) {
							workDir, e = s.projectSvc.ReconstructTaskExecutionWorkspace(r.Context(), taskID, project)
						}
						if e != nil {
							if errors.Is(e, cuangit.ErrRepositoryDownloadUnavailable) {
								respondJSON(w, 503, map[string]string{"error": e.Error(), "code": "repository_preparing"})
								return
							}
							respondJSONError(w, 409, e.Error())
							return
						}
					}
				}
			}

			if taskPrompt == "" {
				taskPrompt = executionpolicy.NormalizeManagedInstructions(detail.Instructions)
				if taskPrompt == "" {
					taskPrompt = detail.Title
				}
			}
			var criteria strings.Builder
			for _, item := range detail.DoDChecklist {
				fmt.Fprintf(&criteria, "- %s\n", item.Text)
			}
			sessionContext = fmt.Sprintf("## Bound task\nTask: %s\nTitle: %s\n", taskID, detail.Title)
			for _, section := range []struct{ label, text string }{
				{"Human instructions", executionpolicy.NormalizeManagedInstructions(detail.Instructions)}, {"Acceptance criteria", criteria.String()}, {"Previous work summary", detail.Summary},
				{"Previous completion notes", detail.CompleteNote}, {"Revision feedback", revision},
			} {
				if strings.TrimSpace(section.text) != "" {
					sessionContext += "\n## " + section.label + "\n" + section.text + "\n"
				}
			}
			sessionContext += taskRecoveryContext(detail)
			sessionContext += projectpkg.WorkspaceReconstructionContext(workDir)
			if revision != "" {
				taskPrompt = revision
			}
			runnerID := strings.TrimSpace(payload.RunnerID)
			storagePath := workDir
			if storagePath == "" && s.cfg != nil {
				storagePath = s.cfg.WorkspacesDir
			}
			if taskStorageCritical(getSystemResources(storagePath)) {
				s.requestStorageMaintenance()
				respondJSON(w, 503, map[string]string{"code": "execution_storage", "error": "Server storage is temporarily full. Saved work will continue after space is available."})
				return
			}
			if runnerID == "" {
				if isDedicatedTerminalTask || agentID == "agent_lifecycle" || agentID == "agent_queued" || (detail != nil && strings.HasPrefix(detail.Title, "Terminal")) {
					runnerID = "local_terminal"
				} else {
					runnerID = "cuan-runner"
				}
			}
			// Save feedback before exposing work to the queue. Once published,
			// an attempt belongs to its worker and must not be reset by this handler.
			if revision != "" {
				if _, e := s.taskSvc.AddComment(r.Context(), taskID, "owner", "Revision requested:\n"+revision); e != nil {
					respondJSONError(w, 503, "Could not save revision feedback. Execution did not start.")
					return
				}
			}
			var directLaunch *task.TaskLaunch
			queuedClaim, hasQueuedClaim := taskLaunchClaimContext(r.Context())
			if hasQueuedClaim {
				now := time.Now().UTC()
				if runnerID != "cuan-runner" || queuedClaim.ID != task.LaunchID(taskID, payload.RequestID) || queuedClaim.TaskID != taskID || queuedClaim.OwnerID != ownerID || queuedClaim.ProjectID != taskProjID(&detail.Task) || queuedClaim.InstructionsHash != task.LaunchInstructionsHash(detail.Instructions) || strings.TrimSpace(queuedClaim.Revision) != payload.Revision || queuedClaim.State != "claimed" || strings.TrimSpace(queuedClaim.LeaseToken) == "" || queuedClaim.LeaseUntil == nil || !queuedClaim.LeaseUntil.After(now) {
					respondJSONError(w, http.StatusConflict, "The saved task launch no longer matches this execution. No replacement was started.")
					return
				}
			}
			// Direct owner launches used to create only a queued attempt. The
			// interruption watchdog later needs the durable launch to revalidate
			// the owner, room and approved scope before resuming that same task.
			// Reserve it through the normal claim contract before publishing the
			// attempt, so both paths share the same ownership and deduplication.
			// A queued dispatcher already holds that reservation and binds it to
			// this request; trying to claim it again returns 202 before an attempt
			// can be created, which used to be misreported as a failed launch.
			if !hasQueuedClaim && runnerID == "cuan-runner" && (detail.ProjectID != "" || len(detail.ProjectIDs) > 0) {
				candidate, launchErr := s.ensureTaskLaunchCandidate(r.Context(), taskID, payload.RequestID, ownerID, agentID, revision)
				if launchErr != nil {
					if errors.Is(launchErr, errLaunchAuthorizationUnavailable) {
						respondJSONError(w, http.StatusConflict, "The original task authorization could not be verified. No execution was started.")
					} else if errors.Is(launchErr, errTaskLaunchStorageUnavailable) {
						log.Printf("[RunTaskAgent] task=%s launch storage unavailable: %v", taskID, launchErr)
						respondJSON(w, http.StatusServiceUnavailable, map[string]string{"code": taskLaunchStorageUnavailableCode, "error": taskLaunchStorageUnavailableText})
					} else if errors.Is(launchErr, task.ErrTaskNotFound) {
						respondJSONError(w, http.StatusNotFound, "Task not found")
					} else {
						log.Printf("[RunTaskAgent] task=%s launch scope rejected: %v", taskID, launchErr)
						respondJSONError(w, http.StatusConflict, "The task's project or execution scope could not be validated. No execution was started.")
					}
					return
				}
				if payload.RequestID == "" {
					payload.RequestID = candidate.RequestID
				}
				saved, saveErr := s.taskSvc.SaveLaunch(r.Context(), *candidate)
				if saveErr != nil {
					if errors.Is(saveErr, task.ErrRequestConflict) || errors.Is(saveErr, task.ErrInvalidTaskInput) {
						respondJSON(w, http.StatusConflict, map[string]string{"code": "task_launch_conflict", "error": "The saved execution request conflicts with a different task launch. Refresh the task before retrying."})
						return
					}
					log.Printf("[RunTaskAgent] task=%s launch record unavailable: %v", taskID, saveErr)
					respondJSON(w, http.StatusServiceUnavailable, map[string]string{"code": taskLaunchStorageUnavailableCode, "error": taskLaunchStorageUnavailableText})
					return
				}
				// An explicit direct run can resume a blocked task. Persisting a
				// launch alone is insufficient: ClaimLaunch deliberately skips
				// blocked tasks and eventually reconciles their launch as stranded.
				// Requeue only after the launch has been saved and only while this
				// exact request still owns a live queued/claimed launch. The task
				// service's status update also refuses to override an active attempt.
				if saved.State == "queued" || saved.State == "claimed" {
					current, statusErr := s.taskSvc.GetTaskDetail(r.Context(), taskID)
					if statusErr != nil {
						log.Printf("[RunTaskAgent] task=%s status unavailable after launch save: %v", taskID, statusErr)
						respondJSON(w, http.StatusServiceUnavailable, map[string]string{"code": taskLaunchStorageUnavailableCode, "error": taskLaunchStorageUnavailableText})
						return
					}
					if current.Status == task.TaskStatusBlocked {
						queued := task.TaskStatusQueued
						expected := current.UpdatedAt
						_, statusErr = s.taskSvc.UpdateTask(r.Context(), taskID, "runner", task.UpdateTaskRequest{Status: &queued, ExpectedUpdatedAt: &expected})
						if statusErr != nil {
							latest, latestErr := s.taskSvc.GetTaskDetail(r.Context(), taskID)
							if latestErr != nil || latest.Status == task.TaskStatusBlocked {
								log.Printf("[RunTaskAgent] task=%s blocked task queue failed: update=%v reread=%v", taskID, statusErr, latestErr)
								respondJSON(w, http.StatusServiceUnavailable, map[string]string{"code": taskLaunchStorageUnavailableCode, "error": taskLaunchStorageUnavailableText})
								return
							}
							if latest.Status == task.TaskStatusDone || latest.Status == task.TaskStatusFailed || latest.Status == task.TaskStatusCancelled || latest.Status == "canceled" {
								respondJSONError(w, http.StatusConflict, "The task is no longer eligible for execution. No execution was started.")
								return
							}
						}
					}
				}
				directLaunch, launchErr = s.taskSvc.ClaimLaunch(r.Context(), time.Now().UTC(), "direct-run-agent:"+saved.ID, saved.ID)
				if launchErr != nil || directLaunch == nil {
					if s.respondExistingTaskLaunch(w, r.Context(), taskID, ownerID) {
						return
					}
					if launchErr != nil {
						log.Printf("[RunTaskAgent] task=%s launch claim unavailable: %v", taskID, launchErr)
						respondJSON(w, http.StatusServiceUnavailable, map[string]string{"code": taskLaunchStorageUnavailableCode, "error": taskLaunchStorageUnavailableText})
						return
					}
					respondJSONError(w, http.StatusConflict, task.ConcurrentTaskLaunchError)
					return
				}
			}
			attempt, err = s.taskSvc.CreateAttempt(r.Context(), taskID, "owner", task.CreateAttemptRequest{RunnerID: runnerID, AgentName: agentID, RequestID: payload.RequestID, RequestHash: requestHash, ExpectedPredecessorID: payload.RecoverySourceAttemptID, InitializeQueuedTask: runnerID == "cuan-runner", PreserveQueuedReport: revision != "", QueuedRevision: revision, OwnerAuthorized: payload.OwnerAuthorized})
			if errors.Is(err, task.ErrTaskActive) {
				if directLaunch != nil {
					if fErr := s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "Another attempt became active before this launch started."); fErr != nil {
						log.Printf("[terminal-launch] finish direct launch failed task=%s launch=%s: %v", taskID, directLaunch.ID, fErr)
					}
				}
				respondJSONError(w, 409, task.ActiveAttemptLaunchError)
				return
			}
			if errors.Is(err, task.ErrRequestConflict) && payload.RecoverySourceAttemptID != "" {
				if directLaunch != nil {
					if fErr := s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "Recovery source changed before the direct launch started."); fErr != nil {
						log.Printf("[terminal-launch] finish direct launch failed task=%s launch=%s: %v", taskID, directLaunch.ID, fErr)
					}
				}
				respondJSON(w, 409, map[string]string{"code": "recovery_superseded", "error": supersededRecoveryLaunchReason})
				return
			}
			if err != nil {
				if directLaunch != nil {
					if fErr := s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "The direct launch could not create its task attempt."); fErr != nil {
						log.Printf("[terminal-launch] finish direct launch failed task=%s launch=%s: %v", taskID, directLaunch.ID, fErr)
					}
				}
				if errors.Is(err, task.ErrInvalidTaskInput) {
					respondJSONError(w, 400, err.Error())
					return
				}
				respondJSONError(w, 503, "Could not save the attempt. Execution has not started.")
				return
			}
			if directLaunch != nil {
				if finishErr := s.taskSvc.FinishLaunch(r.Context(), directLaunch.ID, directLaunch.LeaseToken, "started", time.Now().UTC(), ""); finishErr != nil {
					log.Printf("direct task launch finish task=%s launch=%s err=%v", taskID, directLaunch.ID, finishErr)
				}
			}
			var updateSummary *string
			var updateCompleteNote *string
			resetCriteria := append([]task.DoDItem{}, detail.DoDChecklist...)
			if revision == "" {
				emptyReport := ""
				updateSummary = &emptyReport
				updateCompleteNote = &emptyReport
				for i := range resetCriteria {
					resetCriteria[i].Completed = false
				}
			}

			// If delegated to cuan-runner, attempt stays in AttemptStatusQueued and task is queued for worker daemon
			if runnerID == "cuan-runner" {
				// Metadata and queue visibility were committed atomically. Only
				// observe worker state after publication; never overwrite it.
				if s.acknowledgeClaimedWorkerAttempt(w, r.Context(), taskID, attempt.ID) {
					return
				}
				respondJSON(w, http.StatusOK, map[string]interface{}{
					"status":     task.AttemptStatusQueued,
					"attempt_id": attempt.ID,
					"task_id":    taskID,
					"runner_id":  "cuan-runner",
				})
				return
			}

			doing := task.TaskStatusDoing
			if _, err = s.taskSvc.UpdateTask(r.Context(), taskID, "owner", task.UpdateTaskRequest{Status: &doing, AssignedAgent: &agentID, DoDChecklist: &resetCriteria, Summary: updateSummary, CompleteNote: updateCompleteNote}); err != nil {
				s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Could not save task status before starting.", false)
				respondJSONError(w, 503, "Task status could not be saved")
				return
			}
			runningAttempt, startErr := s.taskSvc.UpdateAttemptStatus(r.Context(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
			if startErr != nil {
				s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Could not save attempt state before launch.", true)
				respondJSONError(w, 503, "Could not save attempt status. The process has not started.")
				return
			}
			if runningAttempt.Status != task.AttemptStatusRunning {
				respondJSONError(w, http.StatusConflict, "The attempt ended before its terminal could start.")
				return
			}
			attempt = runningAttempt
		}
	}

	if !taskFound {
		respondJSONError(w, 404, "Task not found")
		return
	}

	isOwnerInteractiveTerminal := isDedicatedTerminalTask && payload.ownerInteractive && (sourceRoom == "" || !s.isCustomerRoom(r.Context(), sourceRoom))
	var reportEnv []string
	reportToken := ""
	reportCleanup := func() {}
	if attempt != nil {
		if workDir == "" {
			workDir, err = s.terminalManager.ResolveTaskWorkspace(taskID)
			if err != nil {
				s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Task workspace could not be prepared.", true)
				respondJSONError(w, 503, "Task workspace unavailable.")
				return
			}
		}
		gitEnv, identityError := s.taskCommitEnvironment(r.Context(), ownerID)
		if identityError != nil {
			s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Task Git identity is unavailable. Execution did not start.", true)
			respondJSONError(w, 409, identityError.Error())
			return
		}
		sessionContext += "\n## Workspace\n" + workDir + "\n"
		var extra string
		if !isOwnerInteractiveTerminal {
			reportEnv, extra, reportToken, reportCleanup, err = s.issueTaskAgent(context.WithValue(r.Context(), taskAgentWorkspaceKey{}, workDir), taskID, attempt.ID, agentID, sessionContext)
			if err != nil {
				s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Task reporting tools could not be prepared. Execution did not start.", true)
				respondJSONError(w, 503, "Task reporting tools unavailable. The process has not started.")
				return
			}
		}
		reportEnv = append(reportEnv, gitEnv...)
		if commandCodeKey != "" {
			reportEnv = append(reportEnv, "COMMAND_CODE_API_KEY="+commandCodeKey)
		}
		if harnessCustomKey != "" {
			cfg := s.AIProviderStore().GetConfig(expectedBinary)
			baseURL := cfg.BaseURL
			if baseURL == "" {
				switch expectedBinary {
				case "codex":
					baseURL = s.AIProviderStore().GetConfig("openai").BaseURL
				case "claude":
					baseURL = s.AIProviderStore().GetConfig("anthropic").BaseURL
				case "grok":
					baseURL = s.AIProviderStore().GetConfig("xai").BaseURL
				}
			}
			harnessModel := selectedModel
			if harnessModel == "" || harnessModel == "default" {
				harnessModel = cfg.DefaultModel
			}
			customEnv := agent.HarnessCustomEnv(expectedBinary, harnessCustomKey, baseURL, harnessModel, profileHome, 128000)
			reportEnv = append(reportEnv, customEnv...)
			_ = agent.PrepareHarnessCustomConfig(expectedBinary, profileHome, harnessCustomKey, baseURL, harnessModel, 128000, "")
		}
		isDedicatedBrainTerminal := detail != nil && (strings.HasPrefix(detail.Title, "Terminal · ") || strings.HasPrefix(detail.Title, "Terminal - ") || strings.HasPrefix(detail.Title, "Terminal:"))
		// Handoff armed by a brain switch: this launch continues the
		// outgoing session in the same workdir, so its first prompt is the
		// server-assembled summary prepended to the usual task context.
		// Peeked here, cleared only after a successful spawn below, so a
		// failed launch attempt does not silently lose the summary.
		if projID != "" && isDedicatedTerminalTask {
			handoffSummary = s.peekBrainHandoff(terminal.ProjectSessionKey(projID, taskID))
		}
		if (expectedBinary == "commandcode" || expectedBinary == "grok" || expectedBinary == "claude" || expectedBinary == "codex" || expectedBinary == agent.HarnessOpenCode) && isDedicatedBrainTerminal && strings.TrimSpace(payload.Prompt) == "" && handoffSummary == "" {
			taskPrompt = ""
		} else {
			taskPrompt += extra
			// Native runners add guidance in BuildRunnerPromptWithDoD. Local
			// terminal launches use this entry point and need the target copy.
			if !isOwnerInteractiveTerminal && detail != nil && !executionpolicy.StandaloneArtifactWork(detail.Instructions) {
				taskPrompt = cuanPrompt.GetRunnerPromptAdditions(workDir) + "\n\n" + taskPrompt
			}
		}
	}
	if handoffSummary != "" {
		if strings.TrimSpace(taskPrompt) == "" {
			taskPrompt = handoffSummary
		} else {
			taskPrompt = handoffSummary + "\n\n---\n\n" + taskPrompt
		}
	}
	var repositoryBaseline string
	if attempt != nil && detail != nil {
		limits, policyErr := s.taskSvc.AttemptPublicationPolicy(r.Context(), taskID, attempt.ID)
		if policyErr == nil && limits.ReadOnlyRepository {
			repositoryBaseline, policyErr = runner.ObserveRepositoryScope(r.Context(), workDir)
			taskPrompt += limits.Prompt()
		}
		if policyErr != nil {
			s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Read-only repository baseline could not be verified. Execution did not start.", true)
			reportCleanup()
			respondJSONError(w, 409, "Read-only repository baseline could not be verified. Existing files were preserved.")
			return
		}
	}
	var quotaHit atomic.Bool
	retryCount := 0
	launched := false
	defer func() {
		if !launched {
			reportCleanup()
		}
	}()
	for retryCount < maxAgentRetries {
		launchSettled := make(chan struct{})
		var output *taskOutputRecorder
		if attempt != nil {
			output = newTaskOutputRecorder(s.taskSvc, attempt.ID)
			output.Secrets = append(output.Secrets, reportToken)
			output.OnQuota = func() {
				<-launchSettled
				if selectedAccountID != "" {
					_ = output.RecordQuotaCooldown(ownerID, selectedAccountID, selectedModel)
				}
				sess, ok := s.terminalManager.GetSession(taskID)
				if ok && sess != nil && sess.IsPersistent() {
					quotaHit.Store(true)
					nextHome, nextBrain, nextRelease, err := agent.LeaseHealthyBrainForTask(ownerID, map[string]bool{selectedAccountID: true})
					if err == nil && nextBrain != nil {
						defer nextRelease()
						selectedAccountID = nextBrain.ID
						selectedModel = nextBrain.ModelID
						profileHome = nextHome
						_ = agent.PrepareAntigravitySettings(profileHome, workDir)
						notice := fmt.Sprintf("\r\n\x1b[33m[cuan]\x1b[0m AI model quota limited (429). Rotated automatically to healthy brain %s (%s). Active terminal session preserved.\r\n", selectedModel, selectedAccountID)
						sess.BroadcastBytes([]byte(notice))
					}
					return
				}
				_ = s.terminalManager.StopQuotaAttempt(taskID, attempt.ID)
				quotaHit.Store(true)
			}
			output.OnRegion = func() {
				<-launchSettled
				if selectedAccountID != "" {
					_ = agent.RecordProviderModelRestriction(ownerID, selectedAccountID, selectedModel)
				}
				_ = s.terminalManager.StopRestrictedAttempt(taskID, attempt.ID)
			}
		}

		var attemptID string
		if attempt != nil {
			attemptID = attempt.ID
		}

		// 3. Spawn PTY process via Manager
		reasoningEffort := ""
		codexProfile := ""
		if expectedBinary == agent.HarnessCodex && selectedAccountID != "" {
			if brain, err := agent.GetProviderAccount(ownerID, selectedAccountID); err == nil && brain.IsCodexSubscription() {
				reasoningEffort = brain.CodexReasoningEffort(selectedModel)
				codexProfile = profileHome
			}
		}
		runCfg := terminal.TaskAgentRunConfig{
			Model:               selectedModel,
			ReasoningEffort:     reasoningEffort,
			CodexProfile:        codexProfile,
			AttachmentPaths:     attachmentPaths,
			AttemptID:           attemptID,
			TaskID:              taskID,
			ProjectID:           projID,
			ExecutionCategory:   taskCategory,
			AgentID:             agentID,
			AgentName:           agentName,
			Command:             payload.Binary,
			Prompt:              taskPrompt,
			WorkDir:             workDir,
			Cols:                payload.Cols,
			Rows:                payload.Rows,
			Mode:                terminal.ModeInteractive,
			IsDedicatedTerminal: isDedicatedTerminalTask,
			OnOutput: func(chunk []byte) {
				if output != nil {
					output.Append(chunk)
				}
			},
			OnExit: func(h *terminal.TaskRunHistory) {
				defer routeRelease()
				defer reportCleanup()
				defer func() {
					if sourceRoom != "" {
						s.publishInbox(sourceRoom)
					}
				}()
				if output != nil {
					output.Flush()
					output.Eventf("exit code=%d status=%s reason=%s durationMs=%d", h.ExitCode, h.Status, h.EndReason, h.DurationMs)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if s.projectStudioRepo != nil {
					if err := s.projectStudioRepo.UpdateTaskExecution(ctx, taskID, h.Status, fmt.Sprintf("Runner exited with code %d (%s). Review the result and verification evidence.", h.ExitCode, h.Status)); err != nil {
						log.Printf("[terminal-launch] task=%s update exit status=%s failed: %v", taskID, h.Status, err)
					}
				}
				if attempt != nil && s.taskSvc != nil {
					state := task.AttemptStatusFailed
					note := output.FailureNote()
					ready := false
					if h.EndReason != "provider_quota" && h.EndReason != "provider_restricted" {
						isReady, e := s.taskSvc.AgentReviewReady(ctx, taskID, attempt.ID)
						ready = e == nil && isReady
					}
					if h.EndReason == "agent_report" || (ready && h.ExitCode == 0) {
						state = task.AttemptStatusSucceeded
						note = ""
					} else if h.ExitCode == 0 && h.EndReason != "provider_quota" && h.EndReason != "provider_restricted" {
						state = task.AttemptStatusFailed
						note = "No review-ready result was recorded. Check the agent report and saved output."
					}
					var updatedAttempt *task.TaskAttempt
					var e error
					if repositoryBaseline != "" {
						final, observeErr := runner.ObserveRepositoryScope(ctx, workDir)
						if observeErr == nil && final == repositoryBaseline {
							observeErr = s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "repository-scope:" + attempt.ID, TaskID: taskID, AttemptID: &attempt.ID, Author: attempt.RunnerID, ActivityType: "repository_scope_verified", NewStatus: "read_only", Message: final, CreatedAt: time.Now().UTC()})
						}
						if observeErr != nil || final != repositoryBaseline {
							s.failLocalAttempt(ctx, taskID, attempt.ID, "Read-only repository state changed or could not be verified. Existing files were preserved.", true)
							return
						}
					}
					if isDedicatedTerminalTask {
						// Dedicated interactive terminals never transition to 'done' or auto-stopped on exit.
						// Retain their exit in attempt history, but do not set task to 'done'.
						if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded, ExitCode: &h.ExitCode, ErrorMessage: note}); err != nil {
							log.Printf("[terminal-launch] update dedicated terminal attempt succeeded failed task=%s attempt=%s: %v", taskID, attempt.ID, err)
						}
						return
					}
					if h.EndReason == "agent_report" || (ready && h.ExitCode == 0) {
						updatedAttempt, e = s.taskSvc.FinishReportedAttempt(ctx, attempt.ID, h.ExitCode)
					} else {
						updatedAttempt, e = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: state, ExitCode: &h.ExitCode, ErrorMessage: note})
					}
					if e == nil {
						// Completion outlives the HTTP request that launched the terminal.
						if err := s.taskSvc.ReconcileLocalTask(ctx, taskID, attempt.ID); err != nil {
							log.Printf("[terminal-launch] reconcile local task failed task=%s attempt=%s: %v", taskID, attempt.ID, err)
						}
					}
					if err := s.taskSvc.FinishTaskLaunches(context.Background(), taskID, "stopped"); err != nil {
						log.Printf("[terminal-launch] finish launches on completion failed task=%s: %v", taskID, err)
					}
					s.kickTaskLaunches()
					if e == nil && updatedAttempt != nil && (updatedAttempt.Status == task.AttemptStatusSucceeded || updatedAttempt.Status == task.AttemptStatusFailed) {
						s.onRunnerAttemptCompleted(ctx, updatedAttempt)
					}
					s.kickInboxTaskUpdates(context.Background())
				}
			},
		}

		if attempt != nil {
			runCfg.AttemptID = attempt.ID
		}
		if profileHome != "" {
			if payload.Binary == "agy" || payload.Binary == "antigravity" || payload.Binary == "" {
				_ = agent.PrepareAntigravitySettings(profileHome, workDir)
				_ = agent.EnsureAntigravityOnboarding(profileHome)
			}
			_ = agent.EnsureHarnessMCPConfig(expectedBinary, profileHome, agent.ResolveCuanMCPBinary(), []string{"mcp"}, nil)
			runCfg.Env = agent.AntigravityProfileEnvironment(profileHome)
		}
		if normAgent := mcp.NormalizeSkillAgentID(agentID); normAgent != "" {
			runCfg.Env = append(runCfg.Env, "CUAN_AGENT_ID="+normAgent)
		}
		runCfg.Env = append(runCfg.Env, reportEnv...)
		if isDedicatedTerminalTask {
			runCfg.Env = append(runCfg.Env, "CUAN_TASK_TIMEOUT=0")
		}
		if projID != "" && s.projectSvc != nil {
			if p, pErr := s.projectSvc.Get(r.Context(), projID); pErr == nil && p != nil {
				settings := projectpkg.SettingsFromMetadata(p.Metadata)
				if settings.Environment != "" {
					runCfg.DelegatedEnv = projectpkg.ParseEnvironment(settings.Environment)
					for k, v := range projectpkg.ParseEnvironment(settings.Environment) {
						runCfg.Env = append(runCfg.Env, fmt.Sprintf("%s=%s", k, v))
					}
				}
			}
		}
		if isOwnerInteractiveTerminal {
			// A dedicated "Terminal ·" task is the Owner's interactive last-resort
			// session. Grant the same ephemeral Owner MCP access and project-terminal
			// capabilities as the WebSocket attach path across every harness—without
			// CUAN_TASK_CAPABILITY_FILE, which would lock out Owner Inbox/tools.
			var dedicatedBrain *agent.ProviderAccount
			if selectedAccountID != "" {
				dedicatedBrain, _ = agent.GetProviderAccount(ownerID, selectedAccountID)
			}
			runCfg.Env = append(runCfg.Env, s.projectTerminalMCPEnv(r.Context(), ownerID, profileHome, dedicatedBrain, agentID)...)
			if projID != "" {
				runCfg.Env = upsertEnvVar(runCfg.Env, "CUAN_PROJECT_TERMINAL_GIT", "1")
				runCfg.Env = upsertEnvVar(runCfg.Env, "CUAN_PROJECT_TERMINAL_ID", projID)
				runCfg.Env = upsertEnvVar(runCfg.Env, "CUAN_PROJECT_TERMINAL_SCOPE", "")
				terminalAttempt := attempt
				if terminalAttempt == nil {
					terminalAttempt, _ = s.taskSvc.Store().GetLatestAttempt(r.Context(), taskID)
				}
				if terminalAttempt != nil && terminalAttempt.Status == task.AttemptStatusRunning {
					runCfg.Env = upsertEnvVar(runCfg.Env, "CUAN_PROJECT_TERMINAL_TASK_ID", taskID)
					runCfg.Env = upsertEnvVar(runCfg.Env, "CUAN_PROJECT_TERMINAL_ATTEMPT_ID", terminalAttempt.ID)
				}
				runCfg.Env = append(runCfg.Env, s.projectTerminalGitEnv(r, projID, ownerID)...)
			}
		}
		if attempt != nil && routeNote != "" {
			if err := s.taskSvc.Store().CreateActivity(r.Context(), &task.TaskActivity{ID: "provider-route:" + attempt.ID, TaskID: taskID, AttemptID: &attempt.ID, ActivityType: "provider_route", Author: "runner", Message: routeNote, CreatedAt: time.Now().UTC()}); err != nil {
				s.failLocalAttempt(r.Context(), taskID, attempt.ID, "Provider route could not be recorded. Execution did not start.", true)
				respondJSONError(w, 503, "Provider route could not be recorded. The task has not started.")
				return
			}
		}
		close(launchSettled)
		if isOwnerInteractiveTerminal && projID != "" && repositoryBaseline == "" && len(attachmentPaths) == 0 {
			if sessionKey, pid, ok := s.launchDetachedDedicatedTerminal(detachedDedicatedTerminalRequest{
				ProjectID:         projID,
				TaskID:            taskID,
				OwnerID:           ownerID,
				ExpectedBinary:    expectedBinary,
				SelectedAccountID: selectedAccountID,
				SelectedModel:     selectedModel,
				ReasoningEffort:   reasoningEffort,
				CodexProfile:      codexProfile,
				WorkDir:           workDir,
				TaskPrompt:        taskPrompt,
				Cols:              payload.Cols,
				Rows:              payload.Rows,
				BaseEnv:           runCfg.Env,
			}); ok {
				if output != nil {
					output.Eventf("spawned detached harness=%s model=%s session=%s pid=%d dedicated=true", expectedBinary, selectedModel, sessionKey, pid)
				}
				if sourceRoom != "" {
					s.publishInbox(sourceRoom)
				}
				launched = true
				routeLaunched = true
				// A detached worker outlives this server process; do not hold an in-memory slot across its lifetime.
				routeRelease()
				reportCleanup()
				if handoffSummary != "" {
					s.clearBrainHandoff(sessionKey)
				}
				respondJSON(w, http.StatusOK, map[string]interface{}{
					"status":       "running",
					"session_id":   sessionKey,
					"task_id":      taskID,
					"pid":          pid,
					"terminal_url": fmt.Sprintf("/api/v1/tasks/%s/terminal", taskID),
					"agent_id":     agentID,
					"agent_name":   agentName,
					"attempt":      attempt,
					"detached":     true,
				})
				return
			}
		}
		sess, err := s.terminalManager.RunTaskAgent(r.Context(), runCfg)
		if err != nil {
			if errors.Is(err, taskprocess.ErrActive) {
				status := task.TaskStatusQueued
				if attempt != nil {
					if _, err := s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusQueued}); err != nil {
						log.Printf("[terminal-launch] requeue attempt on ErrActive failed task=%s attempt=%s: %v", taskID, attempt.ID, err)
					}
				}
				if s.taskSvc != nil {
					if _, err := s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status}); err != nil {
						log.Printf("[terminal-launch] task=%s requeue on ErrActive failed: %v", taskID, err)
					}
				}
				if s.projectStudioRepo != nil {
					if err := s.projectStudioRepo.UpdateTaskStatus(context.Background(), taskID, "queued"); err != nil {
						log.Printf("[terminal-launch] task=%s sync studio queued on ErrActive failed: %v", taskID, err)
					}
				}
				respondJSON(w, http.StatusConflict, map[string]string{
					"error": "Another task is actively running in this project. This task is queued to run when it finishes.",
					"code":  "project_concurrency_busy",
				})
				return
			}
			if attempt != nil {
				s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Could not start the CLI. Check its installation and the agent connection.", false)
				status := task.TaskStatusBlocked
				if _, err := s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status}); err != nil {
					log.Printf("[terminal-launch] task=%s set blocked on CLI start failure failed: %v", taskID, err)
				}
			}
			if s.taskSvc != nil {
				if err := s.taskSvc.FinishTaskLaunches(context.Background(), taskID, "stopped"); err != nil {
					log.Printf("[terminal-launch] finish launches on CLI start failure failed task=%s: %v", taskID, err)
				}
				s.kickTaskLaunches()
			}
			if s.projectStudioRepo != nil {
				if err := s.projectStudioRepo.UpdateTaskExecution(context.Background(), taskID, "failed", "Could not start the CLI."); err != nil {
					log.Printf("[terminal-launch] task=%s sync studio failed on CLI start failed: %v", taskID, err)
				}
			}
			respondJSONError(w, http.StatusInternalServerError, "Could not start the CLI. Check its installation and the agent connection.")
			return
		}

		// Wait briefly to detect quota hit during early execution
		<-launchSettled

		if !quotaHit.Load() {
			if output != nil {
				output.Eventf("spawned harness=%s model=%s session=%s pid=%d dedicated=%t gitLaunch=%t", expectedBinary, selectedModel, sess.ID(), sess.PTY().PID(), isDedicatedTerminalTask, sess.LaunchGitEnabled())
			}
			if sourceRoom != "" {
				s.publishInbox(sourceRoom)
			}
			launched = true
			routeLaunched = true
			if handoffSummary != "" && projID != "" {
				s.clearBrainHandoff(terminal.ProjectSessionKey(projID, taskID))
			}

			respondJSON(w, http.StatusOK, map[string]interface{}{
				"status":       "running",
				"session_id":   sess.ID(),
				"task_id":      taskID,
				"pid":          sess.PTY().PID(),
				"terminal_url": fmt.Sprintf("/api/v1/tasks/%s/terminal", taskID),
				"agent_id":     agentID,
				"agent_name":   agentName,
				"attempt":      attempt,
			})
			return
		}

		// Quota hit - retry with next available agent
		retryCount++
		quotaHit.Store(false)
		if retryCount >= maxAgentRetries {
			break
		}

		// Select next available route for retry
		primary, _ := agent.ProviderAccountForConnection(ownerID, registeredAgent.ID, registeredAgent.ConnectionID)
		limited := accountQuotaWindowLive(primary, time.Now())
		routes := s.providerRoutes(r.Context(), ownerID, registeredAgent, profileHome, limited)
		var nextSelected *inboxAccountRoute
		for i := range routes {
			release, err := s.leaseProviderRoute(r.Context(), ownerID, registeredAgent, routes[i])
			if err == nil {
				routeRelease = release
				nextSelected = &routes[i]
				break
			}
		}
		if nextSelected == nil {
			break
		}
		selected = nextSelected
		profileHome = selected.home
		selectedModel = selected.model
		selectedAccountID = selected.accountID
		source := "primary account"
		if !selected.primary {
			source = "allowed backup account"
		}
		model := selected.model
		if model == "" {
			model = "provider default"
		}
		provider := strings.TrimSpace(selected.provider)
		if provider == "" {
			provider = "provider default"
		}
		routeNote = fmt.Sprintf("Auto-retry: provider preflight selected %s; provider: %s; model: %s. Agent identity and task scope are unchanged.", source, provider, model)
	}

	// All retries exhausted - show informative error
	if attempt != nil {
		s.failLocalAttempt(context.Background(), taskID, attempt.ID, "Provider quota reached on all available accounts. Your message is saved. Try again after the limit resets.", false)
		status := task.TaskStatusBlocked
		if _, err := s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status}); err != nil {
			log.Printf("[terminal-launch] task=%s set blocked on quota exhausted failed: %v", taskID, err)
		}
	}
	if s.projectStudioRepo != nil {
		if err := s.projectStudioRepo.UpdateTaskExecution(context.Background(), taskID, "failed", "Provider quota reached on all available accounts."); err != nil {
			log.Printf("[terminal-launch] task=%s sync studio failed on quota exhausted failed: %v", taskID, err)
		}
	}
	respondJSON(w, 409, map[string]string{"error": "All available agents reached usage limits. Your message is saved. Try again after the limit resets.", "code": "provider_quota_exhausted"})
}

type detachedDedicatedTerminalRequest struct {
	ProjectID         string
	TaskID            string
	OwnerID           string
	ExpectedBinary    string
	SelectedAccountID string
	SelectedModel     string
	ReasoningEffort   string
	CodexProfile      string
	WorkDir           string
	TaskPrompt        string
	Cols              uint16
	Rows              uint16
	BaseEnv           []string
}

// launchDetachedDedicatedTerminal spawns a dedicated Owner interactive terminal
// inside a detached project worker (SocketBridge + cgroup scope) so it survives
// cuan-server restarts during deploys.
func (s *Server) launchDetachedDedicatedTerminal(req detachedDedicatedTerminalRequest) (string, int, bool) {
	projID := req.ProjectID
	taskID := req.TaskID
	ownerID := req.OwnerID
	expectedBinary := req.ExpectedBinary
	selectedAccountID := req.SelectedAccountID
	selectedModel := req.SelectedModel
	reasoningEffort := req.ReasoningEffort
	codexProfile := req.CodexProfile
	workDir := req.WorkDir
	taskPrompt := req.TaskPrompt
	cols := req.Cols
	rows := req.Rows
	baseEnv := req.BaseEnv
	sessionKey := terminal.ProjectSessionKey(projID, taskID)
	workerEnv := append([]string{}, baseEnv...)
	workerShell := ""
	if expectedBinary == "shell" {
		workerShell = terminal.FindShell("")
	} else {
		if expectedBinary != "" {
			workerEnv = upsertEnvVar(workerEnv, "CUAN_AGENT_HARNESS", expectedBinary)
			workerEnv = upsertEnvVar(workerEnv, "CUAN_AGENT_PROVIDER", expectedBinary)
		}
		if selectedModel != "" {
			workerEnv = upsertEnvVar(workerEnv, "CUAN_AGENT_MODEL", selectedModel)
		}
		if reasoningEffort != "" {
			workerEnv = upsertEnvVar(workerEnv, "CUAN_CODEX_REASONING_EFFORT", reasoningEffort)
		}
		if expectedBinary == agent.HarnessCodex && codexProfile != "" {
			workerEnv = upsertEnvVar(workerEnv, "HOME", codexProfile)
			workerEnv = upsertEnvVar(workerEnv, "OPENAI_API_KEY", "")
			workerEnv = upsertEnvVar(workerEnv, "CODEX_API_KEY", "")
			workerEnv = upsertEnvVar(workerEnv, "CUSTOM_API_KEY", "")
		}
	}

	var selectedBrain *agent.ProviderAccount
	if selectedAccountID != "" && ownerID != "" {
		selectedBrain, _ = agent.GetProviderAccount(ownerID, selectedAccountID)
	}

	workerPayload := terminal.ProjectWorkerPayload{
		ProjectID:   projID,
		OwnerTaskID: taskID,
		WorkDir:     workDir,
		Shell:       workerShell,
		Cols:        cols,
		Rows:        rows,
		Env:         workerEnv,
		OwnerID:     ownerID,
		Prompt:      strings.TrimSpace(taskPrompt),
		AccountID:   selectedAccountID,
		ModelID:     selectedModel,
		Provider:    expectedBinary,
	}
	if selectedBrain != nil {
		workerPayload.AccountID = selectedBrain.ID
		workerPayload.AccountLabel = selectedBrain.Label
		workerPayload.Provider = selectedBrain.Provider
	}

	s.recordProjectTerminalBrain(projID, selectedBrain, selectedModel)
	s.recordProjectTerminalBrain(sessionKey, selectedBrain, selectedModel)

	runnerBin := ""
	if s.cfg != nil {
		runnerBin = s.cfg.RunnerBinPath
	}
	cmd, spawnErr := terminal.SpawnDetachedProjectWorker(workerPayload, runnerBin)
	if spawnErr == nil && terminal.ProjectSocketExists(projID, taskID) {
		if s.terminalManager != nil {
			s.terminalManager.RegisterTaskAlias(taskID, sessionKey)
		}
		pid := 0
		if cmd != nil && cmd.Process != nil {
			pid = cmd.Process.Pid
		}
		return sessionKey, pid, true
	}
	if spawnErr == nil && !terminal.ProjectWorkerAlive(projID, taskID) {
		_ = terminal.TerminateTaskScopedProjectWorker(projID, taskID)
	}
	log.Printf("[ProjectTerminal] detached dedicated terminal spawn failed project=%s task=%s: %v; falling back to in-process session", projID, taskID, spawnErr)
	return "", 0, false
}

// handleGetTaskRunHistory returns execution history of an agent runner on a task.
// GET /api/v1/tasks/{id}/run-agent/history
func (s *Server) handleGetTaskRunHistory(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}

	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	if rawID == "" {
		rawID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawID == "" {
		rawID = strings.TrimSpace(r.URL.Query().Get("task_id"))
	}
	if rawID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	taskID := s.resolveTaskID(r.Context(), rawID)

	history := s.terminalManager.GetTaskHistory(taskID)
	var live map[string]any
	if session, ok := s.terminalManager.GetSession(taskID); ok && sessionProcessAlive(session) {
		for _, h := range history {
			if h.SessionID == session.ID() && h.Status == "running" {
				live = map[string]any{"session_id": session.ID(), "attempt_id": h.AttemptID, "agent_id": h.AgentID, "started_at": h.StartedAt}
				break
			}
		}
		if live == nil {
			live = map[string]any{
				"session_id": session.ID(),
				"attempt_id": "",
				"started_at": time.Now(),
			}
		}
		if live["attempt_id"] == "" && s.taskSvc != nil {
			if latest, err := s.taskSvc.Store().GetLatestAttempt(r.Context(), taskID); err == nil && latest != nil {
				live["attempt_id"] = latest.ID
				if live["agent_id"] == nil || live["agent_id"] == "" {
					live["agent_id"] = latest.AgentName
				}
			}
		}
	}
	// The decoupled runner owns its PTY; check for active project socket or attempt socket.
	if live == nil && s.taskSvc != nil {
		if t, err := s.taskSvc.Store().GetTask(r.Context(), taskID); err == nil && t != nil {
			latest, _ := s.taskSvc.Store().GetLatestAttempt(r.Context(), taskID)
			if sessionKey := s.liveTaskProjectSocket(t); sessionKey != "" {
				attID := ""
				agentName := t.AssignedAgent
				var startedAt time.Time
				if latest != nil {
					attID = latest.ID
					if agentName == "" {
						agentName = latest.AgentName
					}
					if latest.StartedAt != nil {
						startedAt = *latest.StartedAt
					}
				}
				if startedAt.IsZero() {
					startedAt = t.CreatedAt
				}
				live = map[string]any{
					"session_id": sessionKey,
					"attempt_id": attID,
					"agent_id":   agentName,
					"started_at": startedAt,
				}
			} else if latest != nil && latest.Status == task.AttemptStatusRunning {
				remote := s.isExternalCodeRunner(latest.RunnerID)
				if (!remote && terminal.SocketExists(latest.ID)) ||
					(remote && s.remoteTerminalAttempt(taskProjID(t), latest) && s.remoteTerminalWatch.Available(latest.ID)) {
					live = map[string]any{"session_id": "runner-sess-" + latest.ID, "attempt_id": latest.ID, "agent_id": latest.AgentName, "started_at": latest.StartedAt}
					if remote {
						live["read_only"] = true
					}
				}
			}
		}
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"task_id":      taskID,
		"history":      history,
		"live_session": live,
		"count":        len(history),
	})
}

func (s *Server) failLocalAttempt(ctx context.Context, taskID, attemptID, msg string, reconcile bool) {
	if s == nil || s.taskSvc == nil || attemptID == "" {
		return
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attemptID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: msg}); err != nil {
		log.Printf("[terminal-launch] mark attempt failed error task=%s attempt=%s: %v", taskID, attemptID, err)
	}
	if reconcile {
		if err := s.taskSvc.ReconcileLocalTask(ctx, taskID, attemptID); err != nil {
			log.Printf("[terminal-launch] reconcile local task failed task=%s attempt=%s: %v", taskID, attemptID, err)
		}
	}
}

func taskProjID(t *task.Task) string {
	if t == nil {
		return ""
	}
	if t.ProjectID != "" {
		return t.ProjectID
	}
	if len(t.ProjectIDs) > 0 {
		return t.ProjectIDs[0]
	}
	return ""
}
