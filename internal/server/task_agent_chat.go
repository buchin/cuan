package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func isIsolatedTaskRoom(room *db.ProjectRoom, taskID string) bool {
	return room != nil &&
		room.ActorType == db.ActorTypeTaskSession &&
		strings.TrimSpace(room.CreatedByTaskID) != "" &&
		room.CreatedByTaskID == taskID
}

func (s *Server) requireIsolatedTaskRoom(w http.ResponseWriter, r *http.Request, g taskAgentGrant) (*db.ProjectRoom, bool) {
	if s.projectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Conversations are unavailable")
		return nil, false
	}
	roomID := strings.TrimSpace(chi.URLParam(r, "roomID"))
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusForbidden, "bound task sessions can only access isolated test rooms they created; access to Owner rooms is denied")
		return nil, false
	}
	room, err := s.projectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "Conversation room not found")
			return nil, false
		}
		respondJSONError(w, http.StatusServiceUnavailable, "Could not load conversation room")
		return nil, false
	}
	if !isIsolatedTaskRoom(room, g.TaskID) {
		respondJSONError(w, http.StatusForbidden, "bound task sessions can only access isolated test rooms they created; access to Owner rooms is denied")
		return nil, false
	}
	return room, true
}

func (s *Server) isReadableInternalRoom(_ *http.Request, g taskAgentGrant, room *db.ProjectRoom) bool {
	if room == nil {
		return false
	}
	if isIsolatedTaskRoom(room, g.TaskID) {
		return true
	}
	// Never expose another task's isolated test room.
	if room.ActorType == db.ActorTypeTaskSession && strings.TrimSpace(room.CreatedByTaskID) != "" {
		return false
	}
	// Internal-team tasks can read both internal and customer conversations read-only
	// for full support/debugging context. Customer-scoped tasks remain strictly isolated.
	return true
}

func (s *Server) requireReadableTaskRoom(w http.ResponseWriter, r *http.Request, g taskAgentGrant, latest interface{}) (*db.ProjectRoom, bool) {
	if s.projectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Conversations are unavailable")
		return nil, false
	}
	roomID := strings.TrimSpace(chi.URLParam(r, "roomID"))
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusForbidden, "conversation room ID must be a valid room UUID")
		return nil, false
	}
	room, err := s.projectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "Conversation room not found")
			return nil, false
		}
		respondJSONError(w, http.StatusServiceUnavailable, "Could not load conversation room")
		return nil, false
	}
	_ = latest
	if isIsolatedTaskRoom(room, g.TaskID) {
		return room, true
	}
	if detail, ok := latest.(*task.TaskDetailResponse); ok && s.taskIsCustomerScoped(r.Context(), detail) {
		respondJSONError(w, http.StatusForbidden, "customer-scoped tasks cannot read other conversations")
		return nil, false
	}
	if !s.isReadableInternalRoom(r, g, room) {
		respondJSONError(w, http.StatusForbidden, "access to this conversation room is denied")
		return nil, false
	}
	return room, true
}

