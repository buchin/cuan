package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// matchMessageID checks whether two message IDs refer to the same message,
// tolerating presence or absence of the "msg_" prefix. An empty id is not a
// message: treating two empty values as a match made a synthesized origin look
// like a real source message and sent recovery paths to a lookup of ""
// (production: scheduled tasks have no source message).
func matchMessageID(a, b string) bool {
	cleanA := strings.TrimPrefix(strings.TrimSpace(a), "msg_")
	cleanB := strings.TrimPrefix(strings.TrimSpace(b), "msg_")
	if cleanA == "" || cleanB == "" {
		return false
	}
	return cleanA == cleanB
}

// originMatchesTask reports whether an InboxRequest is the originating request
// for d: exact message match (ignoring the msg_ prefix) when SourceMessageID
// is recorded, or exact SourceRequestID match against the task's latest
// recorded launch for legacy delegation tasks saved without SourceMessageID.
func (s *Server) originMatchesTask(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	if d == nil || origin.RequestID == "" || origin.RoomID == "" || origin.RoomID != d.SourceRoomID {
		return false
	}
	if d.SourceMessageID != "" {
		return matchMessageID(origin.MessageID, d.SourceMessageID)
	}
	if !inboxDelegationLineage(d) || s == nil || s.taskSvc == nil {
		return false
	}
	launch, err := s.taskSvc.LatestLaunch(ctx, d.ID)
	return err == nil && launch != nil && launch.SourceRequestID != "" && origin.RequestID == launch.SourceRequestID
}

// Durable execution intent is not sufficient when its underlying owner approval
// was canceled or disappeared. System review turns never create fresh consent.
func (s *Server) authorizeSavedTaskLaunch(ctx context.Context, j task.TaskLaunch, d *task.TaskDetailResponse) (db.InboxRequest, bool, error) {
	var trigger db.InboxRequest
	reader, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return trigger, false, errors.New("Conversation approval is unavailable")
	}
	requests, err := reader.ListInboxRequests(ctx, j.RoomID)
	if err != nil {
		return trigger, false, err
	}
	if d.SourceRoomID != "" && d.SourceRoomID != j.RoomID {
		rows, e := reader.ListInboxRequests(ctx, d.SourceRoomID)
		if e != nil {
			return trigger, false, e
		}
		requests = append(requests, rows...)
	}
	original := false
	for _, q := range requests {
		if j.OwnerID != "" && q.OwnerID != "" && q.OwnerID != j.OwnerID {
			continue
		}
		if q.RequestID == j.RequestID {
			trigger = q
		}
		if q.RequestID != j.SourceRequestID || (d.SourceMessageID != "" && !matchMessageID(q.MessageID, d.SourceMessageID)) {
			continue
		}
		if q.State == "cancelled" || q.State == "canceled" || q.State == "cancelling" {
			continue
		}
		message, e := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if e != nil {
			return trigger, false, e
		}
		if message != nil && message.AuthorType == "user" && !message.CreatedAt.After(j.CreatedAt) {
			original = true
			if trigger.RequestID == "" {
				trigger = q
			}
		}
	}
	if trigger.RequestID != "" && (trigger.State == "cancelled" || trigger.State == "canceled" || trigger.State == "cancelling") {
		return trigger, false, nil
	}
	if original {
		return trigger, true, nil
	}
	// A fresh accepted owner turn may continue the same approved task, including
	// after a cancellation; taskContinuationAfterCancel checks its timestamp.
	if trigger.RequestID == j.RequestID && (j.OwnerID == "" || trigger.OwnerID == "" || trigger.OwnerID == j.OwnerID) {
		message, e := s.projectStudioRepo.GetMessageByID(ctx, trigger.MessageID)
		if e != nil {
			return trigger, false, e
		}
		if message != nil && message.AuthorType == "user" && !message.CreatedAt.After(j.CreatedAt) {
			return trigger, true, nil
		}
	}
	// If the saved task's original source message is still a real uncancelled
	// user message (even when SourceRequestID drifted across retries/revisions),
	// allow it instead of blocking the Owner with a stale request-ID mismatch.
	if trigger.RequestID == "" && d.SourceMessageID != "" {
		blockedSource := false
		for _, q := range requests {
			if !matchMessageID(q.MessageID, d.SourceMessageID) {
				continue
			}
			if q.State == "cancelled" || q.State == "canceled" || q.State == "cancelling" {
				blockedSource = true
				break
			}
			if j.OwnerID != "" && q.OwnerID != "" && q.OwnerID != j.OwnerID {
				blockedSource = true
				break
			}
		}
		if !blockedSource {
			if message, e := s.projectStudioRepo.GetMessageByID(ctx, d.SourceMessageID); e == nil && message != nil && message.AuthorType == "user" && !message.CreatedAt.After(j.CreatedAt) {
				return trigger, true, nil
			}
		}
	}
	authorized, phaseErr := s.authorizeApprovedPhase(ctx, j, d)
	return trigger, authorized, phaseErr
}

