package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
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

const maxAgentRetries = 3

// resolveTaskID maps attempt IDs (att_...), raw message UUIDs, and room IDs into the canonical task ID.
func (s *Server) resolveTaskID(ctx context.Context, rawID string) string {
	raw := strings.TrimSpace(rawID)
	if raw == "" || strings.HasPrefix(raw, "project:") {
		return raw
	}

	// 1. If it's an attempt ID (att_...)
	if strings.HasPrefix(raw, "att_") && s.taskSvc != nil {
		if att, err := s.taskSvc.GetAttempt(ctx, raw); err == nil && att != nil && att.TaskID != "" {
			return att.TaskID
		}
	}

	// 2. Direct check if raw ID is already a task ID
	if s.taskSvc != nil {
		if _, err := s.taskSvc.Store().GetTask(ctx, raw); err == nil {
			return raw
		}
	}
	if s.projectStudioRepo != nil {
		if _, err := s.projectStudioRepo.GetTaskByID(ctx, raw); err == nil {
			return raw
		}
	}

	// 3. Message UUID without "msg_" prefix
	if !strings.HasPrefix(raw, "msg_") && !strings.HasPrefix(raw, "task_") {
		msgID := "msg_" + raw
		if s.taskSvc != nil {
			if _, err := s.taskSvc.Store().GetTask(ctx, msgID); err == nil {
				return msgID
			}
		}
		if s.projectStudioRepo != nil {
			if _, err := s.projectStudioRepo.GetTaskByID(ctx, msgID); err == nil {
				return msgID
			}
		}
	}

	// 4. Room or Conversation ID (conv_... or room UUID)
	if s.taskSvc != nil {
		roomTasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: raw})
		if err == nil && len(roomTasks) > 0 {
			// Find active task or latest task
			for _, t := range roomTasks {
				if t.Status == "doing" || t.Status == "review" || t.Status == "backlog" {
					return t.ID
				}
			}
			return roomTasks[0].ID
		}
	}

	return raw
}

// handleTaskTerminalWebSocket handles bidirectional WebSocket PTY streaming for tasks.
// Supports both Watch Mode (?mode=watch) and Interactive Take-Over Mode (?mode=interactive).
// GET /api/tasks/{id}/terminal or GET /api/v1/tasks/{id}/terminal
func (s *Server) handleTaskTerminalWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.terminalHandler == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal engine is not configured")
		return
	}

	if err := s.terminalHandler.ValidateRequestAuth(r); err != nil {
		respondJSONError(w, 401, "Sign in to Cuan to open the terminal")
		return
	}
	rawTaskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if rawTaskID == "" {
		rawTaskID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if rawTaskID == "" {
		rawTaskID = strings.TrimSpace(r.URL.Query().Get("task_id"))
	}

	if rawTaskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}

	taskID := s.resolveTaskID(r.Context(), rawTaskID)

	found := false
	var tDetail *task.TaskDetailResponse
	if s.taskSvc != nil {
		if td, err := s.taskSvc.GetTaskDetail(r.Context(), taskID); err == nil && td != nil {
			found = true
			tDetail = td
		}
	}
	if !found && s.projectStudioRepo != nil {
		if _, e := s.projectStudioRepo.GetTaskByID(r.Context(), taskID); e == nil {
			found = true
		}
	}
	if !found {
		respondJSONError(w, 404, "Task not found. No terminal was created.")
		return
	}

	// Attempt-specific attaches may never fall through to another task's PTY.
	expected := strings.TrimPrefix(r.URL.Query().Get("session_id"), "runner-sess-")

	// Project terminal auto-route & activation:
	// Dedicated project terminals (title "Terminal · ...") run independently without task queue delays.
	targetProjID := ""
	if tDetail != nil {
		targetProjID = tDetail.ProjectID
		if targetProjID == "" && len(tDetail.ProjectIDs) > 0 {
			targetProjID = tDetail.ProjectIDs[0]
		}
	}
	cleanTitle := ""
	if tDetail != nil {
		cleanTitle = strings.TrimSpace(tDetail.Title)
	}
	if cleanTitle == "" && s.projectStudioRepo != nil {
		if pt, err := s.projectStudioRepo.GetTaskByID(r.Context(), taskID); err == nil && pt != nil {
			cleanTitle = strings.TrimSpace(pt.Title)
		}
	}
	isDedicatedTerminalTask := (cleanTitle != "" && (strings.HasPrefix(cleanTitle, "Terminal ") || strings.HasPrefix(cleanTitle, "Terminal·") || strings.HasPrefix(cleanTitle, "Terminal:") || strings.HasPrefix(cleanTitle, "Terminal-") || strings.Contains(cleanTitle, "Terminal ·"))) ||
		r.URL.Query().Get("runner_id") == "local_terminal" ||
		(r.URL.Query().Get("mode") == "interactive" && strings.HasPrefix(cleanTitle, "Terminal"))

	if targetProjID == "" && isDedicatedTerminalTask && s.projectSvc != nil {
		if projs, err := s.projectSvc.List(r.Context()); err == nil && len(projs) > 0 {
			for _, p := range projs {
				if strings.EqualFold(p.Name, "cuan") {
					targetProjID = p.ID
					break
				}
			}
			if targetProjID == "" {
				targetProjID = projs[0].ID
			}
		}
	}
	isCancelled := tDetail != nil && (tDetail.Status == task.TaskStatusCancelled || tDetail.Status == "canceled")

	if isDedicatedTerminalTask {
		sessionKey := terminal.ProjectSessionKey(targetProjID, taskID)
		if isCancelled {
			// Recover a surviving PTY whose board state was previously reaped.
			// Use attach-only so this request cannot start or replace a stopped run.
			if s.terminalManager != nil && targetProjID != "" {
				socketAlive := terminal.SocketExists(sessionKey)
				sess, inProcess := s.terminalManager.GetSession(taskID)
				if socketAlive || (inProcess && sessionProcessAlive(sess)) {
					q := r.URL.Query()
					q.Set("attach", "1")
					q.Set("task_id", sessionKey)
					q.Del("session_id")
					if inProcess && sessionProcessAlive(sess) {
						q.Set("task_id", taskID)
						q.Set("session_id", sess.ID())
					}
					r.URL.RawQuery = q.Encode()
					s.terminalHandler.ServeHTTP(w, r)
					return
				}
			}
			respondJSONError(w, http.StatusGone, "Terminal session has ended")
			return
		}
		// Each dedicated "Terminal ·" task drives its own PTY. Sharing one
		// project-wide session meant two differently titled task terminals wrote
		// to the same shell.
		if s.terminalManager != nil {
			s.terminalManager.RegisterTaskAlias(taskID, sessionKey)
		}
		if s.projectSvc != nil {
			if proj, err := s.projectSvc.Get(r.Context(), targetProjID); err == nil && proj != nil {
				// Opening the terminal activates the workspace, not an execution.
				// An attempt may only be created by an explicit launch that owns a
				// process; a viewer attach must never fabricate one. Every browser
				// reconnect used to add a "running" attempt with no process behind
				// it, so the board reported work that did not exist and the fake
				// run kept its lease until the deadline.
				doing := task.TaskStatusDoing
				_, _ = s.taskSvc.UpdateTask(r.Context(), taskID, "runner", task.UpdateTaskRequest{Status: &doing})
				if tDetail != nil && tDetail.LatestAttempt != nil && tDetail.LatestAttempt.Status == task.AttemptStatusRunning && s.isTaskActiveOnHost(taskID) {
					_ = s.taskSvc.RenewLocalAttemptLease(r.Context(), tDetail.LatestAttempt.ID)
				}
				q := r.URL.Query()
				q.Set("project_id", targetProjID)
				q.Set("id", targetProjID)
				q.Set("task_id", sessionKey)
				if strings.HasPrefix(q.Get("session_id"), "att_") || q.Get("session_id") == "live" {
					q.Del("session_id")
				}
				r.URL.RawQuery = q.Encode()
				if rctx := chi.RouteContext(r.Context()); rctx != nil {
					for i := range rctx.URLParams.Keys {
						if rctx.URLParams.Keys[i] == "id" {
							rctx.URLParams.Values[i] = targetProjID
						}
					}
				}
				s.handleProjectTerminalWebSocket(w, r)
				return
			}
		}
	}

	if tDetail != nil && tDetail.LatestAttempt != nil && tDetail.LatestAttempt.Status == task.AttemptStatusRunning &&
		s.isExternalCodeRunner(tDetail.LatestAttempt.RunnerID) {
		if !s.remoteTerminalAttempt(targetProjID, tDetail.LatestAttempt) {
			respondJSONError(w, http.StatusNotFound, "No live session. Open saved output.")
			return
		}
		attemptID := tDetail.LatestAttempt.ID
		if expected != "" && expected != "live" && expected != attemptID {
			respondJSONError(w, http.StatusConflict, "The selected attempt is no longer live")
			return
		}
		s.terminalHandler.ServeRemoteWatch(w, r, &s.remoteTerminalWatch, taskID, attemptID)
		return
	}

	if strings.HasPrefix(expected, "att_") {
		if s.taskSvc == nil {
			respondJSONError(w, 503, "Task attempt lookup is unavailable")
			return
		}
		attempt, err := s.taskSvc.AttemptForTask(r.Context(), taskID, expected)
		if err != nil || attempt.Status != task.AttemptStatusRunning {
			respondJSONError(w, 409, "The selected attempt has no live terminal")
			return
		}
		if s.terminalManager != nil {
			if session, ok := s.terminalManager.GetSession(taskID); ok {
				matched := false
				for _, history := range s.terminalManager.GetTaskHistory(taskID) {
					if history.SessionID == session.ID() && history.AttemptID == expected {
						matched = true
					}
				}
				if !matched {
					respondJSONError(w, 409, "The selected attempt is no longer live")
					return
				}
				query := r.URL.Query()
				query.Set("session_id", session.ID())
				r.URL.RawQuery = query.Encode()
			}
		}
	}
	if taskID != rawTaskID {
		q := r.URL.Query()
		q.Set("task_id", taskID)
		r.URL.RawQuery = q.Encode()
	}

	s.terminalHandler.ServeHTTP(w, r)
}