func (s *Server) handleTaskAgentChatCreate(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		AgentID   string `json:"agent_id"`
		RequestID string `json:"request_id"`
		ProjectID string `json:"project_id,omitempty"`
		Title     string `json:"title,omitempty"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || !db.IsValidUUID(req.RequestID) {
		respondJSONError(w, http.StatusBadRequest, "A valid conversation request ID is required")
		return
	}
	if s.agentRepo == nil || s.projectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Conversations are unavailable")
		return
	}

	if existing, _ := s.projectStudioRepo.GetRoomByID(r.Context(), req.RequestID); existing == nil {
		if cuan, e := s.agentRepo.GetAgentByID(r.Context(), db.AgentIDCuan); e == nil && cuan != nil {
			req.AgentID = cuan.ID
		}
	}
	a, err := s.agentRepo.GetAgentByID(r.Context(), req.AgentID)
	if err != nil || a == nil || !a.Enabled {
		respondJSONError(w, http.StatusNotFound, "Agent is unavailable")
		return
	}

	inboxRoomResolutionMu.Lock()
	defer inboxRoomResolutionMu.Unlock()

	room, err := s.projectStudioRepo.GetRoomByID(r.Context(), req.RequestID)
	if err == nil && room != nil {
		if !isIsolatedTaskRoom(room, g.TaskID) {
			respondJSONError(w, http.StatusForbidden, "bound task sessions can only access isolated test rooms they created; access to Owner rooms is denied")
			return
		}
		if room.Topic != "agent-topic:"+a.ID {
			respondJSONError(w, http.StatusConflict, "Request ID belongs to another conversation")
			return
		}
	} else {
		now := time.Now().UTC()
		title := strings.TrimSpace(req.Title)
		if len([]rune(title)) > 200 {
			respondJSONError(w, http.StatusBadRequest, "Use a conversation title up to 200 characters")
			return
		}
		if title == "" {
			title = "Task Test Conversation"
		}
		projectID := "default"
		if latest != nil && strings.TrimSpace(latest.ProjectID) != "" && (req.ProjectID == "" || strings.EqualFold(req.ProjectID, "default")) {
			projectID = latest.ProjectID
		} else if s.projectSvc != nil && req.ProjectID != "" && !strings.EqualFold(req.ProjectID, "default") {
			if p, err := s.projectSvc.Get(r.Context(), req.ProjectID); err == nil && p != nil && !p.IsArchived {
				projectID = p.ID
			} else if projects, err := s.projectSvc.List(r.Context()); err == nil {
				for _, candidate := range projects {
					if !candidate.IsArchived && (strings.EqualFold(candidate.Name, req.ProjectID) || strings.EqualFold(candidate.RepoName, req.ProjectID) || strings.EqualFold(candidate.ID, req.ProjectID)) {
						projectID = candidate.ID
						break
					}
				}
			}
		}
		room = &db.ProjectRoom{
			ID:              req.RequestID,
			ProjectID:       projectID,
			Title:           title,
			Topic:           "agent-topic:" + a.ID,
			ActorType:       db.ActorTypeTaskSession,
			ActorHandle:     db.TaskSessionActorHandle,
			CreatedByTaskID: g.TaskID,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err = s.projectStudioRepo.CreateRoom(r.Context(), room); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Could not save the conversation. Retry using the same request ID.")
			return
		}
	}

	respondJSON(w, http.StatusOK, ChatContact{
		ID:              "topic_" + room.ID,
		AgentID:         a.ID,
		AgentName:       a.Name,
		Type:            "agent",
		Name:            room.Title,
		Avatar:          a.Avatar,
		Status:          "idle",
		ConversationID:  room.ID,
		ActorType:       room.ActorType,
		ActorHandle:     room.ActorHandle,
		CreatedByTaskID: room.CreatedByTaskID,
		UpdatedAt:       room.UpdatedAt,
	})
}

func (s *Server) handleTaskAgentChatList(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.projectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Conversations are unavailable")
		return
	}

	allRooms, err := s.projectStudioRepo.ListAllRooms(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not load isolated test conversations")
		return
	}
	allMessages, _ := s.projectStudioRepo.ListRecentMessages(r.Context(), 5)
	customerScoped := s.taskIsCustomerScoped(r.Context(), latest)

	contacts := make([]ChatContact, 0)
	for _, room := range allRooms {
		if customerScoped {
			if !isIsolatedTaskRoom(&room, g.TaskID) {
				continue
			}
		} else if !s.isReadableInternalRoom(r, g, &room) {
			continue
		}
		agentID := roomAgentID(room.Topic)
		if agentID == "" {
			agentID = db.AgentIDCuan
		}
		agentName := db.DefaultAgentHandle
		avatar := "🤖"
		if s.agentRepo != nil {
			if a, err := s.agentRepo.GetAgentByID(r.Context(), agentID); err == nil && a != nil {
				agentName = a.Name
				if a.Avatar != "" {
					avatar = a.Avatar
				}
			}
		}
		last := "No messages yet."
		at := room.UpdatedAt
		if msgs := allMessages[room.ID]; len(msgs) > 0 {
			last = msgs[len(msgs)-1].Content
			at = msgs[len(msgs)-1].CreatedAt
		}
		contacts = append(contacts, ChatContact{
			ID:              "topic_" + room.ID,
			AgentID:         agentID,
			AgentName:       agentName,
			Type:            "agent",
			Name:            room.Title,
			Avatar:          avatar,
			Status:          "idle",
			ConversationID:  room.ID,
			ActorType:       room.ActorType,
			ActorHandle:     room.ActorHandle,
			CreatedByTaskID: room.CreatedByTaskID,
			LastMessage:     attachmentPreview(last),
			LastMessageAt:   at,
			UpdatedAt:       at,
			HasMessages:     true,
		})
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"contacts": contacts,
		"total":    len(contacts),
	})
}

func (s *Server) handleTaskAgentChatMessages(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	room, ok := s.requireReadableTaskRoom(w, r, g, latest)
	if !ok {
		return
	}

	targetAgentID := roomAgentID(room.Topic)
	if targetAgentID == "" {
		targetAgentID = db.AgentIDCuan
	}
	targetAgentName := db.DefaultAgentHandle
	avatar := "🤖"
	if s.agentRepo != nil {
		if ag, err := s.agentRepo.GetAgentByID(r.Context(), targetAgentID); err == nil && ag != nil {
			targetAgentName = ag.Name
			if ag.Avatar != "" {
				avatar = ag.Avatar
			}
		}
	}

	contact := ChatContact{
		ID:              "topic_" + room.ID,
		AgentID:         targetAgentID,
		AgentName:       targetAgentName,
		Type:            "agent",
		Name:            room.Title,
		Avatar:          avatar,
		Status:          "online",
		ConversationID:  room.ID,
		ActorType:       room.ActorType,
		ActorHandle:     room.ActorHandle,
		CreatedByTaskID: room.CreatedByTaskID,
	}

	limit := 50
	if l := strings.TrimSpace(r.URL.Query().Get("limit")); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
			if limit > 500 {
				limit = 500
			}
		} else if l == "all" || l == "-1" {
			limit = 0
		}
	}
	beforeID := strings.TrimSpace(r.URL.Query().Get("before_id"))

	messages, hasMore, err := s.getFormattedMessagesResultPaged(r.Context(), room.ID, "", limit, beforeID, false)
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not read Inbox history. Try again.")
		return
	}

	var requests []db.InboxRequest
	if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		requests, _ = store.ListInboxRequests(r.Context(), room.ID)
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"requests":        inboxRecoveryRequests(requests),
		"conversation_id": room.ID,
		"room_id":         room.ID,
		"contact":         contact,
		"messages":        messages,
		"has_more":        hasMore,
	})
}

func (s *Server) handleTaskAgentChatSendMessage(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	room, ok := s.requireIsolatedTaskRoom(w, r, g)
	if !ok {
		return
	}

	var payload struct {
		Message   string `json:"message"`
		Content   string `json:"content"`
		RequestID string `json:"request_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&payload) != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request")
		return
	}

	text := strings.TrimSpace(payload.Message)
	if text == "" {
		text = strings.TrimSpace(payload.Content)
	}
	if text == "" {
		respondJSONError(w, http.StatusBadRequest, "Message cannot be empty")
		return
	}
	if len([]rune(text)) > 6000 || strings.HasPrefix(text, attachmentEnvelope) {
		respondJSONError(w, http.StatusBadRequest, "Use a message up to 6000 characters")
		return
	}

	legacy := payload.RequestID == ""
	if legacy {
		payload.RequestID = db.GenerateUUID()
	}
	if !db.IsValidUUID(payload.RequestID) {
		respondJSONError(w, http.StatusBadRequest, "request_id must be a UUID")
		return
	}

	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		respondJSONError(w, http.StatusServiceUnavailable, "Inbox storage is not ready")
		return
	}

	targetAgentID := roomAgentID(room.Topic)
	if targetAgentID == "" {
		targetAgentID = db.AgentIDCuan
	}
	ownerID := ""
	if s.authSvc != nil {
		ownerID, _ = s.authSvc.OwnerID(r.Context())
	}

	now := time.Now().UTC()
	q := db.InboxRequest{
		RoomID:      room.ID,
		RequestID:   payload.RequestID,
		PayloadHash: fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		OwnerID:     ownerID,
		AgentID:     targetAgentID,
		State:       "queued",
		CreatedAt:   now,
		Deadline:    now.Add(24 * time.Hour),
	}
	user := &db.ProjectMessage{
		ID:           q.MessageID,
		RoomID:       q.RoomID,
		AuthorType:   "user",
		AuthorID:     "task_qa:" + g.TaskID,
		AuthorName:   db.TaskSessionActorHandle,
		ActorType:    db.ActorTypeTaskSession,
		ActorHandle:  db.TaskSessionActorHandle,
		SourceTaskID: g.TaskID,
		Content:      text,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	q, fresh, err := store.AcceptInboxRequest(r.Context(), q, user)
	if errors.Is(err, db.ErrInboxQueueFull) {
		respondJSONError(w, http.StatusTooManyRequests, "Queue full (20 messages). Wait or cancel a queued message.")
		return
	}
	if errors.Is(err, db.ErrInboxRequestConflict) {
		respondJSONError(w, http.StatusConflict, "Request ID has already been used for a different message")
		return
	}
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Message not accepted. Inbox storage is not ready. Try again using the same ID.")
		return
	}

	if fresh {
		s.nameAgentTopic(r.Context(), q.RoomID, text)
		s.publishInbox(q.RoomID)
		if legacy {
			s.drainInboxRoom(q.RoomID)
		} else {
			s.kickInboxRoom(q.RoomID)
		}
	}

	if !legacy {
		respondJSON(w, http.StatusAccepted, map[string]any{
			"request":            q,
			"user_message_saved": true,
			"room_id":            room.ID,
			"actor_type":         db.ActorTypeTaskSession,
			"actor_handle":       db.TaskSessionActorHandle,
			"source_task_id":     g.TaskID,
		})
		return
	}

	messages := s.getFormattedMessages(r.Context(), q.RoomID, "", false)
	response := map[string]any{
		"request":        q,
		"room_id":        room.ID,
		"actor_type":     db.ActorTypeTaskSession,
		"actor_handle":   db.TaskSessionActorHandle,
		"source_task_id": g.TaskID,
	}
	for _, m := range messages {
		if m.UUID == q.MessageID {
			response["message"] = m
		}
		if m.UUID == q.ReplyID {
			response["agent_reply"] = m
		}
	}
	status := http.StatusOK
	if q.State == "running" || q.State == "queued" {
		status = http.StatusAccepted
	}
	respondJSON(w, status, response)
}
