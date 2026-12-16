package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

// Resolution is shared room state. It never marks work Done or deletes evidence.
func (s *Server) handleConversationResolution(w http.ResponseWriter, r *http.Request) {
	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}
	id := strings.ToLower(chi.URLParam(r, "id"))
	roomID, requestID, inboxTurn := auth.InboxTurnSessionBinding(auth.ExtractToken(r))
	if !inboxTurn {
		s.setConversationResolution(w, r, id, nil)
		return
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, 400, "A valid conversation UUID is required")
		return
	}
	deny := func() {
		respondJSONError(w, 403, "This Inbox turn has no Owner approval to resolve this conversation")
	}
	if !db.IsValidUUID(roomID) || !db.IsValidUUID(requestID) {
		deny()
		return
	}
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		respondJSONError(w, 503, "Inbox approval storage is unavailable")
		return
	}
	ctx := r.Context()
	requests, err := store.ListInboxRequests(ctx, roomID)
	if err != nil {
		respondJSONError(w, 503, "Could not verify Inbox approval")
		return
	}
	for _, q := range requests {
		if q.RequestID != requestID || q.OwnerID != ownerID || q.State != "running" || !q.Deadline.After(time.Now()) {
			continue
		}
		message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if errors.Is(err, db.ErrMessageNotFound) {
			break
		}
		if err != nil {
			respondJSONError(w, 503, "Could not verify Inbox approval")
			return
		}
		approval := inboxResolutionApproval(q, message)
		if approval == nil || !approval.Plan.coordinatorResolution() || !slices.Contains(approval.Plan.ResolveRoomIDs, id) {
			break
		}
		if _, err := s.authSvc.ActiveOwnerByID(ctx, ownerID); err != nil {
			break
		}
		s.setConversationResolution(w, r, id, &q.CreatedAt)
		return
	}
	deny()
}

