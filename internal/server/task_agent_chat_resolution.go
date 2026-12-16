package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"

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
	requests, err := store.ListInboxRequests(ctx, detail.SourceRoomID)
	if err != nil {
		respondJSONError(w, 503, "Could not verify Inbox approval")
		return
	}
	for _, request := range requests {
		approval := inboxResolutionApproval(request, message)
		if approval == nil || approval.Plan.coordinatorResolution() || !slices.Contains(approval.Plan.ResolveRoomIDs, roomID) {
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
		s.setConversationResolution(w, r, roomID, &request.CreatedAt, true)
		return
	}
	deny()
}
