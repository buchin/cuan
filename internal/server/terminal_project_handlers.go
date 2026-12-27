package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// handleProjectTerminalWebSocket handles bidirectional WebSocket PTY streaming for dedicated project terminals.
// Supports background persistence and re-attach without exit/timeout when client/browser closes.
// GET /api/projects/{id}/terminal or GET /api/v1/projects/{id}/terminal
func leaseExplicitProjectTerminalBrain(ownerID, accountID string) (string, *agent.ProviderAccount, func(), error) {
	home, brain, release, err := agent.LeaseSpecificBrain(ownerID, accountID)
	if err == nil && home != "" && brain != nil {
		return home, brain, release, nil
	}
	if release != nil {
		release()
	}

	// The selected account must explicitly allow failover before another
	// account can replace it. The backup pool applies the same consent check to
	// each candidate and excludes the selected account itself.
	selected, selectedErr := agent.GetProviderAccount(ownerID, accountID)
	if selectedErr != nil || selected == nil || !selected.AllowFailover {
		return "", nil, nil, agent.ErrBrainCapacity
	}
	home, brain, release, err = agent.LeaseHealthyBrainForTaskFailover(ownerID, map[string]bool{accountID: true})
	if err != nil || home == "" || brain == nil {
		if release != nil {
			release()
		}
		return "", nil, nil, agent.ErrBrainCapacity
	}
	return home, brain, release, nil
}

