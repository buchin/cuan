package server

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A saved Inbox-only approval is executable server state. It needs neither
// an AI account nor a generated tool call or summary.
func (s *Server) runInboxResolutionApproval(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest) (*db.ProjectMessage, string, bool) {
	source, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || source == nil {
		return nil, "", false
	}
	decision := decodeApprovedInboxPlan(source.Content)
	if decision == nil || !decision.Plan.coordinatorResolution() {
		return nil, "", false
	}
	if inboxResolutionApproval(q, source) == nil || q.OwnerID == "" || s.authSvc == nil {
		return nil, "Persetujuan arsip Inbox tidak dapat diverifikasi.", true
	}
	if _, err := s.authSvc.ActiveOwnerByID(ctx, q.OwnerID); err != nil {
		return nil, "Persetujuan arsip Inbox tidak dapat diverifikasi.", true
	}

	roomIDs := make(map[string]struct{}, len(decision.Plan.ResolveRoomIDs))
	var failures []string
	cutoff := q.CreatedAt.UTC()
	for _, id := range decision.Plan.ResolveRoomIDs {
		if _, seen := roomIDs[id]; seen {
			continue
		}
		roomIDs[id] = struct{}{}
		state, err := store.GetInboxRequestState(ctx, q.RoomID, q.RequestID)
		if err != nil || state != "running" || ctx.Err() != nil || !q.Deadline.After(time.Now()) {
			return nil, "Pengarsipan terhenti sebelum semua hasil dapat dikonfirmasi.", true
		}
		at, failure := s.updateConversationResolution(ctx, id, true, &cutoff, false)
		if failure == nil {
			room, err := s.projectStudioRepo.GetRoomByID(ctx, id)
			if err != nil || room == nil || at == nil || !room.IsResolved(*at) {
				failure = &conversationResolutionError{status: 503}
			}
		}
		if failure != nil {
			reason := "status arsip tidak dapat dikonfirmasi"
			if failure.status == 409 {
				reason = "ada pesan atau pekerjaan yang perlu ditinjau"
			}
			failures = append(failures, fmt.Sprintf("- %s — %s", id, reason))
		}
	}
	summary := fmt.Sprintf("%d dari %d percakapan terarsip. Riwayat pesan tetap tersimpan.", len(roomIDs)-len(failures), len(roomIDs))
	if len(failures) > 0 {
		summary += "\n\n" + strings.Join(failures, "\n")
	}
	if taskID := decision.Plan.ResolutionTaskID; taskID != "" {
		state, err := store.GetInboxRequestState(ctx, q.RoomID, q.RequestID)
		linked := len(failures) == 0 && err == nil && state == "running" && ctx.Err() == nil &&
			q.Deadline.After(time.Now()) && s.acceptInboxResolutionTask(ctx, store, q, taskID, roomIDs, summary)
		if linked {
			summary += "\n\nTask terkait sudah tuntas."
		} else {
			summary += "\n\nStatus task terkait belum diperbarui."
		}
	}
	now := time.Now().UTC()
	return &db.ProjectMessage{
		ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: q.AgentID,
		AuthorName: db.DefaultAgentHandle, Content: summary, ReplyToID: &q.MessageID,
		CreatedAt: now, UpdatedAt: now,
	}, "", true
}

// Reuse the prior task only when the same Owner previously approved the exact
// same room set in the same conversation. A model suggestion or a historical
// task description does not establish what its original approval authorized.
func (s *Server) acceptInboxResolutionTask(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, taskID string, roomIDs map[string]struct{}, summary string) bool {
	item, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil || item == nil || item.SourceRoomID != q.RoomID || item.ID != "msg_"+item.SourceMessageID ||
		item.ExecutionCategory != task.ExecutionCategoryOps || task.RequiresPublish(item.RequiredStages) {
		return false
	}
	source, err := s.projectStudioRepo.GetMessageByID(ctx, item.SourceMessageID)
	if err != nil {
		return false
	}
	requests, err := store.ListInboxRequests(ctx, q.RoomID)
	if err != nil {
		return false
	}
	for _, original := range requests {
		if original.OwnerID != q.OwnerID || original.State != "completed" || !original.CreatedAt.Before(q.CreatedAt) {
			continue
		}
		approval := inboxResolutionApproval(original, source)
		if approval == nil || approval.Plan.coordinatorResolution() {
			continue
		}
		approvedRooms := make(map[string]struct{}, len(approval.Plan.ResolveRoomIDs))
		for _, id := range approval.Plan.ResolveRoomIDs {
			approvedRooms[id] = struct{}{}
		}
		if !maps.Equal(approvedRooms, roomIDs) {
			return false
		}
		if item.Status == task.TaskStatusDone {
			return true
		}
		// The native verification can satisfy a room criterion identified by
		// its exact UUID. Leave any other unfinished criterion to regular review.
		for i, criterion := range item.DoDChecklist {
			id := strings.TrimSpace(criterion.Text)
			if _, verified := roomIDs[id]; verified {
				item.DoDChecklist[i].Completed = true
				item.DoDChecklist[i].Evidence = "Status arsip terverifikasi di Inbox."
			}
		}
		detail := summary + "\n\nPercakapan terverifikasi:\n- " + strings.Join(slices.Sorted(maps.Keys(roomIDs)), "\n- ")
		reviewCtx := context.WithValue(ctx, taskReviewCompletionKey{}, true)
		_, err := s.taskSvc.AcceptInboxResolution(reviewCtx, item, taskActivityID("inbox-resolution", taskID, q.RequestID), detail)
		if err != nil {
			log.Printf("accept inbox resolution task=%s request=%s: %v", taskID, q.RequestID, err)
		}
		return err == nil
	}
	return false
}
