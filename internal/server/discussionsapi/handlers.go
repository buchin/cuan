package discussionsapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/studio"
)

// RoomEvent represents an event pushed over Server-Sent Events (SSE).
type RoomEvent struct {
	RoomID string `json:"room_id"`
	Type   string `json:"type"`
	Data   any    `json:"data"`
}

// RoomEventBroker manages SSE client subscriptions and event fan-out per project room.
type RoomEventBroker struct {
	mu                sync.RWMutex
	subscribers       map[string]map[chan RoomEvent]struct{}
	heartbeatInterval time.Duration
}

// NewRoomEventBroker initializes a new thread-safe RoomEventBroker.
func NewRoomEventBroker() *RoomEventBroker {
	return &RoomEventBroker{
		subscribers:       make(map[string]map[chan RoomEvent]struct{}),
		heartbeatInterval: 15 * time.Second,
	}
}

// SetHeartbeatInterval configures the heartbeat interval for SSE streams.
func (b *RoomEventBroker) SetHeartbeatInterval(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.heartbeatInterval = d
}

// HeartbeatInterval returns the configured heartbeat interval.
func (b *RoomEventBroker) HeartbeatInterval() time.Duration {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.heartbeatInterval <= 0 {
		return 15 * time.Second
	}
	return b.heartbeatInterval
}

// Subscribe registers a new subscriber channel for a specific room ID.
func (b *RoomEventBroker) Subscribe(roomID string) chan RoomEvent {
	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan RoomEvent, 64)
	if b.subscribers[roomID] == nil {
		b.subscribers[roomID] = make(map[chan RoomEvent]struct{})
	}
	b.subscribers[roomID][ch] = struct{}{}
	return ch
}

// Unsubscribe removes and closes a subscriber channel for a specific room ID.
func (b *RoomEventBroker) Unsubscribe(roomID string, ch chan RoomEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if subs, ok := b.subscribers[roomID]; ok {
		if _, exists := subs[ch]; exists {
			delete(subs, ch)
			close(ch)
		}
		if len(subs) == 0 {
			delete(b.subscribers, roomID)
		}
	}
}

// Broadcast dispatches an event to all active subscribers for the given room ID.
func (b *RoomEventBroker) Broadcast(roomID string, eventType string, data any) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	subs, ok := b.subscribers[roomID]
	if !ok || len(subs) == 0 {
		return
	}

	event := RoomEvent{
		RoomID: roomID,
		Type:   eventType,
		Data:   data,
	}

	for ch := range subs {
		select {
		case ch <- event:
		default:
		}
	}
}

// SubscriberCount returns the current count of active SSE subscribers for a room ID.
func (b *RoomEventBroker) SubscriberCount(roomID string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if subs, ok := b.subscribers[roomID]; ok {
		return len(subs)
	}
	return 0
}

// SubscribedRoomIDs returns a snapshot of room IDs with at least one active subscriber.
func (b *RoomEventBroker) SubscribedRoomIDs() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()

	rooms := make([]string, 0, len(b.subscribers))
	for room := range b.subscribers {
		rooms = append(rooms, room)
	}
	return rooms
}

// CreateRoomPayload defines the JSON body for creating a discussion room.
type CreateRoomPayload struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	Topic string `json:"topic"`
}

// UpdateRoomPayload defines the JSON body for updating a discussion room.
type UpdateRoomPayload struct {
	Title string `json:"title"`
	Topic string `json:"topic"`
}

// CreateMessagePayload defines the JSON body for posting a message in a discussion room.
type CreateMessagePayload struct {
	ID         string  `json:"id,omitempty"`
	AuthorType string  `json:"author_type"`
	AuthorID   string  `json:"author_id"`
	AuthorName string  `json:"author_name"`
	Content    string  `json:"content"`
	ReplyToID  *string `json:"reply_to_id,omitempty"`
}

