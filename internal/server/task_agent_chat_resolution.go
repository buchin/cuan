package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleTaskAgentChatResolve(w http.ResponseWriter, r *http.Request) {
	_, detail, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	roomID := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "roomID")))
	if !db.IsValidUUID(roomID) {
		respondJSONError(w, 400, "A valid conversation UUID is required")
		return
	}
	deny := func() {
		respondJSONError(w, 403, "This task attempt has no Owner approval to resolve this conversation")
	}
	attempt := detail.LatestAttempt
	if attempt.CancelRequested || (attempt.Kind != "" && attempt.Kind != "execution") ||
		detail.ID != "msg_"+detail.SourceMessageID || !db.IsValidUUID(detail.SourceMessageID) || !db.IsValidUUID(detail.SourceRoomID) {
		deny()
		return
	}
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok || s.authSvc == nil {
		respondJSONError(w, 503, "Inbox approval storage is unavailable")
		return
	}
	ctx := r.Context()
	message, err := s.projectStudioRepo.GetMessageByID(ctx, detail.SourceMessageID)
	if errors.Is(err, db.ErrMessageNotFound) {
		deny()
		return
	}
	if err != nil {
		respondJSONError(w, 503, "Could not verify Inbox approval")
		return
	}
	if message == nil || message.RoomID != detail.SourceRoomID || message.AuthorType != "user" || message.AuthorID != "operator_user" {
		deny()
		return
	}
	approval := decodeApprovedInboxPlan(message.Content)
	if approval == nil || !db.IsValidUUID(approval.MessageID) || approval.Plan.Continuation != nil || !slices.Contains(approval.Plan.ResolveRoomIDs, roomID) {
		deny()
		return
	}

	// Only the native approval request can confer authority. Its hash binds
	// the saved plan before later edits, and task prose or a room link alone
	// cannot confer permission. A fixed cutoff keeps older consent from
	// covering new messages on retry.
	requestID := delegationMessageID("approve-plan:" + message.RoomID + ":" + approval.MessageID)
	payloadHash := fmt.Sprintf("%x", sha256.Sum256([]byte(message.Content)))
	requests, err := store.ListInboxRequests(ctx, message.RoomID)
	if err != nil {
		respondJSONError(w, 503, "Could not verify Inbox approval")
		return
	}
	for _, request := range requests {
		if request.RequestID != requestID || request.MessageID != message.ID || request.PayloadHash != payloadHash ||
			request.CreatedAt.IsZero() || request.CreatedAt.After(time.Now()) {
			continue
		}
		switch request.State {
		case "cancelling", "cancelled", "canceled":
			deny()
			return
		}
		if _, err := s.authSvc.ActiveOwnerByID(ctx, request.OwnerID); err != nil {
			deny()
			return
		}
		s.setConversationResolution(w, r, roomID, &request.CreatedAt)
		return
	}
	deny()
}
