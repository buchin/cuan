package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
	"github.com/buchin/cuan/internal/terminal"
)

type taskLaunchSpawnRequest struct {
	TaskID                     string
	OwnerID                    string
	AgentID                    string
	AgentName                  string
	ProjectID                  string
	SourceRoom                 string
	TaskCategory               string
	ExpectedBinary             string
	ProfileHome                string
	SelectedModel              string
	SelectedAccountID          string
	Selected                   *inboxAccountRoute
	RouteNote                  string
	RouteRelease               *func()
	RouteLaunched              *bool
	RegisteredAgent            *db.Agent
	Payload                    runTaskAgentPayload
	IsDedicatedTerminalTask    bool
	IsOwnerInteractiveTerminal bool
	Attempt                    *task.TaskAttempt
	WorkDir                    string
	ReportEnv                  []string
	ReportToken                string
	ReportCleanup              func()
	TaskPrompt                 string
	HandoffSummary             string
	RepositoryBaseline         string
	MaxAgentRetries            int
	AttachmentPaths            []string
}

func (s *Server) spawnTaskLaunchWithRetry(w http.ResponseWriter, r *http.Request, req taskLaunchSpawnRequest) {
	taskID := req.TaskID
	ownerID := req.OwnerID
	agentID := req.AgentID
	agentName := req.AgentName
	projID := req.ProjectID
	sourceRoom := req.SourceRoom
	taskCategory := req.TaskCategory
	expectedBinary := req.ExpectedBinary
	profileHome := req.ProfileHome
	selectedModel := req.SelectedModel
	selectedAccountID := req.SelectedAccountID
	selected := req.Selected
	routeNote := req.RouteNote
	registeredAgent := req.RegisteredAgent
	payload := req.Payload
	isDedicatedTerminalTask := req.IsDedicatedTerminalTask
	isOwnerInteractiveTerminal := req.IsOwnerInteractiveTerminal
	attempt := req.Attempt
	workDir := req.WorkDir
	reportEnv := req.ReportEnv
	reportToken := req.ReportToken
	reportCleanup := req.ReportCleanup
	taskPrompt := req.TaskPrompt
	handoffSummary := req.HandoffSummary
	repositoryBaseline := req.RepositoryBaseline
	maxAgentRetries := req.MaxAgentRetries
	attachmentPaths := req.AttachmentPaths

	// Keep release/launched synced back to runTaskAgent defer.
	routeRelease := *req.RouteRelease
	routeLaunched := *req.RouteLaunched
	defer func() {
		*req.RouteRelease = routeRelease
		*req.RouteLaunched = routeLaunched
	}()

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