// DistillTaskPayload defines the JSON body for extracting tasks from room messages.
type DistillTaskPayload struct {
	MessageIDs []string `json:"message_ids,omitempty"`
	Title      string   `json:"title,omitempty"`
	BatchID    *string  `json:"batch_id,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// Handler exposes project discussion room, message, SSE event stream, and task distiller handlers.
type Handler struct {
	ProjectStudioRepo   db.ProjectStudioRepository
	AuthSvc             *auth.Service
	RoomEventBroker     *RoomEventBroker
	DistillerEngine     *studio.DistillerEngine
	EnsureBroker        func() *RoomEventBroker
	MarkRoomTitleManual func(ownerID, roomID, title string)
	PublishInbox        func(roomID string)
	DrainSignal         func() <-chan struct{}
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// CreateProjectRoom creates a new discussion room bound to a project.
func (h *Handler) CreateProjectRoom(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	var payload CreateRoomPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		respondJSONError(w, http.StatusBadRequest, "room title cannot be empty")
		return
	}

	room := db.ProjectRoom{
		ID:        payload.ID,
		ProjectID: projectID,
		Title:     title,
		Topic:     strings.TrimSpace(payload.Topic),
	}

	if err := h.ProjectStudioRepo.CreateRoom(r.Context(), &room); err != nil {
		if errors.Is(err, db.ErrDuplicateRoom) {
			respondJSONError(w, http.StatusConflict, "project room already exists")
			return
		}
		if errors.Is(err, db.ErrEmptyRoomTitle) || errors.Is(err, db.ErrEmptyProjectID) || errors.Is(err, db.ErrInvalidUUID) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create project room: "+err.Error())
		return
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(room.ID, "room.created", room.ToDTO())
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"room": room.ToDTO(),
	})
}

// ListProjectRooms retrieves all discussion rooms belonging to a project.
func (h *Handler) ListProjectRooms(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	rooms, err := h.ProjectStudioRepo.ListRoomsByProjectID(r.Context(), projectID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list project rooms: "+err.Error())
		return
	}

	dtos := make([]db.ProjectRoomDTO, len(rooms))
	for i, rm := range rooms {
		dtos[i] = rm.ToDTO()
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"rooms": dtos,
		"count": len(dtos),
	})
}

// GetProjectRoom retrieves a discussion room by its ID.
func (h *Handler) GetProjectRoom(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	room, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project room: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"room": room.ToDTO(),
	})
}

// UpdateProjectRoom updates the title and topic of a discussion room.
func (h *Handler) UpdateProjectRoom(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	var payload UpdateRoomPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		respondJSONError(w, http.StatusBadRequest, "room title cannot be empty")
		return
	}

	room, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project room: "+err.Error())
		return
	}

	room.Title = title
	if strings.TrimSpace(payload.Topic) != "" {
		room.Topic = strings.TrimSpace(payload.Topic)
	}

	if err := h.ProjectStudioRepo.UpdateRoom(r.Context(), room); err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to update project room: "+err.Error())
		return
	}

	var ownerID string
	if h.AuthSvc != nil {
		if owner, err := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r)); err == nil && owner != nil {
			ownerID = owner.ID
		}
	}
	if h.MarkRoomTitleManual != nil {
		h.MarkRoomTitleManual(ownerID, room.ID, title)
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(room.ID, "room.updated", room.ToDTO())
	}
	if h.PublishInbox != nil {
		h.PublishInbox(room.ID)
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"room": room.ToDTO(),
	})
}

// DeleteProjectRoom removes a discussion room by its ID.
func (h *Handler) DeleteProjectRoom(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	if err := h.ProjectStudioRepo.DeleteRoom(r.Context(), roomID); err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete project room: "+err.Error())
		return
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(roomID, "room.deleted", map[string]string{
			"id": roomID,
		})
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"id":     roomID,
	})
}

// CreateProjectMessage posts a new message to a discussion room and broadcasts via SSE.
func (h *Handler) CreateProjectMessage(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	if _, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID); err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to verify project room: "+err.Error())
		return
	}

	var payload CreateMessagePayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	content := strings.TrimSpace(payload.Content)
	if content == "" {
		respondJSONError(w, http.StatusBadRequest, "message content cannot be empty")
		return
	}

	authorType := strings.TrimSpace(payload.AuthorType)
	if authorType == "" {
		authorType = "user"
	}
	normAuthor, err := db.NormalizeAuthorType(authorType)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if payload.ReplyToID != nil && strings.TrimSpace(*payload.ReplyToID) != "" {
		trimmedReply := strings.TrimSpace(*payload.ReplyToID)
		if !db.IsValidUUID(trimmedReply) {
			respondJSONError(w, http.StatusBadRequest, "invalid reply_to_id uuid format")
			return
		}
		payload.ReplyToID = &trimmedReply
	} else {
		payload.ReplyToID = nil
	}

	msg := db.ProjectMessage{
		ID:         payload.ID,
		RoomID:     roomID,
		AuthorType: normAuthor,
		AuthorID:   strings.TrimSpace(payload.AuthorID),
		AuthorName: strings.TrimSpace(payload.AuthorName),
		Content:    content,
		ReplyToID:  payload.ReplyToID,
	}

	if err := h.ProjectStudioRepo.CreateMessage(r.Context(), &msg); err != nil {
		if errors.Is(err, db.ErrDuplicateMessage) {
			respondJSONError(w, http.StatusConflict, "project message already exists")
			return
		}
		if errors.Is(err, db.ErrEmptyMessageContent) || errors.Is(err, db.ErrInvalidUUID) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create project message: "+err.Error())
		return
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(roomID, "message.created", msg.ToDTO())
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"message": msg.ToDTO(),
	})
}

// ListProjectMessages lists all messages in a discussion room in chronological order.
func (h *Handler) ListProjectMessages(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	if _, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID); err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to verify project room: "+err.Error())
		return
	}

	messages, err := h.ProjectStudioRepo.ListMessagesByRoomID(r.Context(), roomID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list project messages: "+err.Error())
		return
	}

	dtos := make([]db.ProjectMessageDTO, len(messages))
	for i, m := range messages {
		dtos[i] = m.ToDTO()
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"messages": dtos,
		"count":    len(dtos),
	})
}

// DeleteProjectMessage deletes a message by its ID and broadcasts message.deleted via SSE.
func (h *Handler) DeleteProjectMessage(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	msgID := strings.TrimSpace(chi.URLParam(r, "id"))
	if msgID == "" {
		respondJSONError(w, http.StatusBadRequest, "message id is required")
		return
	}
	if !db.IsValidUUID(msgID) {
		respondJSONError(w, http.StatusBadRequest, "invalid message uuid format")
		return
	}

	msg, err := h.ProjectStudioRepo.GetMessageByID(r.Context(), msgID)
	if err != nil {
		if errors.Is(err, db.ErrMessageNotFound) {
			respondJSONError(w, http.StatusNotFound, "project message not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project message: "+err.Error())
		return
	}

	if err := h.ProjectStudioRepo.DeleteMessage(r.Context(), msgID); err != nil {
		if errors.Is(err, db.ErrMessageNotFound) {
			respondJSONError(w, http.StatusNotFound, "project message not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete project message: "+err.Error())
		return
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(msg.RoomID, "message.deleted", map[string]string{
			"id":      msgID,
			"room_id": msg.RoomID,
		})
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"id":     msgID,
	})
}

// StreamRoomEvents handles real-time Server-Sent Events (SSE) for discussion rooms.
func (h *Handler) StreamRoomEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		respondJSONError(w, http.StatusInternalServerError, "streaming unsupported: flusher unavailable")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	if h.ProjectStudioRepo != nil {
		if _, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID); err != nil {
			if errors.Is(err, db.ErrRoomNotFound) {
				respondJSONError(w, http.StatusNotFound, "project room not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to get project room: "+err.Error())
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	broker := h.RoomEventBroker
	if broker == nil && h.EnsureBroker != nil {
		broker = h.EnsureBroker()
	}
	if broker == nil {
		broker = NewRoomEventBroker()
	}
	clientChan := broker.Subscribe(roomID)
	defer broker.Unsubscribe(roomID, clientChan)

	fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"connected\",\"room_id\":\"%s\"}\n\n", roomID)
	flusher.Flush()

	heartbeatInterval := broker.HeartbeatInterval()
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	var drain <-chan struct{}
	if h.DrainSignal != nil {
		drain = h.DrainSignal()
	}

	for {
		select {
		case <-drain:
			return
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprintf(w, ": heartbeat\n\nevent: ping\ndata: {\"timestamp\":\"%s\"}\n\n", time.Now().UTC().Format(time.RFC3339))
			flusher.Flush()
		case ev, ok := <-clientChan:
			if !ok {
				return
			}
			dataBytes, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(dataBytes))
			flusher.Flush()
		}
	}
}

// DistillTaskFromRoom analyzes room message history and distills a structured task draft.
func (h *Handler) DistillTaskFromRoom(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	roomID := strings.TrimSpace(chi.URLParam(r, "id"))
	if roomID == "" {
		respondJSONError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, http.StatusBadRequest, "invalid room uuid format")
		return
	}

	room, err := h.ProjectStudioRepo.GetRoomByID(r.Context(), roomID)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			respondJSONError(w, http.StatusNotFound, "project room not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project room: "+err.Error())
		return
	}

	var payload DistillTaskPayload
	if r.ContentLength > 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload)
	}

	messages, err := h.ProjectStudioRepo.ListMessagesByRoomID(r.Context(), roomID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list messages for distiller: "+err.Error())
		return
	}

	distiller := h.DistillerEngine
	if distiller == nil {
		distiller = studio.DefaultDistiller
	}

	opts := studio.DistillOptions{
		Title:      payload.Title,
		MessageIDs: payload.MessageIDs,
		BatchID:    payload.BatchID,
		Tags:       payload.Tags,
	}

	res, err := distiller.DistillWithResult(r.Context(), room, messages, opts)
	if err != nil || res == nil || res.Task == nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to distill task from discussion: "+err.Error())
		return
	}

	task := res.Task

	if err := h.ProjectStudioRepo.CreateTask(r.Context(), task); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to persist distilled task: "+err.Error())
		return
	}

	if h.RoomEventBroker != nil {
		h.RoomEventBroker.Broadcast(roomID, "task.distilled", task.ToDTO())
	}

	resp := map[string]any{
		"task":                     task.ToDTO(),
		"distilled_from_messages": len(messages),
		"explicit_dod_count":      res.ExplicitDoDCount,
		"inferred_dod_count":      res.InferredDoDCount,
	}
	if res.ExecutionDispatch != nil {
		resp["execution_dispatch"] = res.ExecutionDispatch
	}

	respondJSON(w, http.StatusCreated, resp)
}

// DistillTaskFromMessages extracts structured task title, description, and DoD checklist items.
func DistillTaskFromMessages(room *db.ProjectRoom, messages []db.ProjectMessage, payload DistillTaskPayload) *db.ProjectTask {
	opts := studio.DistillOptions{
		Title:      payload.Title,
		MessageIDs: payload.MessageIDs,
		BatchID:    payload.BatchID,
		Tags:       payload.Tags,
	}
	return studio.DefaultDistiller.Distill(room, messages, opts)
}
