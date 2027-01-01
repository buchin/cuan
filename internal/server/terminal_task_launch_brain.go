package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

type taskLaunchBrainRequest struct {
	TaskID                  string
	OwnerID                 string
	ExpectedBinary          string
	ProfileHome             string
	IsDedicatedTerminalTask bool
	RegisteredAgent         *db.Agent
	TaskDetail              *task.TaskDetailResponse
	Payload                 *runTaskAgentPayload
}

type taskLaunchBrain struct {
	ExpectedBinary    string
	ProfileHome       string
	SelectedModel     string
	SelectedAccountID string
	Selected          *inboxAccountRoute
	RouteNote         string
	CommandCodeKey    string
	HarnessCustomKey  string
	RouteRelease      func()
}

func (s *Server) leaseTaskLaunchBrain(w http.ResponseWriter, r *http.Request, req taskLaunchBrainRequest) (*taskLaunchBrain, bool) {
	taskID := req.TaskID
	ownerID := req.OwnerID
	expectedBinary := req.ExpectedBinary
	profileHome := req.ProfileHome
	isDedicatedTerminalTask := req.IsDedicatedTerminalTask
	registeredAgent := req.RegisteredAgent
	tDetail := req.TaskDetail
	payload := req.Payload

	routeReleased := false
	selectedModel := ""
	selectedAccountID := ""
	var selected *inboxAccountRoute
	routeNote := ""
	routeRelease := func() {}
	defer func() {
		if !routeReleased {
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
			return nil, false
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
						return nil, false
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
						return nil, false
					}
					respondJSON(w, 409, map[string]string{"error": "All allowed AI account session slots are in use. The task has not started. Try again when a session finishes.", "code": "provider_capacity"})
					return nil, false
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
				return nil, false
			}
		}
	}

	routeReleased = true
	return &taskLaunchBrain{
		ExpectedBinary:    expectedBinary,
		ProfileHome:       profileHome,
		SelectedModel:     selectedModel,
		SelectedAccountID: selectedAccountID,
		Selected:          selected,
		RouteNote:         routeNote,
		CommandCodeKey:    commandCodeKey,
		HarnessCustomKey:  harnessCustomKey,
		RouteRelease:      routeRelease,
	}, true
}