func (s *Server) handleProjectTerminalWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.terminalHandler == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal engine is not configured")
		return
	}

	if err := s.terminalHandler.ValidateRequestAuth(r); err != nil {
		respondJSONError(w, 401, "Sign in to Cuan to open the terminal")
		return
	}

	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "project_id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawProjID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}

	proj, err := s.projectSvc.Get(r.Context(), rawProjID)
	if err != nil || proj == nil {
		respondJSONError(w, 404, "Project not found. No terminal was created.")
		return
	}

	var env []string
	settings := projectpkg.SettingsFromMetadata(proj.Metadata)
	if settings.Environment != "" {
		for k, v := range projectpkg.ParseEnvironment(settings.Environment) {
			env = append(env, fmt.Sprintf("%s=%s", k, v))
		}
	}
	env = upsertEnvVar(env, "CUAN_PROJECT_TERMINAL_GIT", "0")
	env = upsertEnvVar(env, "CUAN_PROJECT_TERMINAL_SCOPE", "")

	ownerID := ""
	if s.authSvc != nil {
		token := auth.ExtractToken(r)
		if token == "" {
			token = strings.TrimSpace(r.URL.Query().Get("token"))
		}
		if token == "" {
			for _, p := range websocket.Subprotocols(r) {
				if strings.HasPrefix(p, "token.") {
					token = strings.TrimPrefix(p, "token.")
					break
				}
			}
		}
		if token != "" {
			if owner, err := s.authSvc.ValidateToken(r.Context(), token); err == nil && owner != nil {
				ownerID = owner.ID
			}
		}
	}

	// A dedicated "Terminal ·" task scopes the session to itself; the plain
	// project terminal keeps the project-wide key.
	rawTaskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	ownerTaskID := terminal.OwnerTaskFromSessionKey(rawTaskID)
	if ownerTaskID == "" && !strings.HasPrefix(rawTaskID, "project-term-") {
		ownerTaskID = rawTaskID
	}
	scope := ""
	workspaceMode := strings.TrimSpace(r.URL.Query().Get("workspace"))
	recovery := workspaceMode == "recovery"
	if workspaceMode == "isolated" || recovery {
		if ownerID == "" || ownerTaskID == "" {
			respondJSONError(w, http.StatusBadRequest, "An isolated workspace requires a signed-in, named terminal session")
			return
		}
		if recovery && !s.requireOwnerRole(w, r) {
			return
		}
		// Derive a distinct workspace and live socket for each terminal mode.
		scope = terminal.ProjectSessionKey(proj.ID, ownerTaskID+"--"+workspaceMode)
		ownerTaskID = terminal.OwnerTaskFromSessionKey(scope)
	}
	sessionKey := terminal.ProjectSessionKey(proj.ID, ownerTaskID)
	routingKey := proj.ID
	if scope != "" {
		routingKey = scope
	}

	// A project terminal is persistent and bound to the brain that started it.
	// Opening it for a different brain must replace the session instead of
	// silently attaching to the previous harness (which is why testing an
	// OpenCode brain showed agy).
	requestedAccountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
	if requestedAccountID == "" {
		requestedAccountID = strings.TrimSpace(r.URL.Query().Get("brain_id"))
	}
	brainRoutingKey := routingKey
	if scope == "" && ownerTaskID != "" {
		if meta, ok := terminal.ReadProjectWorkerMeta(sessionKey); ok && meta != nil && (meta.AccountID != "" || meta.ModelID != "") {
			brainRoutingKey = sessionKey
		} else if info := s.projectTerminalBrainInfo(sessionKey); info != nil {
			brainRoutingKey = sessionKey
		}
	}
	projectSessionNeedsReplace := s.projectTerminalBelongsToAnotherBrain(brainRoutingKey, requestedAccountID)
	if scope != "" && requestedAccountID != "" {
		if active := s.activeProjectTerminalBrain(scope); active != nil {
			projectSessionNeedsReplace = active.AccountID != requestedAccountID
		}
	}
	// Brain identity is not the only launch capability that can go stale: a
	// persistent Codex session launched before the authorized Git tools were
	// approved (or downgraded by a failed launch-time identity check) can
	// never publish, however healthy it looks. Replace it on attach so the
	// relaunch carries today's approvals instead of reattaching the dead end.
	if !projectSessionNeedsReplace {
		if existing, ok := s.terminalManager.GetSession(sessionKey); ok && existing != nil && !existing.IsClosed() {
			// The live session's own harness is ground truth: a dedicated
			// task's explicitly launched PTY has no recorded project brain,
			// and the routing key's brain may describe the project-wide
			// terminal instead. Its run history names the spawned harness.
			sessionProvider := ""
			if ownerTaskID != "" && s.terminalManager != nil {
				if hist := s.terminalManager.GetTaskHistory(ownerTaskID); len(hist) > 0 {
					sessionProvider = hist[len(hist)-1].Command
				}
			}
			if s.projectTerminalSessionGitLaunchStale(r.Context(), routingKey, ownerID, existing.LaunchGitEnabled(), sessionProvider) {
				projectSessionNeedsReplace = true
			}
		} else if terminal.ProjectSocketExists(proj.ID, ownerTaskID) {
			launchedGitEnabled := false
			sessionProvider := ""
			metaKey := routingKey
			if scope == "" && ownerTaskID != "" {
				if _, ok := terminal.ReadProjectWorkerMeta(sessionKey); ok {
					metaKey = sessionKey
				}
			}
			if meta, ok := terminal.ReadProjectWorkerMeta(metaKey); ok && meta != nil {
				launchedGitEnabled = meta.GitEnabled
				sessionProvider = meta.Provider
			}
			if s.projectTerminalSessionGitLaunchStale(r.Context(), metaKey, ownerID, launchedGitEnabled, sessionProvider) {
				projectSessionNeedsReplace = true
			}
		}
	}

	if recovery && terminal.ProjectSocketExists(proj.ID, ownerTaskID) {
		meta, ok := terminal.ReadProjectWorkerMeta(routingKey)
		projectSessionNeedsReplace = projectSessionNeedsReplace || !ok || !meta.RecoverySandbox
	}

	if projectSessionNeedsReplace && !s.projectTerminalReplaceAllowed(sessionKey) {
		log.Printf("[ProjectTerminal] suppressing rapid session replace for %s; attaching to the live session instead", sessionKey)
		projectSessionNeedsReplace = false
	}

	// Acquire a newly requested brain before replacing the live session. If the
	// explicit choice is unavailable and has no permitted backup, keep the old
	// working terminal intact instead of closing it before returning capacity.
	var preleasedRequestedHome string
	var preleasedRequestedBrain *agent.ProviderAccount
	var preleasedRequestedRelease func()
	if ownerID != "" && requestedAccountID != "" && projectSessionNeedsReplace {
		var err error
		preleasedRequestedHome, preleasedRequestedBrain, preleasedRequestedRelease, err = leaseExplicitProjectTerminalBrain(ownerID, requestedAccountID)
		if err != nil {
			respondJSON(w, http.StatusConflict, map[string]string{
				"error": "Selected AI account is unavailable",
				"code":  "provider_capacity",
			})
			return
		}
		if preleasedRequestedRelease != nil {
			defer preleasedRequestedRelease()
		}
	}

	// 1. If in-memory session already exists, re-attach directly without leasing a new brain or advancing brainCursor!
	//    Check this FIRST so test harnesses and in-process sessions always win over any stale socket.
	if existing, ok := s.terminalManager.GetSession(sessionKey); ok && existing != nil && !existing.IsClosed() {
		if !projectSessionNeedsReplace {
			// Silently refresh the on-disk git askpass config so a long-running session
			// always has a valid token without requiring a PTY restart.
			if ownerID != "" && !recovery {
				s.projectTerminalGitEnv(r, proj.ID, ownerID)
			}
			q := r.URL.Query()
			q.Set("task_id", sessionKey)
			q.Set("session_id", existing.ID())
			q.Set("attach", "1")
			r.URL.RawQuery = q.Encode()

			s.terminalHandler.ServeHTTP(w, r)
			return
		}
		// Leave the reason in the replaced attempt's own log: terminating a
		// just-spawned process on attach is otherwise indistinguishable from
		// a crash (production attempts 51/52 died here within ~0.4s by
		// signal with completely empty logs).
		if ownerTaskID != "" && s.taskSvc != nil {
			if hist := s.terminalManager.GetTaskHistory(ownerTaskID); len(hist) > 0 && hist[len(hist)-1].AttemptID != "" {
				replacedAttemptID := hist[len(hist)-1].AttemptID
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = s.taskSvc.AppendAttemptLogs(ctx, replacedAttemptID, []task.LogRecord{{
					AttemptID: replacedAttemptID,
					Stream:    "system",
					Line:      "[cuan-terminal] session replaced on attach (stale launch: missing Git approvals); previous process terminated, spawning an approved replacement",
					LoggedAt:  time.Now().UTC(),
				}}, 1000)
				cancel()
			}
		}
		s.terminalManager.CloseSession(sessionKey)
	}

	// 2. A detached bridge started by another brain must also be replaced.
	keepDetachedBridge := !projectSessionNeedsReplace
	if terminal.ProjectSocketExists(proj.ID, ownerTaskID) && !keepDetachedBridge {
		// A bridge left by a previous brain would keep answering for the old
		// harness, so stop it before the requested brain takes over.
		if ownerTaskID == "" {
			_ = terminal.TerminateProjectWideWorker(proj.ID)
		} else {
			_ = terminal.TerminateTaskScopedProjectWorker(proj.ID, ownerTaskID)
		}
	}
	if terminal.ProjectSocketExists(proj.ID, ownerTaskID) && keepDetachedBridge {
		// Also refresh the git askpass config file for socket-bridged sessions.
		if ownerID != "" && !recovery {
			s.projectTerminalGitEnv(r, proj.ID, ownerID)
		}
		q := r.URL.Query()
		q.Set("task_id", sessionKey)
		q.Set("attach", "1")
		r.URL.RawQuery = q.Encode()

		s.terminalHandler.ProxySocketToWebSocket(w, r, sessionKey, nil)
		return
	}

	var selectedBrain *agent.ProviderAccount
	workDir, err := s.projectSvc.ScopedProjectTerminalWorkspace(r.Context(), proj.ID, proj, scope)
	if err != nil || workDir == "" {
		if scope != "" {
			respondJSONError(w, http.StatusServiceUnavailable, "Could not prepare the isolated terminal workspace")
			return
		}
		workDir = proj.LocalPath
	}
	selectedModel := ""
	if ownerID != "" {
		var home string
		var brain *agent.ProviderAccount
		var release func()
		var err error

		preferredAccountID, lastStoppedID, rotateOffset := s.consumeProjectTerminalPreference(routingKey)
		if sessionKey != routingKey {
			if pref, stopped, offset := s.consumeProjectTerminalPreference(sessionKey); pref != "" || stopped != "" || offset != 0 {
				preferredAccountID, lastStoppedID, rotateOffset = pref, stopped, offset
			}
		}
		if requestedAccountID != "" {
			if preleasedRequestedBrain != nil {
				home, brain, release = preleasedRequestedHome, preleasedRequestedBrain, preleasedRequestedRelease
			} else {
				var leaseErr error
				home, brain, release, leaseErr = leaseExplicitProjectTerminalBrain(ownerID, requestedAccountID)
				if leaseErr != nil {
					respondJSON(w, http.StatusConflict, map[string]string{
						"error": "Selected AI account is unavailable",
						"code":  "provider_capacity",
					})
					return
				}
			}
		} else if preferredAccountID != "" {
			if h, b, rel, e := agent.LeaseSpecificBrain(ownerID, preferredAccountID); e == nil {
				home, brain, release = h, b, rel
			}
		}
		if home == "" && requestedAccountID == "" {
			var excluded map[string]bool
			if lastStoppedID != "" {
				excluded = map[string]bool{lastStoppedID: true}
			}
			home, brain, release, err = agent.LeaseHealthyBrainForProjectWithOffset(ownerID, proj.ID, rotateOffset, excluded)
			if (err != nil || home == "") && len(excluded) > 0 {
				home, brain, release, err = agent.LeaseHealthyBrainForProjectWithOffset(ownerID, proj.ID, rotateOffset, nil)
			}
		}
		if err == nil && home != "" {
			_ = agent.PrepareAntigravitySettings(home, workDir)
			_ = agent.EnsureAntigravityOnboarding(home)
			env = append(env, agent.AntigravityProfileEnvironment(home)...)
			if brain != nil {
				selectedBrain = brain
				selectedModel = brain.ExecutionModelID()
				if selectedModel != "" {
					env = append(env, "CUAN_AGENT_MODEL="+selectedModel)
				}
				if brain.Provider != "" {
					env = append(env, "CUAN_AGENT_PROVIDER="+brain.Provider)
					env = append(env, "CUAN_AGENT_HARNESS="+brain.Provider)
				}
				// A BYOK CLI (e.g. OpenCode) needs its own endpoint, key and model
				// written into the profile it runs as. Without this the CLI starts
				// with no provider and asks the user to connect one, so a brain
				// would be "connected" in Cuan but unusable in its own terminal.
				if db.NormalizeHarness(brain.Provider, "") == agent.HarnessCodex {
					env = upsertEnvVar(env, "CUAN_CODEX_REASONING_EFFORT", brain.CodexReasoningEffort(selectedModel))
					key, endpoint, err := brain.CodexAPIConnection()
					if err == nil && key != "" {
						err = agent.EnsureCodexCustomConfig(home, key, endpoint, selectedModel, 128000)
						env = append(env, agent.HarnessCustomEnv(agent.HarnessCodex, key, endpoint, selectedModel, home, 128000)...)
					}
					if err != nil {
						if release != nil {
							release()
						}
						respondJSONError(w, http.StatusServiceUnavailable, "Could not prepare the selected Codex account.")
						return
					}
				} else if customEnv, ok := s.prepareBrainHarnessConfig(brain, home, selectedModel); ok {
					env = append(env, customEnv...)
				}
			}
			requestedAgentParam := strings.TrimSpace(r.URL.Query().Get("agent_id"))
			if recovery {
				if selectedBrain == nil || db.NormalizeHarness(selectedBrain.Provider, "") != agent.HarnessCodex {
					if release != nil {
						release()
					}
					respondJSONError(w, http.StatusServiceUnavailable, "No Codex account is available for this recovery terminal")
					return
				}
				token, err := s.issueProjectTerminalCapability(r.Context(), ownerID, proj.ID, scope)
				if err != nil {
					if release != nil {
						release()
					}
					respondJSONError(w, http.StatusForbidden, "Could not authorize this isolated Project Terminal")
					return
				}
				env = upsertEnvVar(env, "CUAN_API_URL", s.localServerBaseURL())
				env = upsertEnvVar(env, "CUAN_AUTH_TOKEN", token)
				env = upsertEnvVar(env, "CUAN_AGENT_ID", s.resolveProjectTerminalAgentID(r.Context(), requestedAgentParam, selectedBrain))
			} else if mcpEnv := s.projectTerminalMCPEnv(r.Context(), ownerID, home, brain, requestedAgentParam); len(mcpEnv) > 0 {
				env = append(env, mcpEnv...)
			}
			if !recovery && ownerID != "" {
				if gitEnv, identityErr := s.taskCommitEnvironment(r.Context(), ownerID); identityErr == nil {
					env = append(env, gitEnv...)
					env = upsertEnvVar(env, "CUAN_PROJECT_TERMINAL_GIT", "1")
				} else if brain != nil && db.NormalizeHarness(brain.Provider, "") == agent.HarnessCodex {
					// Never downgrade silently: the session would persist
					// without Git publishing and no surface would say why.
					// The stale-launch check on attach repairs it once the
					// identity resolves again.
					log.Printf("[ProjectTerminal] Git tools disabled for project %s: owner commit identity unavailable: %v", proj.ID, identityErr)
				}
			}
			env = upsertEnvVar(env, "CUAN_PROJECT_TERMINAL_ID", proj.ID)
			env = upsertEnvVar(env, "CUAN_PROJECT_TERMINAL_SCOPE", scope)
			if release != nil {
				release()
			}
		}
	}

	if recovery && selectedBrain == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "No Codex account is available for this recovery terminal")
		return
	}
	if !recovery {
		env = append(env, s.projectTerminalGitEnv(r, proj.ID, ownerID)...)
	}

	// 3. Try launching detached project terminal worker with SocketBridge
	payload := terminal.ProjectWorkerPayload{
		ProjectID:   proj.ID,
		OwnerTaskID: ownerTaskID,
		WorkDir:     workDir,
		Env:         env,
		OwnerID:     ownerID,
	}
	if recovery {
		payload.RecoveryRepository = proj.LocalPath
	} else {
		// A brain switch the Owner armed as handoff: the replacement worker
		// opens with the outgoing session's server-assembled summary as its
		// first prompt, in the same workdir/branch. Consumed exactly once,
		// by the spawn that follows.
		payload.Prompt = s.takeBrainHandoff(sessionKey)
	}

	if selectedBrain != nil {
		payload.AccountID = selectedBrain.ID
		payload.AccountLabel = selectedBrain.Label
		payload.ModelID = selectedModel
		payload.Provider = selectedBrain.Provider
	}
	s.recordProjectTerminalBrain(routingKey, selectedBrain, selectedModel)
	if sessionKey != routingKey {
		s.recordProjectTerminalBrain(sessionKey, selectedBrain, selectedModel)
	}

	runnerBin := ""
	if s.cfg != nil {
		runnerBin = s.cfg.RunnerBinPath
	}
	// Every project terminal runs in a detached worker, so it survives a deploy.
	// A task-scoped terminal keeps its own socket; the plain project terminal
	// keeps the project-wide one.
	//
	// The scoped socket only appears when the running runner build passes
	// owner_task_id through, so verify it did before attaching. Without that
	// check an older runner published the project-wide socket instead and the task
	// silently shared another task's shell; the worker also stayed behind as an
	// orphan writing into the checkout, so it is stopped before falling back.
	_, spawnErr := terminal.SpawnDetachedProjectWorker(payload, runnerBin)
	if spawnErr != nil {
		log.Printf("[ProjectTerminal] detached worker spawn failed project=%s ownerTask=%s: %v; falling back to in-process session", proj.ID, ownerTaskID, spawnErr)
	}
	isolatedReady := !recovery
	if recovery {
		meta, ok := terminal.ReadProjectWorkerMeta(sessionKey)
		isolatedReady = ok && meta.RecoverySandbox
	}
	// A worker that is still booting (socket not yet published on a loaded
	// host) is not a failed spawn: terminating it orphans its half-started
	// harness and the next attach respawns — a churn loop. Attach instead;
	// if the socket is not dialable yet the client retries and reaches the
	// ready socket. Only a verifiably dead worker is cleaned up here.
	workerAlive := spawnErr == nil && terminal.ProjectWorkerAlive(proj.ID, ownerTaskID)
	if spawnErr == nil && isolatedReady && (terminal.ProjectSocketExists(proj.ID, ownerTaskID) || (!recovery && workerAlive)) {
		q := r.URL.Query()
		q.Set("task_id", sessionKey)
		q.Set("attach", "1")
		r.URL.RawQuery = q.Encode()

		s.terminalHandler.ProxySocketToWebSocket(w, r, sessionKey, nil)
		return
	} else if spawnErr == nil && ownerTaskID != "" && !workerAlive {
		_ = terminal.TerminateTaskScopedProjectWorker(proj.ID, ownerTaskID)
	}

	if recovery {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start the isolated recovery sandbox. Check the recovery worker log")
		return
	}

	// 4. Fallback to in-process terminalManager if detached spawn failed (e.g. mock test harnesses)
	sessCtx := terminal.WithProjectOwnerTask(context.WithoutCancel(r.Context()), ownerTaskID)
	sess, err := s.terminalManager.GetOrCreateProjectSession(sessCtx, proj.ID, workDir, "", 80, 24, env...)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to start project terminal: %v", err))
		return
	}

	q := r.URL.Query()
	q.Set("task_id", sessionKey)
	q.Set("session_id", sess.ID())
	q.Set("attach", "1")
	r.URL.RawQuery = q.Encode()

	s.terminalHandler.ServeHTTP(w, r)
}

