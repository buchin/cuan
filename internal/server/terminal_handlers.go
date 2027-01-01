package server

import (
	"context"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/task"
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
				if _, err := s.taskSvc.UpdateTask(r.Context(), taskID, "runner", task.UpdateTaskRequest{Status: &doing}); err != nil {
					log.Printf("[terminal] task=%s set doing on attach failed: %v", taskID, err)
				}
				if tDetail != nil && tDetail.LatestAttempt != nil && tDetail.LatestAttempt.Status == task.AttemptStatusRunning && s.isTaskActiveOnHost(taskID) {
					if err := s.taskSvc.RenewLocalAttemptLease(r.Context(), tDetail.LatestAttempt.ID); err != nil {
						log.Printf("[terminal] renew lease failed task=%s attempt=%s: %v", taskID, tDetail.LatestAttempt.ID, err)
					}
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
			if err := s.taskSvc.FinishTaskLaunches(r.Context(), projectID, "stopped"); err != nil {
				log.Printf("[terminal] finish launches failed project=%s: %v", projectID, err)
			}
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