// handleGetTerminalSessionsStatus returns status of running terminal sessions.
// GET /api/terminal/sessions or GET /api/v1/terminal/sessions
func (s *Server) handleGetTerminalSessionsStatus(w http.ResponseWriter, r *http.Request) {
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}

	type SessionSummary struct {
		ID           string `json:"id"`
		TaskID       string `json:"task_id"`
		AttemptID    string `json:"attempt_id,omitempty"`
		SessionKey   string `json:"session_key,omitempty"`
		Title        string `json:"title,omitempty"`
		ProjectID    string `json:"project_id,omitempty"`
		ProjectName  string `json:"project_name,omitempty"`
		SourceRoomID string `json:"source_room_id,omitempty"`
		RoomName     string `json:"room_name,omitempty"`
		AgentName    string `json:"agent_name,omitempty"`
		// Harness/ModelLabel/BrainLabel identify the brain actually serving
		// this session so the terminal switcher can tell two same-project
		// terminals apart without opening each one. Empty when the serving
		// brain cannot be resolved (plain shell, legacy session).
		Harness      string `json:"harness,omitempty"`
		ModelID      string `json:"model_id,omitempty"`
		ModelLabel   string `json:"model_label,omitempty"`
		BrainLabel   string `json:"brain_label,omitempty"`
		Status       string `json:"status,omitempty"`
		IsDedicated  bool   `json:"is_dedicated,omitempty"`
		Subscribers  int    `json:"subscribers"`
		CreatedAt    string `json:"created_at,omitempty"`
		LastActivity string `json:"last_activity,omitempty"`
		Cols         uint16 `json:"cols,omitempty"`
		Rows         uint16 `json:"rows,omitempty"`
		PID          int    `json:"pid,omitempty"`
		WorkDir      string `json:"work_dir,omitempty"`
	}

	ctx := r.Context()
	projectNames := map[string]string{}
	if s.projectSvc != nil {
		if projs, err := s.projectSvc.List(ctx); err == nil {
			for _, p := range projs {
				if p != nil && p.ID != "" {
					projectNames[p.ID] = p.Name
				}
			}
		}
	}

	roomNames := map[string]string{}
	resolveRoomName := func(roomID string) string {
		roomID = strings.TrimSpace(roomID)
		if roomID == "" {
			return ""
		}
		if name, ok := roomNames[roomID]; ok {
			return name
		}
		name := ""
		if s.projectStudioRepo != nil {
			if rm, err := s.projectStudioRepo.GetRoomByID(ctx, roomID); err == nil && rm != nil {
				name = strings.TrimSpace(rm.Title)
			}
		}
		roomNames[roomID] = name
		return name
	}

	byTaskID := map[string]*SessionSummary{}
	sortTimes := map[string]time.Time{}

	// 1. In-memory PTY sessions managed directly by terminalManager.
	for _, sess := range s.terminalManager.ActiveSessions() {
		if sess == nil || sess.IsClosed() || !sessionProcessAlive(sess) {
			continue
		}
		rawKey := sess.TaskID()
		taskID := rawKey
		sessionKey := ""
		if aliases := s.terminalManager.AliasedTasks(rawKey); len(aliases) > 0 {
			taskID = aliases[0]
			sessionKey = rawKey
		} else if owner := terminal.OwnerTaskFromSessionKey(rawKey); owner != "" {
			taskID = owner
			sessionKey = rawKey
		}

		var t *task.Task
		var latest *task.TaskAttempt
		if s.taskSvc != nil && !strings.HasPrefix(taskID, "project-term-") {
			if found, err := s.taskSvc.Store().GetTask(ctx, taskID); err == nil && found != nil {
				t = found
				if t.Status == task.TaskStatusCancelled || t.Status == "canceled" || t.Status == task.TaskStatusDone {
					continue
				}
				if att, err := s.taskSvc.Store().GetLatestAttempt(ctx, taskID); err == nil {
					latest = att
				}
			}
		}

		var cols, rows uint16
		var pid int
		var workDir string
		if pty := sess.PTY(); pty != nil {
			cols, rows = pty.GetSize()
			pid = pty.PID()
			workDir = pty.WorkDir()
		}

		summary := &SessionSummary{
			ID:           sess.ID(),
			TaskID:       taskID,
			SessionKey:   sessionKey,
			Status:       "running",
			Subscribers:  sess.SubscriberCount(),
			CreatedAt:    sess.CreatedAt().Format(time.RFC3339),
			LastActivity: sess.LastActivity().Format(time.RFC3339),
			Cols:         cols,
			Rows:         rows,
			PID:          pid,
			WorkDir:      workDir,
		}
		if t != nil {
			summary.Title = t.Title
			summary.ProjectID = taskProjID(t)
			summary.ProjectName = projectNames[summary.ProjectID]
			summary.SourceRoomID = strings.TrimSpace(t.SourceRoomID)
			summary.RoomName = resolveRoomName(t.SourceRoomID)
			summary.IsDedicated = task.IsDedicatedTerminalTitle(t.Title) || (latest != nil && latest.RunnerID == "local_terminal")
			summary.AgentName = t.AssignedAgent
		}
		if latest != nil {
			summary.AttemptID = latest.ID
			if summary.AgentName == "" {
				summary.AgentName = latest.AgentName
			}
		}
		if summary.AttemptID == "" {
			for _, h := range s.terminalManager.GetTaskHistory(taskID) {
				if h != nil && h.SessionID == sess.ID() && h.Status == "running" {
					summary.AttemptID = h.AttemptID
					if summary.AgentName == "" {
						summary.AgentName = h.AgentName
					}
					break
				}
			}
		}
		if summary.ProjectID == "" && strings.HasPrefix(rawKey, "project-term-") {
			projPart := strings.SplitN(terminal.ProjectIDFromSessionKey(rawKey), "--", 2)[0]
			summary.ProjectID = projPart
			summary.ProjectName = projectNames[projPart]
			summary.IsDedicated = true
		}

		byTaskID[taskID] = summary
		sortTimes[taskID] = sess.LastActivity()
	}

	// 2. Decoupled socket-bridged project terminals and active task runner sessions.
	if s.taskSvc != nil {
		if recoveryTasks, err := s.taskSvc.RecoveryTasks(ctx); err == nil && len(recoveryTasks) > 0 {
			latestMap := s.taskSvc.LatestAttemptsMap(ctx, recoveryTasks)
			for _, t := range recoveryTasks {
				if t == nil || t.ID == "" {
					continue
				}
				if t.Status == task.TaskStatusCancelled || t.Status == "canceled" || t.Status == task.TaskStatusDone {
					continue
				}
				latest := latestMap[t.ID]
				projID := taskProjID(t)
				isDedicated := task.IsDedicatedTerminalTitle(t.Title) || (latest != nil && latest.RunnerID == "local_terminal")

				if existing, ok := byTaskID[t.ID]; ok {
					if existing.Title == "" {
						existing.Title = t.Title
					}
					if existing.ProjectID == "" {
						existing.ProjectID = projID
						existing.ProjectName = projectNames[projID]
					}
					if existing.SourceRoomID == "" && strings.TrimSpace(t.SourceRoomID) != "" {
						existing.SourceRoomID = strings.TrimSpace(t.SourceRoomID)
						existing.RoomName = resolveRoomName(t.SourceRoomID)
					}
					existing.IsDedicated = existing.IsDedicated || isDedicated
					if existing.AttemptID == "" && latest != nil {
						existing.AttemptID = latest.ID
					}
					if existing.AgentName == "" {
						existing.AgentName = t.AssignedAgent
						if existing.AgentName == "" && latest != nil {
							existing.AgentName = latest.AgentName
						}
					}
					continue
				}

				active := false
				if isDedicated {
					if latest != nil && (latest.Status == task.AttemptStatusCanceled || latest.Status == "cancelled") {
						continue
					}
					active = s.isTaskActiveOnHost(t.ID) ||
						(projID != "" && terminal.ProjectSocketExists(projID, t.ID)) ||
						(latest != nil && latest.Status == task.AttemptStatusRunning && terminal.SocketExists(latest.ID))
				} else if latest != nil && latest.Status == task.AttemptStatusRunning {
					if s.isExternalCodeRunner(latest.RunnerID) {
						active = s.remoteTerminalAttempt(projID, latest) && s.remoteTerminalWatch.Available(latest.ID)
					} else {
						active = t.Status == task.TaskStatusDoing ||
							s.isTaskActiveOnHost(t.ID) ||
							terminal.SocketExists(latest.ID)
					}
				}
				if !active {
					continue
				}

				sessID := ""
				sessionKey := ""
				workDir := ""
				createdAt := t.CreatedAt
				lastActivity := t.UpdatedAt
				if isDedicated && projID != "" {
					sessionKey = terminal.ProjectSessionKey(projID, t.ID)
					sessID = sessionKey
					workDir = terminal.ReadProjectWorkerWorkDir(sessionKey)
					if workDir == "" {
						workDir = terminal.ReadProjectWorkerWorkDir(projID)
					}
				} else if latest != nil {
					sessID = "runner-sess-" + latest.ID
					if latest.StartedAt != nil && !latest.StartedAt.IsZero() {
						createdAt = *latest.StartedAt
					}
				}
				if lastActivity.IsZero() {
					lastActivity = createdAt
				}

				agentName := t.AssignedAgent
				attemptID := ""
				if latest != nil {
					attemptID = latest.ID
					if agentName == "" {
						agentName = latest.AgentName
					}
				}

				byTaskID[t.ID] = &SessionSummary{
					ID:           sessID,
					TaskID:       t.ID,
					AttemptID:    attemptID,
					SessionKey:   sessionKey,
					Title:        t.Title,
					ProjectID:    projID,
					ProjectName:  projectNames[projID],
					SourceRoomID: strings.TrimSpace(t.SourceRoomID),
					RoomName:     resolveRoomName(t.SourceRoomID),
					AgentName:    agentName,
					Status:       "running",
					IsDedicated:  isDedicated,
					CreatedAt:    createdAt.Format(time.RFC3339),
					LastActivity: lastActivity.Format(time.RFC3339),
					WorkDir:      workDir,
				}
				sortTimes[t.ID] = lastActivity
			}
		}
	}

	// Resolve the brain serving each session (harness + model) so switcher
	// lists can tell same-project terminals apart. Dedicated project
	// terminals record their brain in the worker meta at launch; runner
	// task terminals resolve through the provider account bound to the
	// attempt's agent. Optional owner: unauthenticated reads simply skip
	// account-based resolution instead of failing the whole list.
	ownerID := ""
	if s.authSvc != nil {
		if owner, err := s.authSvc.ValidateToken(ctx, auth.ExtractToken(r)); err == nil && owner != nil {
			ownerID = owner.ID
		}
	}
	var accountsByID, accountsByAgent, accountsByLabel map[string]*agent.ProviderAccount
	accountsLoaded := false
	loadAccounts := func() {
		if accountsLoaded {
			return
		}
		accountsLoaded = true
		if ownerID == "" {
			return
		}
		list, err := agent.ListProviderAccounts(ownerID)
		if err != nil {
			return
		}
		accountsByID = make(map[string]*agent.ProviderAccount, len(list))
		accountsByAgent = make(map[string]*agent.ProviderAccount)
		accountsByLabel = make(map[string]*agent.ProviderAccount, len(list))
		for _, acct := range list {
			if acct == nil || acct.Legacy {
				continue
			}
			if acct.ID != "" {
				accountsByID[acct.ID] = acct
			}
			if acct.AgentID != "" {
				accountsByAgent[acct.AgentID] = acct
			}
			if label := strings.ToLower(strings.TrimSpace(acct.Label)); label != "" {
				accountsByLabel[label] = acct
				accountsByLabel["@"+label] = acct
			}
		}
	}
	resolveAccount := func(accountID, agentName string) *agent.ProviderAccount {
		loadAccounts()
		if acct := accountsByID[strings.TrimSpace(accountID)]; acct != nil {
			return acct
		}
		name := strings.TrimSpace(agentName)
		if acct := accountsByAgent[name]; acct != nil {
			return acct
		}
		if acct := accountsByLabel[strings.ToLower(name)]; acct != nil {
			return acct
		}
		return accountsByLabel[strings.ToLower(strings.TrimPrefix(name, "@"))]
	}
	for _, summary := range byTaskID {
		provider, modelID, accountID, accountLabel := "", "", "", ""
		if summary.ProjectID != "" {
			metaKeys := []string{
				summary.SessionKey,
				terminal.ProjectSessionKey(summary.ProjectID, summary.TaskID),
				summary.ProjectID,
			}
			for _, key := range metaKeys {
				if strings.TrimSpace(key) == "" {
					continue
				}
				if meta, ok := terminal.ReadProjectWorkerMeta(key); ok && meta != nil {
					provider = strings.TrimSpace(meta.Provider)
					modelID = strings.TrimSpace(meta.ModelID)
					accountID = strings.TrimSpace(meta.AccountID)
					accountLabel = strings.TrimSpace(meta.AccountLabel)
					break
				}
			}
			if provider == "" {
				for _, key := range metaKeys {
					if strings.TrimSpace(key) == "" {
						continue
					}
					if info := s.projectTerminalBrainInfo(key); info != nil {
						provider = strings.TrimSpace(info.Provider)
						modelID = strings.TrimSpace(info.ModelID)
						accountID = strings.TrimSpace(info.AccountID)
						accountLabel = strings.TrimSpace(info.AccountLabel)
						break
					}
				}
			}
		}
		if acct := resolveAccount(accountID, summary.AgentName); acct != nil {
			if provider == "" {
				provider = acct.Provider
			}
			if modelID == "" {
				modelID = acct.ExecutionModelID()
			}
			if accountLabel == "" {
				accountLabel = acct.Label
			}
		}
		summary.Harness = agent.HarnessDisplayName(provider)
		summary.ModelID = strings.TrimSpace(modelID)
		summary.ModelLabel = agent.HumanizeModelID(summary.ModelID)
		summary.BrainLabel = strings.TrimSpace(accountLabel)
	}

	summaries := make([]SessionSummary, 0, len(byTaskID))
	for _, summary := range byTaskID {
		summaries = append(summaries, *summary)
	}
	sort.Slice(summaries, func(i, j int) bool {
		ti, tj := sortTimes[summaries[i].TaskID], sortTimes[summaries[j].TaskID]
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return summaries[i].TaskID < summaries[j].TaskID
	})

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"sessions": summaries,
		"count":    len(summaries),
	})
}