// terminalBranchState classifies the workspace branch a project terminal
// opened on: the project default, a Cuan-managed terminal branch (the
// expected isolated-workspace branch), or anything else the owner/agent
// checked out by hand. Production 2026-12-14: a long-lived terminal had
// silently been moved onto feature/s73-sm-reliability months earlier, so
// work kept landing somewhere other than the default branch dev.
func terminalBranchState(branch, defaultBranch string) string {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return "unknown"
	}
	if defaultBranch != "" && branch == strings.TrimSpace(defaultBranch) {
		return "default"
	}
	if strings.HasPrefix(branch, "cuan/terminal-") {
		return "terminal"
	}
	return "other"
}

// handleGetProjectTerminalStatus returns status and upstream tracking for the project terminal.
// GET /api/projects/{id}/terminal/status or GET /api/v1/projects/{id}/terminal/status
func (s *Server) handleGetProjectTerminalStatus(w http.ResponseWriter, r *http.Request) {
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "project_id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawProjID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}
	proj, err := s.projectSvc.Get(r.Context(), rawProjID)
	if err != nil || proj == nil {
		respondJSONError(w, 404, "Project not found")
		return
	}

	rawTaskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	ownerTaskID := terminal.OwnerTaskFromSessionKey(rawTaskID)
	if ownerTaskID == "" && !strings.HasPrefix(rawTaskID, "project-term-") {
		ownerTaskID = rawTaskID
	}
	routingKey := proj.ID
	workDir := ""
	workspaceMode := r.URL.Query().Get("workspace")
	if workspaceMode == "isolated" || workspaceMode == "recovery" {
		if !s.requireOwnerRole(w, r) {
			return
		}
		if ownerTaskID == "" {
			respondJSONError(w, http.StatusBadRequest, "An isolated workspace requires a named terminal")
			return
		}
		routingKey = terminal.ProjectSessionKey(proj.ID, ownerTaskID+"--"+workspaceMode)
		ownerTaskID = terminal.OwnerTaskFromSessionKey(routingKey)
		workDir = terminal.ReadProjectWorkerWorkDir(routingKey)
	} else {
		workDir, err = s.projectSvc.ProjectTerminalWorkspace(r.Context(), proj.ID, proj)
		if err != nil || workDir == "" {
			workDir = proj.LocalPath
		}
	}

	var sessSummary map[string]interface{}
	sessionKey := terminal.ProjectSessionKey(proj.ID, ownerTaskID)
	if s.terminalManager != nil {
		if sess, ok := s.terminalManager.GetSession(sessionKey); ok && !sess.IsClosed() {
			cols, rows := sess.PTY().GetSize()
			workDir = sess.PTY().WorkDir()
			sessSummary = map[string]interface{}{
				"active":        true,
				"session_id":    sess.ID(),
				"subscribers":   sess.SubscriberCount(),
				"created_at":    sess.CreatedAt().Format(time.RFC3339),
				"last_activity": sess.LastActivity().Format(time.RFC3339),
				"cols":          cols,
				"rows":          rows,
				"pid":           sess.PTY().PID(),
				"work_dir":      sess.PTY().WorkDir(),
			}
		}
	}
	if sessSummary == nil && terminal.ProjectSocketExists(proj.ID, ownerTaskID) {
		activeWorkDir := terminal.ReadProjectWorkerWorkDir(routingKey)
		if activeWorkDir == "" {
			activeWorkDir = workDir
		}
		sessSummary = map[string]interface{}{
			"active":     true,
			"session_id": terminal.ProjectSessionKey(proj.ID, ownerTaskID),
			"work_dir":   activeWorkDir,
		}
	}
	if sessSummary == nil {
		sessSummary = map[string]interface{}{
			"active": false,
		}
	}

	var integrity GitIntegrityReport
	if workDir != "" {
		if r.URL.Query().Get("fetch") == "1" || r.URL.Query().Get("fetch") == "true" {
			integrity = fetchAndInspectUpstream(r.Context(), workDir, "")
		} else {
			integrity = inspectGitIntegrity(r.Context(), workDir, "")
		}
	}
	integrity.DefaultBranch = proj.DefaultBranch
	branchState := terminalBranchState(integrity.Branch, proj.DefaultBranch)
	if branchState == "other" {
		integrity.Warnings = append(integrity.Warnings, "WORKSPACE BRANCH: this terminal workspace is on "+integrity.Branch+", not the project default branch "+proj.DefaultBranch+". Work done here does not land on the default branch unless it is explicitly switched or merged.")
	}
	resp := map[string]interface{}{
		"project_id":      proj.ID,
		"project_name":    proj.Name,
		"work_dir":        workDir,
		"default_branch":  proj.DefaultBranch,
		"branch_state":    branchState,
		"session":         sessSummary,
		"upstream":        integrity,
		"worker_log_tail": terminal.ProjectWorkerLogTail(proj.ID, 25),
	}
	if active, _ := sessSummary["active"].(bool); active {
		brainInfo := s.activeProjectTerminalBrain(sessionKey)
		if brainInfo == nil && sessionKey != routingKey {
			brainInfo = s.activeProjectTerminalBrain(routingKey)
		}
		if brainInfo != nil {
			resp["brain"] = brainInfo
		}
	}
	if r.URL.Query().Get("verify_mcp") == "1" {
		if !s.requireOwnerRole(w, r) || !s.requireOAuthOwner(w, r) {
			return
		}
		ownerID := s.accountOwner(w, r)
		if ownerID == "" {
			return
		}
		brain := s.activeProjectTerminalBrain(routingKey)
		if active, _ := sessSummary["active"].(bool); !active || brain == nil || brain.Provider != agent.HarnessCodex {
			resp["mcp"] = map[string]any{"ready": false, "error": "No active Codex project terminal"}
		} else {
			env := s.projectTerminalMCPEnv(r.Context(), ownerID, "", nil, db.AgentIDCuan)
			env = append(env, "CUAN_PROJECT_TERMINAL_ID="+proj.ID)
			if err := agent.VerifyCodexProjectMCP(r.Context(), workDir, proj.ID, env); err != nil {
				resp["mcp"] = map[string]any{"ready": false, "error": err.Error()}
			} else {
				resp["mcp"] = map[string]any{"ready": true, "read_verified": true}
			}
		}
	}
	respondJSON(w, http.StatusOK, resp)
}