// authorizeNativeReleaseLaunch validates authorization for a native release
// stage. Inbox-derived and delegated tasks require their persisted originating
// Inbox user message; owner-launched tasks (UI/MCP/scheduled, with no
// SourceMessageID) validate against the recorded owner launch lineage.
func (s *Server) authorizeNativeReleaseLaunch(ctx context.Context, j task.TaskLaunch, d *task.TaskDetailResponse) (db.InboxRequest, bool, error) {
	trigger, authorized, err := s.authorizeSavedTaskLaunch(ctx, j, d)
	if err != nil || authorized {
		return trigger, authorized, err
	}
	if d == nil || d.SourceMessageID != "" || inboxDelegationLineage(d) || isInboxDerivedTask(d) {
		return trigger, false, nil
	}
	provenance := s.ownerLaunchedProvenance(ctx, d, db.InboxRequest{OwnerID: j.OwnerID})
	if provenance == nil || provenance.SourceRequestID == "" || provenance.SourceRequestID != j.SourceRequestID {
		return trigger, false, nil
	}
	if d.LatestAttempt != nil && (d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil || d.LatestAttempt.Status == task.AttemptStatusCanceled) {
		return trigger, false, nil
	}
	if reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
		if intent, err := task.NativeReleaseIntentForLaunch(&d.Task, &j); err == nil && intent != nil && intent.SourceAttemptID != "" {
			srcLaunch, srcErr := reader.LaunchForAttempt(ctx, intent.SourceAttemptID)
			if srcErr != nil || srcLaunch == nil || srcLaunch.State == "cancelled" || srcLaunch.OwnerID != j.OwnerID || srcLaunch.RoomID != d.SourceRoomID || srcLaunch.ProjectID != d.ProjectID || srcLaunch.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) || srcLaunch.SourceRequestID == "" || srcLaunch.SourceRequestID != j.SourceRequestID {
				return trigger, false, nil
			}
		}
	}
	return db.InboxRequest{RequestID: provenance.SourceRequestID, OwnerID: provenance.OwnerID, RoomID: provenance.RoomID, AgentID: provenance.AgentID}, true, nil
}

func (s *Server) recoverUnstartedInboxTask(ctx context.Context, d *task.TaskDetailResponse, j task.TaskLaunch) bool {
	if d == nil {
		return false
	}
	kind := task.UnstartedLaunchRecoveryKind(j, &d.Task)
	if j.State != "stopped" || kind == "" || !j.ExpiresAt.After(time.Now()) || (d.Status != task.TaskStatusQueued && d.Status != task.TaskStatusBlocked) {
		return false
	}
	if kind == "legacy-agent-routing-v1" {
		if s.agentRepo == nil {
			return false
		}
		resolved, err := s.runtimeAgent(ctx, j.AgentID)
		if err != nil || resolved == nil || resolved.ID != db.AgentIDCuan || !resolved.Enabled {
			return false
		}
	}
	trigger, authorized, err := s.authorizeSavedTaskLaunch(ctx, j, d)
	if err != nil || !authorized || !s.taskContinuationAfterCancel(ctx, trigger, d) {
		return false
	}
	if kind == task.ConcurrentTaskLaunchRecoveryKind || kind == task.AmbiguousLaunchAdmissionRecoveryKind || kind == task.StrandedBlockedLaunchRecoveryKind {
		// A pre-attempt failure is safe to replay only when its saved
		// source turn actually authorized execution. Owner-authenticated status
		// questions used to pass the identity check and could revive a duplicate task.
		if s.projectStudioRepo == nil || trigger.MessageID == "" {
			return false
		}
		message, messageErr := s.projectStudioRepo.GetMessageByID(ctx, trigger.MessageID)
		if messageErr != nil || message == nil || message.AuthorType != "user" {
			return false
		}
		text, _ := decodeAttachmentMessage(message.Content)
		approvedPlan := inboxPlanReceipt(trigger, message)
		if (approvedPlan == nil || approvedPlan.Action == "defer") && !isDirectProjectWork(text) && !isSavedLaunchConfirmation(text) {
			return false
		}
	}
	recovered, err := s.taskSvc.RecoverUnstartedLaunch(ctx, j.ID, j.UpdatedAt, time.Now().UTC())
	if err != nil || !recovered {
		return false
	}
	s.publishInbox(j.RoomID)
	if d.SourceRoomID != "" && d.SourceRoomID != j.RoomID {
		s.publishInbox(d.SourceRoomID)
	}
	return true
}

func isSavedLaunchConfirmation(text string) bool {
	trimmed := strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!"))
	switch trimmed {
	case "gas", "gaspol", "lanjut", "lanjutkan", "jalanin", "jalankan", "oke", "ok", "oke gas", "ya", "yes", "go", "go ahead", "proceed", "continue", "do it", "ship it":
		return true
	default:
		return false
	}
}
