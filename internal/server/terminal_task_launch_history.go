package server

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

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