// handleProjectTerminalSyncUpstream triggers a non-destructive git fetch to check upstream commits.
// POST /api/projects/{id}/terminal/sync-upstream or POST /api/v1/projects/{id}/terminal/sync-upstream
func (s *Server) handleProjectTerminalSyncUpstream(w http.ResponseWriter, r *http.Request) {
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "project_id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawProjID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}
	proj, err := s.projectSvc.Get(r.Context(), rawProjID)
	if err != nil || proj == nil {
		respondJSONError(w, 404, "Project not found")
		return
	}

	if r.URL.Query().Get("mode") == "connected" {
		if !s.requireOwnerRole(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		branch, sha, err := s.projectSvc.FetchProjectTerminalBranch(ctx, proj.ID, strings.TrimSpace(r.URL.Query().Get("branch")))
		if err != nil {
			respondJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		respondJSON(w, http.StatusOK, map[string]string{"branch": branch, "commit_sha": sha, "ref": "refs/remotes/origin/" + branch})
		return
	}

	workDir, err := s.projectSvc.ProjectTerminalWorkspace(r.Context(), proj.ID, proj)
	if err != nil || workDir == "" {
		workDir = proj.LocalPath
	}

	// Non-destructive fetch without touching uncommitted files or HEAD
	integrity := fetchAndInspectUpstream(r.Context(), workDir, "")

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":   "fetched",
		"upstream": integrity,
	})
}

