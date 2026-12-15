package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

const codexReplyCheckKind = db.InboxCodexReplyCheckKind
const codexReplyCheckAnswer = "CUAN_CODEX_OK"

type inboxCodexReplyCheckKey struct{}

func isCodexReplyCheck(q db.InboxRequest) bool {
	return len(q.Steps) > 0 && q.Steps[0].Kind == codexReplyCheckKind
}

func (s *Server) handleCodexReplyCheck(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerRole(w, r) {
		return
	}
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	accountID := chi.URLParam(r, "accountID")
	account, err := agent.GetProviderAccount(owner, accountID)
	if err != nil || !account.IsCodexSubscription() || !account.CredentialsPresent {
		respondJSONError(w, http.StatusNotFound, "Connect a Codex subscription first")
		return
	}
	var input struct {
		RoomID    string `json:"room_id"`
		RequestID string `json:"request_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || !db.IsValidUUID(input.RequestID) {
		respondJSONError(w, http.StatusBadRequest, "A valid test request ID is required")
		return
	}
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		respondJSONError(w, http.StatusServiceUnavailable, "Inbox storage is unavailable")
		return
	}
	ctx := r.Context()
	now := time.Now().UTC()
	roomID := input.RoomID
	if roomID == "" {
		roomID = input.RequestID
		s.ensureDefaultAgentRooms(ctx)
		checkRoom := &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Uji balasan Codex", Topic: "agent-topic:" + db.AgentIDCuan, CreatedAt: now, UpdatedAt: now}
		if _, err := s.projectStudioRepo.GetRoomByID(ctx, roomID); errors.Is(err, db.ErrRoomNotFound) {
			if err := s.projectStudioRepo.CreateRoom(ctx, checkRoom); err != nil {
				// A concurrent retry can create the same test room first.
				if _, lookup := s.projectStudioRepo.GetRoomByID(ctx, roomID); lookup != nil {
					respondJSONError(w, http.StatusServiceUnavailable, "Could not create a test conversation")
					return
				}
			}
		}
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, roomID)
	if err != nil || room == nil || roomAgentID(room.Topic) == "" {
		respondJSONError(w, http.StatusNotFound, "Choose an assistant conversation")
		return
	}
	q := db.InboxRequest{
		RoomID: room.ID, RequestID: input.RequestID, MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		OwnerID: owner, AgentID: db.AgentIDCuan, State: "queued", CreatedAt: now, Deadline: now.Add(2 * time.Minute),
		PayloadHash: codexReplyCheckKind + ":" + account.ID,
		Steps:       []db.InboxStep{{Seq: 1, Kind: codexReplyCheckKind, Text: account.ID, At: now}},
	}
	msg := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", AuthorID: "operator_user", AuthorName: "Owner", Content: "Uji balasan Codex", CreatedAt: now, UpdatedAt: now}
	q, fresh, err := store.AcceptInboxRequest(ctx, q, msg)
	switch {
	case errors.Is(err, db.ErrInboxQueueFull):
		respondJSONError(w, http.StatusTooManyRequests, "Inbox is full. Try again after the queued messages finish")
		return
	case errors.Is(err, db.ErrInboxRequestConflict):
		respondJSONError(w, http.StatusConflict, "This request ID already belongs to a different message")
		return
	case err != nil:
		respondJSONError(w, http.StatusServiceUnavailable, "The test could not be queued. Try again")
		return
	}
	if fresh {
		s.publishInbox(q.RoomID)
		s.kickInboxRoom(q.RoomID)
	}
	respondJSON(w, http.StatusAccepted, map[string]string{"room_id": q.RoomID, "request_id": q.RequestID, "state": q.State})
}

func (s *Server) runCodexReplyCheck(ctx context.Context, q db.InboxRequest, step func(kind, text string)) (*db.ProjectMessage, string) {
	unavailable := "Koneksi Codex sedang tidak siap. Coba uji lagi saat koneksi tersedia."
	accountID := q.Steps[0].Text
	release, err := agent.TryLeaseProviderAccount(q.OwnerID, accountID)
	if err != nil {
		return nil, unavailable
	}
	defer release()
	account, err := agent.GetProviderAccount(q.OwnerID, accountID)
	if err != nil || !account.IsCodexSubscription() || !account.CredentialsPresent {
		return nil, unavailable
	}
	home, err := agent.ProviderAccountHome(q.OwnerID, accountID)
	if err != nil {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	model := account.ExecutionModelID()
	if agent.IsRetiredModelID(model) {
		model = ""
	}
	ctx = context.WithValue(ctx, inboxAnswerOnlyKey{}, true)
	ctx = context.WithValue(ctx, inboxCodexReplyCheckKey{}, true)
	ctx = context.WithValue(ctx, inboxModelKey{}, model)
	ctx = context.WithValue(ctx, inboxProviderAccountTraceKey{}, account.ID)
	answer, failure := s.executeInboxCLI(ctx, db.DefaultAgentHandle, agent.HarnessCodex,
		"Reply with exactly "+codexReplyCheckAnswer+" and nothing else.", home, "", step)
	if failure != "" {
		return nil, failure
	}
	if strings.TrimSpace(answer) != codexReplyCheckAnswer {
		return nil, "Codex menjawab, tapi balasannya tidak cocok dengan uji koneksi."
	}
	label := model
	if label == "" {
		label = "Otomatis"
	}
	if effort := account.CodexReasoningEffort(model); effort != "" {
		label += " · " + effort
	}
	step("brain_answered", "Codex · "+label)
	now := time.Now().UTC()
	return &db.ProjectMessage{
		ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: db.AgentIDCuan, AuthorName: db.DefaultAgentHandle,
		Content:   fmt.Sprintf("Uji balasan berhasil. Codex menjawab lewat Inbox (%s).", label),
		ReplyToID: &q.MessageID, CreatedAt: now, UpdatedAt: now,
	}, ""
}