// handleGetActiveTerminalStatus returns status of active project terminal runners and sessions.
// GET /api/terminal/active or GET /api/v1/terminal/active
// Optional query parameter: ?project_id=... (or ?id=...)
func (s *Server) handleGetActiveTerminalStatus(w http.ResponseWriter, r *http.Request) {
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}

	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		projectID = strings.TrimSpace(r.URL.Query().Get("id"))
	}

	if projectID != "" {
		active := s.terminalManager.GetProjectActiveRunner(projectID)
		if active == nil {
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"active":     false,
				"project_id": projectID,
			})
			return
		}
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"active":        true,
			"project_id":    active.ProjectID,
			"task_id":       active.TaskID,
			"pid":           active.PID,
			"created_at":    active.CreatedAt.Format(time.RFC3339),
			"last_activity": active.LastActivity.Format(time.RFC3339),
			"recent_output": active.RecentOutput,
		})
		return
	}

	activeRunners := s.terminalManager.ActiveProjectRunners()
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"active":   len(activeRunners) > 0,
		"count":    len(activeRunners),
		"runners":  activeRunners,
		"sessions": activeRunners,
	})
}

// handleResetActiveTerminalStatus cleanly terminates and resets active terminal sessions for a project or all projects.
// DELETE /api/terminal/active or DELETE /api/v1/terminal/active
// Optional query parameter: ?project_id=... (or ?id=...)
func (s *Server) handleResetActiveTerminalStatus(w http.ResponseWriter, r *http.Request) {
	if s.terminalManager == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "terminal manager is not configured")
		return
	}

	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		projectID = strings.TrimSpace(r.URL.Query().Get("id"))
	}

	if projectID != "" {
		_ = terminal.TerminateProjectWorker(projectID)
		_ = s.terminalManager.CloseProjectSession(projectID)
		if s.taskSvc != nil {
			_ = s.taskSvc.FinishTaskLaunches(r.Context(), projectID, "stopped")
		}
		s.kickTaskLaunches()
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":     "reset",
			"project_id": projectID,
		})
		return
	}

	_ = s.terminalManager.CloseAll()
	s.kickTaskLaunches()
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "reset_all",
	})
}

