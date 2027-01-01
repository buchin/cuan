package server

import (
	"context"
	"log"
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
		s.setConversationResolution(w, r, id, nil, true)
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
		s.setConversationResolution(w, r, id, &q.CreatedAt, len(approval.Plan.ResolutionReviewCriteria) == 0)
		return
	}
	deny()
}

// A scoped cutoff is supplied by the server after verifying Inbox approval.
// All callers use the same work, message and persistence checks.
func (s *Server) setConversationResolution(w http.ResponseWriter, r *http.Request, id string, scopedCutoff *time.Time, allowArchive bool) {
	if s.projectStudioRepo == nil || s.taskSvc == nil {
		respondJSONError(w, 503, "Conversations are unavailable")
		return
	}
	var req struct {
		VerifyOnly       bool       `json:"verify_only"`
		Resolved         *bool      `json:"resolved"`
		ObservedAt       *time.Time `json:"observed_at"`
		CancelUnfinished *bool      `json:"cancel_unfinished"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil {
		respondJSONError(w, 400, "Choose whether to verify or resolve this conversation")
		return
	}
	if req.VerifyOnly {
		if req.Resolved != nil || req.ObservedAt != nil || req.CancelUnfinished != nil {
			respondJSONError(w, 400, "Verification cannot include changes to the conversation")
			return
		}
		at, failure := s.observeConversationResolution(r.Context(), id)
		if failure != nil {
			respondJSONError(w, failure.status, failure.message)
			return
		}
		respondJSON(w, 200, map[string]any{"id": id, "resolved": at != nil, "resolved_at": at})
		return
	}
	if req.Resolved == nil {
		respondJSONError(w, 400, "Choose whether to resolve this conversation")
		return
	}
	if !allowArchive {
		respondJSONError(w, 403, "Inbox approval permits only verifying this conversation")
		return
	}
	if scopedCutoff != nil {
		if !*req.Resolved || req.ObservedAt != nil || req.CancelUnfinished != nil {
			respondJSONError(w, 403, "Inbox approval permits only resolving the conversation at the approved cutoff")
			return
		}
		req.ObservedAt = scopedCutoff
	}
	at, failure := s.updateConversationResolution(r.Context(), id, *req.Resolved, req.ObservedAt, req.CancelUnfinished != nil && *req.CancelUnfinished)
	if failure != nil {
		respondJSONError(w, failure.status, failure.message)
		return
	}
	respondJSON(w, 200, map[string]any{"id": id, "resolved": *req.Resolved, "resolved_at": at})
}

type conversationResolutionError struct {
	status  int
	message string
}

// A resolution marker can survive a new visitor message. Return a receipt
// only when current visible activity still matches the stored archive.
func (s *Server) observeConversationResolution(ctx context.Context, id string) (*time.Time, *conversationResolutionError) {
	if !db.IsValidUUID(id) {
		return nil, &conversationResolutionError{400, "A valid conversation UUID is required"}
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrRoomNotFound) {
			return nil, &conversationResolutionError{404, "Conversation not found"}
		}
		return nil, &conversationResolutionError{503, "Could not verify conversation status"}
	}
	if room == nil {
		return nil, &conversationResolutionError{404, "Conversation not found"}
	}
	if room.ResolvedAt == nil {
		return nil, nil
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, id)
	if err != nil {
		return nil, &conversationResolutionError{503, "Could not verify conversation status"}
	}
	if _, err := advanceObservedPastInternalNotices(messages, id, *room.ResolvedAt); err != nil {
		return nil, nil
	}
	return room.ResolvedAt, nil
}

func (s *Server) updateConversationResolution(ctx context.Context, id string, resolved bool, observedAt *time.Time, cancelUnfinished bool) (*time.Time, *conversationResolutionError) {
	if s.projectStudioRepo == nil || s.taskSvc == nil {
		return nil, &conversationResolutionError{503, "Conversations are unavailable"}
	}
	if !db.IsValidUUID(id) {
		return nil, &conversationResolutionError{400, "A valid conversation UUID is required"}
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, id)
	if err != nil {
		return nil, &conversationResolutionError{404, "Conversation not found"}
	}
	var at *time.Time
	if resolved {
		now := time.Now().UTC()
		if observedAt == nil || observedAt.IsZero() || observedAt.After(now) {
			observedAt = &now
		}

		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			requests, err := store.ListInboxRequests(ctx, id)
			if err != nil {
				return nil, &conversationResolutionError{503, "Could not check conversation work"}
			}
			for _, request := range requests {
				if request.State == "queued" || request.State == "running" || request.State == "cancelling" {
					return nil, &conversationResolutionError{409, "Wait for the current reply before resolving this conversation"}
				}
			}
		}

		if items, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: id}); err == nil {
			for _, item := range items {
				if item.Status != "done" && item.Status != "cancelled" && item.Status != "canceled" && time.Since(item.CreatedAt) < 60*time.Second {
					return nil, &conversationResolutionError{409, "A task was just created. Wait for it to start before resolving this conversation"}
				}
			}
		}

		if cancelUnfinished {
			if err := s.cancelUnfinishedConversationTasks(ctx, id); err != nil {
				return nil, &conversationResolutionError{500, "Could not cancel unfinished conversation tasks"}
			}
		}

		reason, err := s.conversationResolutionBlocker(ctx, id)
		if err != nil {
			return nil, &conversationResolutionError{503, "Could not check conversation work"}
		}
		if reason != "" {
			return nil, &conversationResolutionError{409, reason}
		}

		// Align the observation with the resolver's stricter message check:
		// internal review/lifecycle notices are invisible to the owner, so they
		// may be stepped over, but a visible newer message still blocks.
		if observedAt != nil {
			if messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, id); err == nil {
				advanced, aErr := advanceObservedPastInternalNotices(messages, id, *observedAt)
				if aErr != nil {
					return nil, &conversationResolutionError{409, "New messages arrived. Review them before resolving this conversation."}
				}
				observedAt = &advanced
			}
		}

		at = observedAt
	}
	if err = s.projectStudioRepo.SetRoomResolved(ctx, room.ID, at); err != nil {
		if errors.Is(err, db.ErrConversationChanged) {
			return nil, &conversationResolutionError{409, "New messages arrived. Review them before resolving this conversation."}
		}
		return nil, &conversationResolutionError{503, "Could not save conversation status"}
	}
	s.publishInbox(room.ID)
	if at != nil {
		s.requestStorageMaintenance()
	}
	return at, nil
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
						if _, err := s.taskSvc.CancelTask(ctx, item.ID, "user"); err != nil {
							log.Printf("[conversation-resolution] cancel task failed task=%s: %v", item.ID, err)
						}
						break
					}
				}
				item.Status = "cancelled"
				item.UpdatedAt = now
				if err := s.taskSvc.Store().UpdateTask(ctx, item); err != nil {
					log.Printf("[conversation-resolution] task=%s cancel update failed: %v", item.ID, err)
				}
				if s.taskSvc != nil {
					if _, err := s.taskSvc.CancelLaunches(ctx, item.ID, now); err != nil {
						log.Printf("[conversation-resolution] cancel launches failed task=%s: %v", item.ID, err)
					}
					if err := s.taskSvc.FinishTaskLaunches(ctx, item.ID, "cancelled"); err != nil {
						log.Printf("[conversation-resolution] finish launches failed task=%s: %v", item.ID, err)
					}
				}
				for _, attempt := range attempts {
					if attempt.Status != "succeeded" && attempt.Status != "canceled" && attempt.Status != "cancelled" {
						attempt.Status = "canceled"
						attempt.CancelRequested = true
						attempt.CanceledAt = &now
						attempt.FinishedAt = &now
						if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
							log.Printf("[conversation-resolution] task=%s attempt=%s cancel update failed: %v", item.ID, attempt.ID, err)
						}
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
				if err := s.projectStudioRepo.UpdateTask(ctx, &item); err != nil {
					return err
				}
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