// A scoped cutoff is supplied by the server after verifying Inbox approval.
// All callers use the same work, message and persistence checks.
func (s *Server) setConversationResolution(w http.ResponseWriter, r *http.Request, id string, scopedCutoff *time.Time) {
	if s.projectStudioRepo == nil || s.taskSvc == nil {
		respondJSONError(w, 503, "Conversations are unavailable")
		return
	}
	var req struct {
		Resolved         *bool      `json:"resolved"`
		ObservedAt       *time.Time `json:"observed_at"`
		CancelUnfinished *bool      `json:"cancel_unfinished"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || req.Resolved == nil {
		respondJSONError(w, 400, "Choose whether to resolve this conversation")
		return
	}
	if scopedCutoff != nil {
		if !*req.Resolved || req.ObservedAt != nil || req.CancelUnfinished != nil {
			respondJSONError(w, 403, "Inbox approval permits only resolving the conversation at the approved cutoff")
			return
		}
		req.ObservedAt = scopedCutoff
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, 400, "A valid conversation UUID is required")
		return
	}
	room, err := s.projectStudioRepo.GetRoomByID(r.Context(), id)
	if err != nil {
		respondJSONError(w, 404, "Conversation not found")
		return
	}
	var at *time.Time
	if *req.Resolved {
		now := time.Now().UTC()
		if req.ObservedAt == nil || req.ObservedAt.IsZero() || req.ObservedAt.After(now) {
			req.ObservedAt = &now
		}

		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			requests, err := store.ListInboxRequests(r.Context(), id)
			if err != nil {
				respondJSONError(w, 503, "Could not check conversation work")
				return
			}
			for _, request := range requests {
				if request.State == "queued" || request.State == "running" || request.State == "cancelling" {
					respondJSONError(w, 409, "Wait for the current reply before resolving this conversation")
					return
				}
			}
		}

		if items, err := s.taskSvc.Store().ListTasks(r.Context(), task.TaskFilter{SourceRoomID: id}); err == nil {
			for _, item := range items {
				if item.Status != "done" && item.Status != "cancelled" && item.Status != "canceled" && time.Since(item.CreatedAt) < 60*time.Second {
					respondJSONError(w, 409, "A task was just created. Wait for it to start before resolving this conversation")
					return
				}
			}
		}

		if req.CancelUnfinished != nil && *req.CancelUnfinished {
			if err := s.cancelUnfinishedConversationTasks(r.Context(), id); err != nil {
				respondJSONError(w, 500, "Could not cancel unfinished conversation tasks")
				return
			}
		}

		reason, err := s.conversationResolutionBlocker(r.Context(), id)
		if err != nil {
			respondJSONError(w, 503, "Could not check conversation work")
			return
		}
		if reason != "" {
			respondJSONError(w, 409, reason)
			return
		}

		// Align the observation with the resolver's stricter message check:
		// internal review/lifecycle notices are invisible to the owner, so they
		// may be stepped over, but a visible newer message still blocks.
		if req.ObservedAt != nil {
			if messages, err := s.projectStudioRepo.ListMessagesByRoomID(r.Context(), id); err == nil {
				advanced, aErr := advanceObservedPastInternalNotices(messages, id, *req.ObservedAt)
				if aErr != nil {
					respondJSONError(w, 409, "New messages arrived. Review them before resolving this conversation.")
					return
				}
				req.ObservedAt = &advanced
			}
		}

		at = req.ObservedAt
	}
	if err = s.projectStudioRepo.SetRoomResolved(r.Context(), room.ID, at); err != nil {
		if errors.Is(err, db.ErrConversationChanged) {
			respondJSONError(w, 409, "New messages arrived. Review them before resolving this conversation.")
			return
		}
		respondJSONError(w, 503, "Could not save conversation status")
		return
	}
	s.publishInbox(room.ID)
	if at != nil {
		s.requestStorageMaintenance()
	}
	respondJSON(w, 200, map[string]any{"id": room.ID, "resolved": *req.Resolved, "resolved_at": at})
}

// conversationHasLiveWork reports whether anything in the conversation can
// still produce a result: a queued/running attempt, an admitted launch, or an
// inbox reply in flight. Tasks that ended unsuccessfully are not live work.
// An unreadable observation counts as live so an unknown state is never
// resolved away.
func (s *Server) conversationHasLiveWork(ctx context.Context, id string) (bool, error) {
	items, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: id})
	if err != nil {
		return true, err
	}
	for _, item := range items {
		attempts, err := s.taskSvc.Store().ListAttempts(ctx, item.ID)
		if err != nil {
			return true, err
		}
		for _, attempt := range attempts {
			if attempt.Status == "queued" || attempt.Status == "running" {
				return true, nil
			}
		}
	}
	store, ok := s.taskSvc.Store().(task.InboxLaunchRefStore)
	if !ok {
		return true, nil
	}
	launches, err := store.InboxLaunchRefs(ctx, id)
	if err != nil {
		return true, err
	}
	for _, launch := range launches {
		if launch.State == "queued" || launch.State == "claimed" || launch.State == "running" {
			return true, nil
		}
	}
	if requests, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		pending, err := requests.ListInboxRequests(ctx, id)
		if err != nil {
			return true, err
		}
		for _, request := range pending {
			if request.State == "queued" || request.State == "running" || request.State == "cancelling" {
				return true, nil
			}
		}
	}
	return false, nil
}

// advanceObservedPastInternalNotices reconciles two rules that disagreed: the
// contacts observer ignores internal review/lifecycle notices when it computes
// resolution_observed_at, while SetRoomResolved still compares against every
// stored message. Without this, a room whose newest messages are internal can
// never be resolved ("Status change was not confirmed").
//
// It returns the newest message time when everything after observed is an
// internal notice, and an error when an owner-visible message arrived later:
// that one must be reviewed, not resolved away.
func advanceObservedPastInternalNotices(messages []db.ProjectMessage, roomID string, observed time.Time) (time.Time, error) {
	latest := observed
	for _, m := range messages {
		if m.RoomID != roomID || !m.CreatedAt.After(observed) {
			continue
		}
		if internalInboxReviewInput(m) || isSystemLifecycleNotice(m) {
			if m.CreatedAt.After(latest) {
				latest = m.CreatedAt
			}
			continue
		}
		return observed, errors.New("conversation has newer messages; review them before resolving")
	}
	return latest, nil
}

// Read all attempts and admitted launches, not just the newest projection. A
// failed observation is never evidence that it is safe to discard workspaces.
func (s *Server) conversationResolutionBlocker(ctx context.Context, id string) (string, error) {
	items, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: id})
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.ID] = true
		status, err := s.resolutionTaskStatus(ctx, item)
		if err != nil {
			return "", err
		}
		if status != "done" && status != "cancelled" && status != "canceled" {
			return "Finish or cancel the remaining tasks before resolving this conversation", nil
		}
		attempts, err := s.taskSvc.Store().ListAttempts(ctx, item.ID)
		if err != nil {
			return "", err
		}
		for _, attempt := range attempts {
			if attempt.Status == "queued" || attempt.Status == "running" {
				return "Wait for the current work before resolving this conversation", nil
			}
		}
	}
	legacy, err := s.projectStudioRepo.ListTasksByRoomID(ctx, id)
	if err != nil {
		return "", err
	}
	for _, item := range legacy {
		if !seen[item.ID] && item.Status != "done" && item.Status != "cancelled" && item.Status != "canceled" {
			return "Finish or cancel the remaining tasks before resolving this conversation", nil
		}
	}
	if store, ok := s.taskSvc.Store().(task.InboxLaunchRefStore); ok {
		launches, err := store.InboxLaunchRefs(ctx, id)
		if err != nil {
			return "", err
		}
		for _, launch := range launches {
			if launch.State == "queued" || launch.State == "claimed" || launch.State == "running" {
				return "Wait for the current work before resolving this conversation", nil
			}
		}
	} else {
		return "", errors.New("launch observation unavailable")
	}
	if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		requests, err := store.ListInboxRequests(ctx, id)
		if err != nil {
			return "", err
		}
		for _, request := range requests {
			if request.State == "queued" || request.State == "running" || request.State == "cancelling" {
				return "Wait for the current reply before resolving this conversation", nil
			}
		}
	} else {
		return "", errors.New("reply observation unavailable")
	}
	return "", nil
}

// Cancellation is a native terminal attempt state even when the historical board
// row remains blocked/review. This classification never updates task history or
// accepts a result. Active attempts/launches are checked separately before use.
func (s *Server) resolutionTaskStatus(ctx context.Context, item *task.Task) (string, error) {
	latest, err := s.taskSvc.Store().GetLatestAttempt(ctx, item.ID)
	if err != nil && !errors.Is(err, task.ErrAttemptNotFound) {
		return "", err
	}
	attempt := ""
	if latest != nil {
		attempt = latest.Status
	}
	return task.EffectiveStatus(item.Status, attempt, ""), nil
}

// cancelUnfinishedConversationTasks cancels any unfinished tasks, attempts, and requests
// linked to this room so that a user who considers the issue no longer relevant can resolve
// the conversation cleanly without cognitive friction.
func (s *Server) cancelUnfinishedConversationTasks(ctx context.Context, id string) error {
	now := time.Now().UTC()
	items, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: id})
	if err == nil {
		for _, item := range items {
			status, _ := s.resolutionTaskStatus(ctx, item)
			if status != "done" && status != "cancelled" && status != "canceled" {
				attempts, _ := s.taskSvc.Store().ListAttempts(ctx, item.ID)
				for _, attempt := range attempts {
					if attempt.Status == "queued" || attempt.Status == "running" {
						_, _ = s.taskSvc.CancelTask(ctx, item.ID, "user")
						break
					}
				}
				item.Status = "cancelled"
				item.UpdatedAt = now
				_ = s.taskSvc.Store().UpdateTask(ctx, item)
				if s.taskSvc != nil {
					_, _ = s.taskSvc.CancelLaunches(ctx, item.ID, now)
					_ = s.taskSvc.FinishTaskLaunches(ctx, item.ID, "cancelled")
				}
				for _, attempt := range attempts {
					if attempt.Status != "succeeded" && attempt.Status != "canceled" && attempt.Status != "cancelled" {
						attempt.Status = "canceled"
						attempt.CancelRequested = true
						attempt.CanceledAt = &now
						attempt.FinishedAt = &now
						_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)
					}
				}
			}
		}
	}
	legacy, err := s.projectStudioRepo.ListTasksByRoomID(ctx, id)
	if err == nil {
		for _, item := range legacy {
			if item.Status != "done" && item.Status != "cancelled" && item.Status != "canceled" {
				item.Status = "cancelled"
				_ = s.projectStudioRepo.UpdateTask(ctx, &item)
			}
		}
	}
	if store, ok := s.projectStudioRepo.(db.InboxLifecycleRepository); ok {
		requests, err := store.ListInboxRequests(ctx, id)
		if err == nil {
			for _, request := range requests {
				if request.State == "queued" || request.State == "running" {
					_, _ = store.CancelInboxRequest(ctx, id, request.RequestID)
				}
			}
		}
	}
	return nil
}