// handleCloseTaskTerminalSession terminates an active terminal session for a task.
// DELETE /api/tasks/{id}/terminal or DELETE /api/v1/tasks/{id}/terminal
func (s *Server) handleCloseTaskTerminalSession(w http.ResponseWriter, r *http.Request) {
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

	if s.taskSvc != nil {
		if detail, err := s.taskSvc.GetTaskDetail(r.Context(), taskID); err == nil && detail != nil {
			if task.IsDedicatedTerminalTitle(detail.Title) || (detail.LatestAttempt != nil && detail.LatestAttempt.RunnerID == "local_terminal") {
				projID := detail.ProjectID
				if projID == "" && len(detail.ProjectIDs) > 0 {
					projID = detail.ProjectIDs[0]
				}
				if projID != "" {
					s.markProjectTerminalStopped(projID)
					_ = s.terminalManager.ResetProjectSession(projID)
				}
			}
		}
	}

	_ = terminal.TerminateProjectWorker(taskID)
	if s.terminalManager != nil {
		_ = s.terminalManager.CloseSession(taskID)
	}
	s.kickTaskLaunches()

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "closed",
		"task_id": taskID,
	})
}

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

// storeBrainHandoff parks one assembled handoff summary for the next spawn
// of the given terminal session key. Only one summary is kept per session:
// a newer switch supersedes an unconsumed older one.
func (s *Server) storeBrainHandoff(sessionKey, summary string) {
	if s == nil || strings.TrimSpace(sessionKey) == "" || strings.TrimSpace(summary) == "" {
		return
	}
	s.brainHandoffs.Store(sessionKey, summary)
}

// peekBrainHandoff returns the pending summary without consuming it (the
// explicit launch path clears it only after a successful spawn).
func (s *Server) peekBrainHandoff(sessionKey string) string {
	if s == nil {
		return ""
	}
	if v, ok := s.brainHandoffs.Load(sessionKey); ok {
		summary, _ := v.(string)
		return summary
	}
	return ""
}

// takeBrainHandoff consumes the pending summary (attach-spawned worker path).
func (s *Server) takeBrainHandoff(sessionKey string) string {
	if s == nil {
		return ""
	}
	if v, ok := s.brainHandoffs.LoadAndDelete(sessionKey); ok {
		summary, _ := v.(string)
		return summary
	}
	return ""
}

func (s *Server) clearBrainHandoff(sessionKey string) {
	if s != nil {
		s.brainHandoffs.Delete(sessionKey)
	}
}

type brainHandoffInputs struct {
	previousLabel     string
	previousModel     string
	taskTitle         string
	taskInstructions  string
	branch            string
	gitStatusLines    []string
	recentCommits     string
	sessionLogExcerpt string
}

// buildBrainHandoffSummaryText renders the server-assembled handoff prompt.
// Everything in it is material the server already holds (retained attempt
// log tail, git status, task instructions) — never a summary requested from
// the outgoing brain, which at 1% quota may be unable to answer.
func buildBrainHandoffSummaryText(in brainHandoffInputs) string {
	var b strings.Builder
	b.WriteString("[Handoff sesi terminal Cuan]\n")
	b.WriteString("Kamu menggantikan brain sebelumnya")
	if in.previousLabel != "" || in.previousModel != "" {
		b.WriteString(" (" + strings.Join(nonEmptyStrings(in.previousLabel, in.previousModel), " · ") + ")")
	}
	b.WriteString(" pada terminal ini. Workdir dan branch tidak berubah; semua pekerjaan di disk — termasuk perubahan yang belum commit — utuh seperti yang ditinggalkan brain sebelumnya.\n")
	b.WriteString("Lanjutkan pekerjaan dari ringkasan berikut. Verifikasi kondisi disk sendiri (git status, file terkait) sebelum mengubah apa pun, dan jangan ulangi pekerjaan yang sudah tercatat selesai.\n")
	if strings.TrimSpace(in.taskTitle) != "" || strings.TrimSpace(in.taskInstructions) != "" {
		b.WriteString("\n## Task yang sedang dikerjakan\n")
		if strings.TrimSpace(in.taskTitle) != "" {
			b.WriteString(strings.TrimSpace(in.taskTitle) + "\n")
		}
		if strings.TrimSpace(in.taskInstructions) != "" {
			b.WriteString(truncateRunesHead(strings.TrimSpace(in.taskInstructions), 600) + "\n")
		}
	}
	b.WriteString("\n## Kondisi workspace (git)\n")
	if strings.TrimSpace(in.branch) != "" {
		b.WriteString("Branch: " + strings.TrimSpace(in.branch) + "\n")
	}
	if strings.TrimSpace(in.recentCommits) != "" {
		b.WriteString("Commit terakhir:\n" + strings.TrimSpace(in.recentCommits) + "\n")
	}
	if len(in.gitStatusLines) == 0 {
		b.WriteString("Status: bersih (tidak ada perubahan belum commit).\n")
	} else {
		b.WriteString("Perubahan belum commit:\n")
		for _, line := range in.gitStatusLines {
			b.WriteString(line + "\n")
		}
	}
	if strings.TrimSpace(in.sessionLogExcerpt) != "" {
		b.WriteString("\n## Jejak sesi terakhir (log attempt, sudah teredaksi)\n")
		b.WriteString(strings.TrimSpace(in.sessionLogExcerpt) + "\n")
	}
	b.WriteString("\nCatatan: ringkasan ini dirakit otomatis Cuan dari log terminal + status git, bukan ingatan penuh sesi sebelumnya — nuansa percakapan bisa hilang di tengah jalan.\n")
	return b.String()
}