// handleCloseProjectTerminalSession closes an active persistent project terminal session.
// DELETE /api/projects/{id}/terminal or DELETE /api/v1/projects/{id}/terminal
func (s *Server) handleCloseProjectTerminalSession(w http.ResponseWriter, r *http.Request) {
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "project_id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawProjID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	_ = terminal.TerminateProjectWorker(rawProjID)
	_ = s.terminalManager.CloseProjectSession(rawProjID)
	s.kickTaskLaunches()
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":     "closed",
		"project_id": rawProjID,
	})
}

// handleRotateProjectTerminalBrain rotates the AI brain for a project terminal session upon quota limits or user request.
// POST /api/projects/{id}/terminal/rotate-brain or POST /api/v1/projects/{id}/terminal/rotate-brain
func (s *Server) handleRotateProjectTerminalBrain(w http.ResponseWriter, r *http.Request) {
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "project_id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(chi.URLParam(r, "id"))
	}
	if rawProjID == "" {
		rawProjID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawProjID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}

	var req struct {
		AccountID string `json:"account_id"`
		// Handoff asks for a server-assembled summary of the outgoing session
		// to be delivered as the first prompt of the replacement session, in
		// the same workdir/branch. TaskID scopes it to the dedicated terminal
		// task the Owner is looking at; empty keeps the project-wide session.
		Handoff bool   `json:"handoff"`
		TaskID  string `json:"task_id"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			respondJSONError(w, http.StatusBadRequest, "Invalid rotation request")
			return
		}
	}
	req.AccountID = strings.TrimSpace(req.AccountID)
	req.TaskID = strings.TrimSpace(req.TaskID)

	ownerTaskID := terminal.OwnerTaskFromSessionKey(req.TaskID)
	if ownerTaskID == "" && !strings.HasPrefix(req.TaskID, "project-term-") {
		ownerTaskID = req.TaskID
	}
	sessionKey := terminal.ProjectSessionKey(rawProjID, ownerTaskID)
	currentBrain := s.activeProjectTerminalBrain(sessionKey)
	if currentBrain == nil && ownerTaskID != "" {
		currentBrain = s.activeProjectTerminalBrain(rawProjID)
	}
	currentAccountID := ""
	if currentBrain != nil {
		currentAccountID = currentBrain.AccountID
	}

	var home string
	var brain *agent.ProviderAccount
	var release func()
	var err error

	if req.AccountID != "" {
		home, brain, release, err = agent.LeaseSpecificBrain(ownerID, req.AccountID)
		if err != nil || brain == nil {
			respondJSON(w, http.StatusConflict, map[string]string{
				"error": "Selected AI account is unavailable",
				"code":  "provider_capacity",
			})
			return
		}
	} else {
		excluded := map[string]bool{}
		if currentAccountID != "" {
			excluded[currentAccountID] = true
		}
		offset := s.bumpProjectTerminalRotateOffset(rawProjID)
		home, brain, release, err = agent.LeaseHealthyBrainForProjectWithOffset(ownerID, rawProjID, offset, excluded)
		if err != nil || brain == nil {
			respondJSON(w, http.StatusConflict, map[string]string{
				"error": "No healthy backup AI model available",
				"code":  "provider_capacity",
			})
			return
		}
	}
	defer release()

	workDir := ""
	if s.projectSvc != nil {
		if proj, pErr := s.projectSvc.Get(r.Context(), rawProjID); pErr == nil && proj != nil {
			if wd, e := s.projectSvc.ProjectTerminalWorkspace(r.Context(), proj.ID, proj); e == nil && wd != "" {
				workDir = wd
			} else {
				workDir = proj.LocalPath
			}
		}
	}
	_ = agent.PrepareAntigravitySettings(home, workDir)
	_ = agent.EnsureAntigravityOnboarding(home)

	if req.Handoff {
		// Assemble the outgoing session's handoff summary BEFORE terminating
		// it: the replacement brain starts in the same workdir/branch with
		// this as its first prompt. The dying brain is never asked to
		// summarize itself — at 1% quota it may not get the chance.
		summary := s.buildBrainHandoffSummary(r.Context(), rawProjID, req.TaskID, workDir, currentBrain)
		if summary != "" {
			s.storeBrainHandoff(terminal.ProjectSessionKey(rawProjID, req.TaskID), summary)
		}
	}

	selectedModel := brain.ExecutionModelID()
	targetKey := rawProjID
	if ownerTaskID != "" {
		targetKey = sessionKey
	}
	s.setProjectTerminalPreferredBrain(targetKey, brain, selectedModel)

	// Terminate any active detached worker or in-process session so the client
	// reconnects cleanly to a fresh terminal session using the newly selected brain.
	if ownerTaskID != "" {
		_ = terminal.TerminateTaskScopedProjectWorker(rawProjID, ownerTaskID)
		if s.terminalManager != nil {
			_ = s.terminalManager.ResetProjectSession(sessionKey)
		}
	} else if s.terminalManager != nil {
		_ = s.terminalManager.ResetProjectSession(rawProjID)
	} else {
		_ = terminal.TerminateProjectWorker(rawProjID)
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "rotated",
		"account_id":    brain.ID,
		"account_label": brain.Label,
		"model_id":      selectedModel,
		"provider":      brain.Provider,
		"handoff":       req.Handoff,
	})
}

type projectTerminalBrainInfo struct {
	AccountID    string `json:"account_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	Provider     string `json:"provider,omitempty"`
}