func nonEmptyStrings(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

func truncateRunesHead(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func truncateRunesTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return "…" + string(r[len(r)-max:])
}

// buildBrainHandoffSummary gathers the outgoing session's material: the
// retained attempt log tail and live git context of the SAME workdir the
// replacement brain will open in. Degrades to context-only when no attempt
// log exists (attach-spawned worker sessions never create one).
func (s *Server) buildBrainHandoffSummary(ctx context.Context, projID, taskID, workDir string, previous *projectTerminalBrainInfo) string {
	in := brainHandoffInputs{}
	if previous != nil {
		in.previousLabel = previous.AccountLabel
		in.previousModel = previous.ModelID
	}

	attemptID := ""
	if taskID != "" && s.terminalManager != nil {
		if hist := s.terminalManager.GetTaskHistory(taskID); len(hist) > 0 {
			attemptID = hist[len(hist)-1].AttemptID
		}
	}
	if taskID != "" && s.taskSvc != nil {
		if detail, err := s.taskSvc.GetTaskDetail(ctx, taskID); err == nil && detail != nil {
			in.taskTitle = detail.Title
			in.taskInstructions = executionpolicy.NormalizeManagedInstructions(detail.Instructions)
			if attemptID == "" && detail.LatestAttempt != nil {
				attemptID = detail.LatestAttempt.ID
			}
		}
	}
	if attemptID != "" && s.taskSvc != nil {
		if logs, err := s.taskSvc.GetAttemptLogs(ctx, attemptID, 0, 1000); err == nil {
			lines := make([]string, 0, len(logs))
			for _, rec := range logs {
				if rec == nil {
					continue
				}
				if line := strings.TrimSpace(rec.Line); line != "" {
					lines = append(lines, line)
				}
			}
			if len(lines) > 60 {
				lines = lines[len(lines)-60:]
			}
			in.sessionLogExcerpt = truncateRunesTail(strings.Join(lines, "\n"), 3500)
		}
	}
	if strings.TrimSpace(workDir) != "" {
		in.branch = runGitText(ctx, workDir, "branch", "--show-current")
		in.recentCommits = runGitText(ctx, workDir, "log", "--oneline", "-3")
		status := runGitText(ctx, workDir, "status", "--porcelain")
		if status != "" {
			lines := strings.Split(status, "\n")
			if len(lines) > 40 {
				in.gitStatusLines = append(lines[:40], fmt.Sprintf("… dan %d file lain", len(lines)-40))
			} else {
				in.gitStatusLines = lines
			}
		}
	}
	return buildBrainHandoffSummaryText(in)
}

func runGitText(ctx context.Context, workDir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", workDir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

type projectTerminalBrainInfo struct {
	AccountID    string `json:"account_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	Provider     string `json:"provider,omitempty"`
}

type projectTerminalBrainState struct {
	active             *projectTerminalBrainInfo
	preferredAccountID string
	lastStoppedID      string
	rotateOffset       int
}

func (s *Server) ensureProjectTerminalStateLocked(projID string) *projectTerminalBrainState {
	if s.projectTerminalState == nil {
		s.projectTerminalState = make(map[string]*projectTerminalBrainState)
	}
	st, ok := s.projectTerminalState[projID]
	if !ok {
		st = &projectTerminalBrainState{}
		s.projectTerminalState[projID] = st
	}
	return st
}

// boundBrainModel returns the model configured on the provider account bound
// to this agent identity. The second result reports whether such an account
// exists at all: a bound account with an empty model is an intentional Auto
// choice and still outranks the identity's stale connect-time copy.
func boundBrainModel(ownerID string, registered *db.Agent) (string, bool) {
	if registered == nil || strings.TrimSpace(ownerID) == "" {
		return "", false
	}
	acct, err := agent.ProviderAccountForConnection(ownerID, registered.ID, registered.ConnectionID)
	if err != nil || acct == nil {
		return "", false
	}
	return strings.TrimSpace(acct.ExecutionModelID()), true
}

// prepareBrainHarnessConfig writes the BYOK harness config for a leased brain
// into its profile home and returns the environment the CLI needs. It reports
// false for subscription brains (agy, Google login), which manage their own
// credentials.
func (s *Server) prepareBrainHarnessConfig(brain *agent.ProviderAccount, home, model string) ([]string, bool) {
	if brain == nil || s.AIProviderStore() == nil {
		return nil, false
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" || provider == "agy" || provider == "antigravity" || provider == "google" {
		return nil, false
	}
	key, err := s.AIProviderStore().GetDecryptedAPIKey(provider)
	if err != nil || key == "" {
		return nil, false
	}
	cfg := s.AIProviderStore().GetConfig(provider)
	baseURL := cfg.BaseURL
	if baseURL == "" {
		// Only providers that ship an official endpoint may default to one.
		baseURL = s.defaultEndpointForProvider(provider)
	}
	harnessModel := model
	if harnessModel == "" || harnessModel == "default" {
		harnessModel = cfg.DefaultModel
	}
	if harnessModel == "" || harnessModel == "default" {
		return nil, false
	}
	customProviderID := ""
	if strings.EqualFold(provider, agent.HarnessOpenCode) {
		customProviderID = strings.ToLower(strings.TrimSpace(brain.Label))
	}
	if err := agent.PrepareHarnessCustomConfig(provider, home, key, baseURL, harnessModel, 128000, customProviderID); err != nil {
		return nil, false
	}
	// AntigravityProfileEnvironment redirects XDG_CONFIG_HOME into the profile,
	// so OpenCode is told explicitly where its config lives rather than relying
	// on the default ~/.config path.
	customEnv := agent.HarnessCustomEnv(provider, key, baseURL, harnessModel, home, 128000)
	return customEnv, true
}

// defaultEndpointForProvider returns the official API endpoint for providers
// Cuan can address without user configuration. OpenCode deliberately has none:
// it runs on the endpoint the user supplied.
func (s *Server) defaultEndpointForProvider(provider string) string {
	switch provider {
	case "claude", "anthropic":
		return "https://api.anthropic.com"
	case "codex", "openai":
		return "https://api.openai.com/v1"
	case "grok", "xai":
		return "https://api.x.ai/v1"
	default:
		return ""
	}
}

func (s *Server) localServerBaseURL() string {
	if s != nil {
		if u := strings.TrimRight(strings.TrimSpace(s.taskAgentURL), "/"); u != "" {
			return u
		}
		if s.cfg != nil {
			if u := strings.TrimRight(strings.TrimSpace(s.cfg.RunnerServerURL), "/"); u != "" {
				return u
			}
			if port := strings.TrimSpace(s.cfg.ServerPort); port != "" {
				return "http://127.0.0.1:" + port
			}
		}
	}
	return "http://127.0.0.1:8080"
}

func (s *Server) resolveProjectTerminalAgentID(ctx context.Context, requestedAgentID string, selectedBrain *agent.ProviderAccount) string {
	if norm := mcp.NormalizeSkillAgentID(requestedAgentID); norm != "" {
		return norm
	}
	if s != nil && s.agentRepo != nil && selectedBrain != nil {
		if agents, err := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); err == nil && len(agents) > 0 {
			if connID := strings.TrimSpace(selectedBrain.ConnectionID); connID != "" {
				var matched []string
				for _, a := range agents {
					if strings.TrimSpace(a.ConnectionID) == connID && strings.TrimSpace(a.ID) != "" {
						matched = append(matched, a.ID)
					}
				}
				if len(matched) == 1 {
					return matched[0]
				}
				for _, id := range matched {
					if id == "agent_cuan" {
						return id
					}
				}
			}
			provider := strings.ToLower(strings.TrimSpace(selectedBrain.Provider))
			if provider != "" && provider != "agy" && provider != "antigravity" && provider != "google" {
				var matched []string
				for _, a := range agents {
					if strings.EqualFold(strings.TrimSpace(a.Harness), provider) || strings.EqualFold(strings.TrimSpace(a.Provider), provider) {
						matched = append(matched, a.ID)
					}
				}
				if len(matched) == 1 {
					return matched[0]
				}
			}
		}
	}
	if selectedBrain != nil {
		switch strings.ToLower(strings.TrimSpace(selectedBrain.Provider)) {
		case "commandcode":
			return "agent_cc"
		case agent.ProviderOpenCode:
			return "agent_opencode"
		}
	}
	return "agent_cuan"
}

func (s *Server) projectTerminalMCPEnv(ctx context.Context, ownerID, home string, selectedBrain *agent.ProviderAccount, requestedAgentID string) []string {
	if s == nil {
		return nil
	}
	harness := ""
	if selectedBrain != nil {
		harness = selectedBrain.Provider
	}
	termAgentID := s.resolveProjectTerminalAgentID(ctx, requestedAgentID, selectedBrain)
	apiURL := s.localServerBaseURL()

	mcpEnv := map[string]string{
		"CUAN_API_URL":  apiURL,
		"CUAN_AGENT_ID": termAgentID,
	}
	out := []string{
		"CUAN_API_URL=" + apiURL,
		"CUAN_AGENT_ID=" + termAgentID,
	}
	if ownerID != "" && s.authSvc != nil {
		if token, err := s.authSvc.IssueEphemeralSession(ctx, ownerID, 7*24*time.Hour); err == nil && strings.TrimSpace(token) != "" {
			mcpEnv["CUAN_AUTH_TOKEN"] = token
			out = append(out, "CUAN_AUTH_TOKEN="+token)
		}
	}
	if strings.TrimSpace(home) != "" && db.NormalizeHarness(harness, "") != agent.HarnessCodex {
		cuanBin := agent.ResolveCuanMCPBinary()
		_ = agent.EnsureHarnessMCPConfig(harness, home, cuanBin, []string{"mcp"}, mcpEnv)
	}
	return out
}

// projectTerminalBrainInfo returns the brain a project terminal currently serves.
func (s *Server) projectTerminalBrainInfo(projID string) *projectTerminalBrainInfo {
	if projID == "" {
		return nil
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	if st, ok := s.projectTerminalState[projID]; ok && st.active != nil {
		copyInfo := *st.active
		return &copyInfo
	}
	return nil
}

// projectTerminalWantsGitLaunch reports whether a launch today would carry
// the Owner-authorized Git tools for this brain: a signed-in owner, a Codex
// brain, and a resolvable owner commit identity (the same conditions the
// launch path checks before setting CUAN_PROJECT_TERMINAL_GIT=1).
func projectTerminalWantsGitLaunch(ownerID, provider string, identityOK bool) bool {
	return ownerID != "" && identityOK && db.NormalizeHarness(provider, "") == agent.HarnessCodex
}

// projectTerminalGitIdentityOK probes the launch-time identity condition
// without mutating anything. It fails closed on error: during a database
// outage the caller keeps the live session instead of churning terminals.
func (s *Server) projectTerminalGitIdentityOK(ctx context.Context, ownerID string) bool {
	if s == nil || s.authSvc == nil || ownerID == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := s.taskCommitEnvironment(ctx, ownerID)
	return err == nil
}

// projectTerminalGitLaunchStale reports whether the live session was launched
// without the Git approvals a Codex launch today would carry. Persistent
// terminals freeze their launch capabilities into the agent process and
// survive deploys, so a session started before the Git tools (or downgraded
// when its launch-time identity check failed) could never publish a branch:
// shell Git is sandbox-blocked and the MCP tools stay unapproved. Such a
// session must be replaced on attach so the relaunch gains the approvals.
// Sessions already launched with Git, non-Codex sessions, and moments when
// the identity cannot be proven are left attached.
func (s *Server) projectTerminalGitLaunchStale(ctx context.Context, routingKey, ownerID string, launchedGitEnabled bool) bool {
	return s.projectTerminalSessionGitLaunchStale(ctx, routingKey, ownerID, launchedGitEnabled, "")
}

// projectTerminalSessionGitLaunchStale is projectTerminalGitLaunchStale with
// the live session's own harness as ground truth. sessionProvider comes from
// the session being attached (its run history command, or the worker meta
// provider) and wins over the brain recorded for the routing key: that record
// describes the project-wide terminal, so after a restart, or when a
// dedicated task runs a different harness than the project-wide terminal, it
// can name the wrong brain for the session actually being attached.
func (s *Server) projectTerminalSessionGitLaunchStale(ctx context.Context, routingKey, ownerID string, launchedGitEnabled bool, sessionProvider string) bool {
	if launchedGitEnabled || ownerID == "" {
		return false
	}
	provider := strings.TrimSpace(sessionProvider)
	if provider == "" {
		if active := s.activeProjectTerminalBrain(routingKey); active != nil {
			provider = active.Provider
		}
	}
	if db.NormalizeHarness(provider, "") != agent.HarnessCodex {
		return false
	}
	return projectTerminalWantsGitLaunch(ownerID, provider, s.projectTerminalGitIdentityOK(ctx, ownerID))
}

// projectTerminalReplaceAllowed is a churn circuit breaker for session
// replacement on attach. A requested-vs-recorded brain mismatch that the
// spawn path cannot satisfy (the requested brain is unleaseable, so every
// spawn legitimately lands on another brain) would otherwise replace the
// session on every attach: each cycle terminates and respawns the harness,
// which never paints and leaks processes while the terminal sits on
// "Preparing" forever. Legitimate Owner-driven switches are human-paced
// and unaffected by a 3s window.
func (s *Server) projectTerminalReplaceAllowed(sessionKey string) bool {
	if sessionKey == "" {
		return true
	}
	s.projectTerminalReplaceMu.Lock()
	defer s.projectTerminalReplaceMu.Unlock()
	if s.projectTerminalLastReplace == nil {
		s.projectTerminalLastReplace = make(map[string]time.Time)
	}
	if last, ok := s.projectTerminalLastReplace[sessionKey]; ok && time.Since(last) < 3*time.Second {
		return false
	}
	s.projectTerminalLastReplace[sessionKey] = time.Now()
	return true
}

// projectTerminalBelongsToAnotherBrain reports whether the live project
// terminal belongs to a brain other than the requested one. A terminal with no
// recorded brain (e.g. an unowned session) cannot be proven to belong to the
// requested brain, so it is replaced too. An empty request keeps the default
// attach behaviour.
func (s *Server) projectTerminalBelongsToAnotherBrain(projID, requestedAccountID string) bool {
	if requestedAccountID == "" {
		return false
	}
	active := s.activeProjectTerminalBrain(projID)
	if active == nil || active.AccountID == "" {
		return true
	}
	return active.AccountID != requestedAccountID
}

func (s *Server) recordProjectTerminalBrain(projID string, brain *agent.ProviderAccount, model string) {
	if projID == "" {
		return
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	if brain == nil {
		st.active = nil
		return
	}
	st.active = &projectTerminalBrainInfo{
		AccountID:    brain.ID,
		AccountLabel: brain.Label,
		ModelID:      model,
		Provider:     brain.Provider,
	}
}

func (s *Server) setProjectTerminalPreferredBrain(projID string, brain *agent.ProviderAccount, model string) {
	if projID == "" || brain == nil {
		return
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	st.preferredAccountID = brain.ID
	st.active = &projectTerminalBrainInfo{
		AccountID:    brain.ID,
		AccountLabel: brain.Label,
		ModelID:      model,
		Provider:     brain.Provider,
	}
}

func (s *Server) markProjectTerminalStopped(projID string) {
	if projID == "" {
		return
	}
	meta, hasMeta := terminal.ReadProjectWorkerMeta(projID)
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	if st.active != nil && st.active.AccountID != "" {
		st.lastStoppedID = st.active.AccountID
	} else if hasMeta && meta.AccountID != "" {
		st.lastStoppedID = meta.AccountID
	}
	st.active = nil
	st.preferredAccountID = ""
	st.rotateOffset++
}

func (s *Server) bumpProjectTerminalRotateOffset(projID string) int {
	if projID == "" {
		return 0
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	st.rotateOffset++
	return st.rotateOffset
}

func (s *Server) consumeProjectTerminalPreference(projID string) (preferredAccountID, lastStoppedID string, rotateOffset int) {
	if projID == "" {
		return "", "", 0
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st, ok := s.projectTerminalState[projID]
	if !ok {
		return "", "", 0
	}
	preferredAccountID = st.preferredAccountID
	st.preferredAccountID = ""
	return preferredAccountID, st.lastStoppedID, st.rotateOffset
}

func (s *Server) activeProjectTerminalBrain(projID string) *projectTerminalBrainInfo {
	if projID == "" {
		return nil
	}
	if meta, ok := terminal.ReadProjectWorkerMeta(projID); ok && (meta.AccountID != "" || meta.ModelID != "") {
		return &projectTerminalBrainInfo{
			AccountID:    meta.AccountID,
			AccountLabel: meta.AccountLabel,
			ModelID:      meta.ModelID,
			Provider:     meta.Provider,
		}
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	if st, ok := s.projectTerminalState[projID]; ok && st.active != nil {
		copyInfo := *st.active
		return &copyInfo
	}
	return nil
}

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
			_, _ = s.taskSvc.UpdateTask(r.Context(), taskID, "runner", task.UpdateTaskRequest{Status: &status})
			if candidate, cErr := s.ensureTaskLaunchCandidate(r.Context(), taskID, payload.RequestID, ownerID, payload.AgentID, payload.Revision); cErr == nil && candidate != nil {
				_, _ = s.taskSvc.SaveLaunch(r.Context(), *candidate)
			}
		}
		if s.projectStudioRepo != nil {
			_ = s.projectStudioRepo.UpdateTaskStatus(r.Context(), taskID, "queued")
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
	if !needsVision && tDetail != nil && tDetail.SourceRoomID != "" && tDetail.SourceMessageID != "" && s.projectStudioRepo != nil {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			if requests, e := store.ListInboxRequests(r.Context(), tDetail.SourceRoomID); e == nil {
				for _, q := range requests {
					if q.MessageID == tDetail.SourceMessageID && q.OwnerID == ownerID {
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
			_ = s.projectStudioRepo.UpdateTask(r.Context(), pt)
			_ = s.projectStudioRepo.UpdateTaskExecution(r.Context(), taskID, "running", pt.AgentOutput)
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
					_, _ = s.taskSvc.UpdateTask(r.Context(), detail.ID, "runner", task.UpdateTaskRequest{Status: &doingStatus})
					detail.Status = task.TaskStatusDoing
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
							if q.MessageID == detail.SourceMessageID && q.OwnerID == ownerID {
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
					_ = s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "Another attempt became active before this launch started.")
				}
				respondJSONError(w, 409, task.ActiveAttemptLaunchError)
				return
			}
			if errors.Is(err, task.ErrRequestConflict) && payload.RecoverySourceAttemptID != "" {
				if directLaunch != nil {
					_ = s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "Recovery source changed before the direct launch started.")
				}
				respondJSON(w, 409, map[string]string{"code": "recovery_superseded", "error": supersededRecoveryLaunchReason})
				return
			}
			if err != nil {
				if directLaunch != nil {
					_ = s.taskSvc.FinishLaunch(context.Background(), directLaunch.ID, directLaunch.LeaseToken, "stopped", time.Now().UTC(), "The direct launch could not create its task attempt.")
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
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Could not save task status before starting."})
				respondJSONError(w, 503, "Task status could not be saved")
				return
			}
			runningAttempt, startErr := s.taskSvc.UpdateAttemptStatus(r.Context(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
			if startErr != nil {
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Could not save attempt state before launch."})
				_ = s.taskSvc.ReconcileLocalTask(context.Background(), taskID, attempt.ID)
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

	isOwnerInteractiveTerminal := isDedicatedTerminalTask && payload.ownerInteractive && sourceRoom == ""
	var reportEnv []string
	reportToken := ""
	reportCleanup := func() {}
	if attempt != nil {
		if workDir == "" {
			workDir, err = s.terminalManager.ResolveTaskWorkspace(taskID)
			if err != nil {
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Task workspace could not be prepared."})
				_ = s.taskSvc.ReconcileLocalTask(context.Background(), taskID, attempt.ID)
				respondJSONError(w, 503, "Task workspace unavailable.")
				return
			}
		}
		gitEnv, identityError := s.taskCommitEnvironment(r.Context(), ownerID)
		if identityError != nil {
			_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Task Git identity is unavailable. Execution did not start."})
			_ = s.taskSvc.ReconcileLocalTask(context.Background(), taskID, attempt.ID)
			respondJSONError(w, 409, identityError.Error())
			return
		}
		sessionContext += "\n## Workspace\n" + workDir + "\n"
		var extra string
		if !isOwnerInteractiveTerminal {
			reportEnv, extra, reportToken, reportCleanup, err = s.issueTaskAgent(context.WithValue(r.Context(), taskAgentWorkspaceKey{}, workDir), taskID, attempt.ID, agentID, sessionContext)
			if err != nil {
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Task reporting tools could not be prepared. Execution did not start."})
				_ = s.taskSvc.ReconcileLocalTask(context.Background(), taskID, attempt.ID)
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
			if detail != nil && !executionpolicy.StandaloneArtifactWork(detail.Instructions) {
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
			_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Read-only repository baseline could not be verified. Execution did not start."})
			_ = s.taskSvc.ReconcileLocalTask(context.Background(), taskID, attempt.ID)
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
					_ = s.projectStudioRepo.UpdateTaskExecution(ctx, taskID, h.Status, fmt.Sprintf("Runner exited with code %d (%s). Review the result and verification evidence.", h.ExitCode, h.Status))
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
							_, _ = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Read-only repository state changed or could not be verified. Existing files were preserved."})
							_ = s.taskSvc.ReconcileLocalTask(ctx, taskID, attempt.ID)
							return
						}
					}
					if isDedicatedTerminalTask {
						// Dedicated interactive terminals never transition to 'done' or auto-stopped on exit.
						// Retain their exit in attempt history, but do not set task to 'done'.
						_, _ = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded, ExitCode: &h.ExitCode, ErrorMessage: note})
						return
					}
					if h.EndReason == "agent_report" || (ready && h.ExitCode == 0) {
						updatedAttempt, e = s.taskSvc.FinishReportedAttempt(ctx, attempt.ID, h.ExitCode)
					} else {
						updatedAttempt, e = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: state, ExitCode: &h.ExitCode, ErrorMessage: note})
					}
					if e == nil {
						// Completion outlives the HTTP request that launched the terminal.
						_ = s.taskSvc.ReconcileLocalTask(ctx, taskID, attempt.ID)
					}
					_ = s.taskSvc.FinishTaskLaunches(context.Background(), taskID, "stopped")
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
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Provider route could not be recorded. Execution did not start."})
				_ = s.taskSvc.ReconcileLocalTask(r.Context(), taskID, attempt.ID)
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
					_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusQueued})
				}
				if s.taskSvc != nil {
					_, _ = s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status})
				}
				if s.projectStudioRepo != nil {
					_ = s.projectStudioRepo.UpdateTaskStatus(context.Background(), taskID, "queued")
				}
				respondJSON(w, http.StatusConflict, map[string]string{
					"error": "Another task is actively running in this project. This task is queued to run when it finishes.",
					"code":  "project_concurrency_busy",
				})
				return
			}
			if attempt != nil {
				_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Could not start the CLI. Check its installation and the agent connection."})
				status := task.TaskStatusBlocked
				_, _ = s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status})
			}
			if s.taskSvc != nil {
				_ = s.taskSvc.FinishTaskLaunches(context.Background(), taskID, "stopped")
				s.kickTaskLaunches()
			}
			if s.projectStudioRepo != nil {
				_ = s.projectStudioRepo.UpdateTaskExecution(context.Background(), taskID, "failed", "Could not start the CLI.")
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
		_, _ = s.taskSvc.UpdateAttemptStatus(context.Background(), attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Provider quota reached on all available accounts. Your message is saved. Try again after the limit resets."})
		status := task.TaskStatusBlocked
		_, _ = s.taskSvc.UpdateTask(context.Background(), taskID, "runner", task.UpdateTaskRequest{Status: &status})
	}
	if s.projectStudioRepo != nil {
		_ = s.projectStudioRepo.UpdateTaskExecution(context.Background(), taskID, "failed", "Provider quota reached on all available accounts.")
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

func (s *Server) taskRequiresVision(ctx context.Context, ownerID string, detail *task.TaskDetailResponse, prompt, revision string) bool {
	checkText := func(text string) bool {
		if text == "" {
			return false
		}
		if strings.Contains(text, "Images require visual inspection") {
			return true
		}
		// A ban on producing screenshots is not a request for image tools or
		// frontend setup. Keep later positive requirements and attachments.
		text = executionpolicy.WithoutVisualExclusions(text)
		text = visualCaptureProhibited.ReplaceAllString(text, "")
		lower := strings.ToLower(text)
		if strings.Contains(lower, "screenshot") || strings.Contains(lower, "tangkapan layar") {
			return true
		}
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif"} {
			if strings.Contains(lower, ext) {
				return true
			}
		}
		return false
	}

	if checkText(prompt) || checkText(revision) {
		return true
	}

	if detail != nil {
		for _, criterion := range detail.DoDChecklist {
			if checkText(criterion.Text) {
				return true
			}
		}
		if checkText(projectpkg.TaskScopeInstructions(detail.Instructions)) || checkText(detail.Title) {
			return true
		}
		if s.taskHasInputImageAttachments(ctx, ownerID, detail) {
			return true
		}
	}
	return false
}

// taskHasInputImageAttachments reports whether the task carries a real
// input image the executing model must read: an undelivered image
// attachment on the task, or one attached to its source message. Images
// the task itself delivered as output never count — they are evidence for
// the verification stage, not inputs for execution.
func (s *Server) taskHasInputImageAttachments(ctx context.Context, ownerID string, detail *task.TaskDetailResponse) bool {
	if detail == nil {
		return false
	}
	delivered := taskDeliveredAttachmentIDs(detail)
	for _, att := range detail.Attachments {
		if ca, ok := att.(conversationAttachment); ok {
			if delivered[ca.ID] {
				continue
			}
			if isImageAttachmentNameOrType(ca.Name, ca.Type) {
				return true
			}
		} else if m, ok := att.(map[string]any); ok {
			if id, _ := m["id"].(string); delivered[id] {
				continue
			}
			name, _ := m["name"].(string)
			mime, _ := m["type"].(string)
			if isImageAttachmentNameOrType(name, mime) {
				return true
			}
		}
	}
	if s.projectStudioRepo != nil && detail.SourceRoomID != "" && detail.SourceMessageID != "" {
		if msg, err := s.projectStudioRepo.GetMessageByID(ctx, detail.SourceMessageID); err == nil && msg != nil {
			_, attIDs := decodeAttachmentMessage(msg.Content)
			for _, aid := range attIDs {
				if a, _, err := loadAttachment(ownerID, aid); err == nil {
					if isImageAttachmentNameOrType(a.Name, a.Type) {
						return true
					}
				} else if a, _, err := findAttachmentAcrossOwners(aid); err == nil {
					if isImageAttachmentNameOrType(a.Name, a.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}

// taskExecutionRequiresVision answers the narrower question the execution
// lease asks: must the model that *implements* this task read input
// images? Producing screenshots is not reading them — verify-ui.sh and
// the browser capture produce PNGs without model vision, and the
// LiveInspection/review stage (taskRequiresVision, runnerClaimRequiresVision)
// judges those pixels with a vision brain. Requiring vision at execution
// pinned every screenshot-DoD task to whichever catalog claimed vision
// support; in production (2026-12-12) the only in-plan vision routes were
// quota-dark agy accounts while healthy text brains sat idle, and the
// catalog fallback models that did answer vision hung outside the plan —
// tasks queued for days behind a capability their implementation never
// needed, while final visual quality stayed gated downstream either way.
func (s *Server) taskExecutionRequiresVision(ctx context.Context, ownerID string, detail *task.TaskDetailResponse, prompt, revision string) bool {
	checkExecText := func(text string) bool {
		if text == "" {
			return false
		}
		// Guidance snapshots are context, not scope; their image
		// references must not bind execution to a vision brain.
		text = projectGuidanceSnapshotBlock.ReplaceAllString(text, "")
		// The attachment directive is boilerplate for any shared file;
		// it only denotes input images when an image attachment row is
		// present in the same text (production 2026-12-12: Menu Media's
		// delegated instructions carried the room's CV PDF block).
		if strings.Contains(text, "Images require visual inspection") && imageAttachmentTypeRow.MatchString(text) {
			return true
		}
		text = executionpolicy.WithoutVisualExclusions(text)
		text = visualCaptureProhibited.ReplaceAllString(text, "")
		if inputScreenshotReference.MatchString(text) || imageReadReference.MatchString(text) {
			return true
		}
		return false
	}
	// Revisions embed the snapshotted project guidance ("always inspect
	// mobile.png…"), which is context, not task scope — strip it exactly
	// like instructions below, or guidance boilerplate binds every
	// execution to a vision brain.
	if checkExecText(prompt) || checkExecText(projectpkg.TaskScopeInstructions(revision)) {
		return true
	}
	if detail != nil {
		for _, criterion := range detail.DoDChecklist {
			if checkExecText(criterion.Text) {
				return true
			}
		}
		if checkExecText(projectpkg.TaskScopeInstructions(detail.Instructions)) || checkExecText(detail.Title) {
			return true
		}
		if s.taskHasInputImageAttachments(ctx, ownerID, detail) {
			return true
		}
	}
	return false
}

func (s *Server) terminalGitSecret() []byte {
	if s.cfg != nil && strings.TrimSpace(s.cfg.AuthSecret) != "" {
		return []byte("cuan-terminal-git:" + s.cfg.AuthSecret)
	}
	return []byte("cuan-terminal-git:dev-ephemeral-secret")
}

func (s *Server) signTerminalGitToken(projectID, ownerID string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	payload := projectID + ":" + ownerID + ":" + strconv.FormatInt(exp, 10)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, s.terminalGitSecret())
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig
}

func (s *Server) verifyTerminalGitToken(token, expectedProjectID string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", false
	}
	mac := hmac.New(sha256.New, s.terminalGitSecret())
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expectedSig, gotSig) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	fields := strings.Split(string(raw), ":")
	if len(fields) != 3 {
		return "", false
	}
	projectID, ownerID, expStr := fields[0], fields[1], fields[2]
	if projectID == "" || ownerID == "" || projectID != expectedProjectID {
		return "", false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", false
	}
	return ownerID, true
}

func (s *Server) projectTerminalGitEnv(r *http.Request, projectID, ownerID string) []string {
	if ownerID == "" || s.projectSvc == nil || projectID == "" {
		return nil
	}
	baseURL := "http://127.0.0.1:8080"
	if s.cfg != nil && strings.TrimSpace(s.cfg.ServerPort) != "" {
		baseURL = "http://127.0.0.1:" + strings.TrimPrefix(strings.TrimSpace(s.cfg.ServerPort), ":")
	}
	if r != nil && strings.HasPrefix(r.Host, "127.0.0.1:") {
		baseURL = "http://" + r.Host
	}
	askpassURL := baseURL + "/api/v1/projects/" + projectID + "/terminal/git-credentials"
	token := s.signTerminalGitToken(projectID, ownerID, 7*24*time.Hour)
	scriptPath, err := terminal.EnsureGitAskpassScript("", projectID, askpassURL, token)
	if err != nil || scriptPath == "" {
		return nil
	}
	return []string{
		"GIT_ASKPASS=" + scriptPath,
		"GIT_TERMINAL_PROMPT=0",
		"CUAN_GIT_ASKPASS_URL=" + askpassURL,
		"CUAN_GIT_ASKPASS_TOKEN=" + token,
	}
}

// projectHasRepositoryToken reports whether the project service can resolve a
// repository credential, preferring its decrypted project token.
func (s *Server) projectHasRepositoryToken(ctx context.Context, projectID string) bool {
	if s.projectSvc == nil || projectID == "" {
		return false
	}
	token, err := s.projectSvc.RepositoryToken(ctx, projectID)
	return err == nil && strings.TrimSpace(token) != ""
}

// projectDeployGitEnv reuses the terminal askpass machinery to build the git
// environment for deployment checkout commands, which run without an HTTP
// request. The terminal-scoped token is signed with the project ID as the
// owner identifier; the git-credentials endpoint scopes by project ID only.
// It returns nil when the project has no stored token, so public
// repositories keep working with anonymous fetch.
func (s *Server) projectDeployGitEnv(ctx context.Context, projectID string) []string {
	if !s.projectHasRepositoryToken(ctx, projectID) {
		return nil
	}
	return s.projectTerminalGitEnv(nil, projectID, projectID)
}

// POST /api/v1/projects/{id}/terminal/rotate-git-token
// Rotates the git askpass token for an existing terminal session without restarting the PTY.
// Overwrites the on-disk config file that cuan-git-askpass reads on every git operation,
// so the very next git push/pull inside the live terminal will use the fresh token.
func (s *Server) handleProjectTerminalRotateGitToken(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" || s.projectSvc == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	owner := auth.GetOwnerFromContext(r.Context())
	if owner == nil {
		respondJSONError(w, http.StatusUnauthorized, "Sign in to Cuan to rotate terminal token")
		return
	}
	baseURL := "http://127.0.0.1:8080"
	if s.cfg != nil && strings.TrimSpace(s.cfg.ServerPort) != "" {
		baseURL = "http://127.0.0.1:" + strings.TrimPrefix(strings.TrimSpace(s.cfg.ServerPort), ":")
	}
	askpassURL := baseURL + "/api/v1/projects/" + projectID + "/terminal/git-credentials"
	newToken := s.signTerminalGitToken(projectID, owner.ID, 7*24*time.Hour)
	if _, err := terminal.EnsureGitAskpassScript("", projectID, askpassURL, newToken); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Failed to rotate git token: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]string{"status": "rotated", "project_id": projectID})
}

// GET /api/v1/projects/{id}/terminal/git-credentials
func (s *Server) handleProjectTerminalGitCredentials(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" || s.projectSvc == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	bearer := auth.ExtractToken(r)
	if _, ok := s.verifyTerminalGitToken(bearer, projectID); !ok {
		respondJSONError(w, http.StatusUnauthorized, "Invalid or expired terminal git credential token")
		return
	}
	token, err := s.projectSvc.RepositoryToken(r.Context(), projectID)
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, projectpkg.ErrProjectNotFound) {
			status = http.StatusNotFound
		}
		respondJSONError(w, status, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]string{"token": token})
}
