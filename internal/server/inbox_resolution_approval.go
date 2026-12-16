package server

import (
	"context"
	"crypto/sha256"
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

	if len(decision.Plan.ResolutionReviewCriteria) > 0 {
		summary := s.reviewArchivedInboxTask(ctx, store, q, decision.Plan)
		return inboxResolutionReply(q, summary), "", true
	}

	roomIDs := make(map[string]struct{}, len(decision.Plan.ResolveRoomIDs))
	var failures []string
	cutoff := q.CreatedAt.UTC()
	for _, id := range decision.Plan.ResolveRoomIDs {
		if _, seen := roomIDs[id]; seen {
			continue
		}
		roomIDs[id] = struct{}{}
		if !activeInboxResolutionRequest(ctx, store, q) {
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
		linked := len(failures) == 0 && activeInboxResolutionRequest(ctx, store, q) &&
			s.acceptInboxResolutionTask(ctx, store, q, taskID, roomIDs, summary)
		if linked {
			summary += "\n\nTask terkait sudah tuntas."
		} else {
			summary += "\n\nStatus task terkait belum diperbarui."
		}
	}
	return inboxResolutionReply(q, summary), "", true
}

func inboxResolutionReply(q db.InboxRequest, summary string) *db.ProjectMessage {
	now := time.Now().UTC()
	return &db.ProjectMessage{
		ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: q.AgentID,
		AuthorName: db.DefaultAgentHandle, Content: summary, ReplyToID: &q.MessageID,
		CreatedAt: now, UpdatedAt: now,
	}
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

// The fresh approval binds the old task, exact room set and the exact criteria
// the Owner allows the server evidence to satisfy. The old resolution itself
// must already have a separate, persisted approval by that same Owner.
func (s *Server) reviewArchivedInboxTask(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, plan inboxApprovalPlan) string {
	const unbound = "Task masih tertahan. Persetujuan task dan arsip sebelumnya belum bisa dicocokkan."
	const criteriaChanged = "Task masih tertahan. Kriteria yang perlu diverifikasi sudah berubah atau belum tercakup dalam persetujuan."
	if s.taskSvc == nil {
		return unbound
	}
	item, err := s.taskSvc.Store().GetTask(ctx, plan.ResolutionTaskID)
	if err != nil || item == nil || item.SourceRoomID != q.RoomID || item.ID != "msg_"+item.SourceMessageID ||
		item.ExecutionCategory != task.ExecutionCategoryOps || task.RequiresPublish(item.RequiredStages) {
		return unbound
	}
	rooms := inboxResolutionRoomSet(plan.ResolveRoomIDs)
	archiveAt := s.approvedInboxArchiveTime(ctx, store, q, item, rooms)
	if archiveAt.IsZero() {
		return unbound
	}

	criteria := make(map[string]bool, len(plan.ResolutionReviewCriteria))
	for _, criterion := range plan.ResolutionReviewCriteria {
		criteria[criterion] = false
	}
	for _, criterion := range item.DoDChecklist {
		if _, approved := criteria[criterion.Text]; approved {
			criteria[criterion.Text] = true
		} else if !criterion.Completed {
			return criteriaChanged
		}
	}
	for _, matched := range criteria {
		if !matched {
			return criteriaChanged
		}
	}

	var evidence []string
	for _, id := range slices.Sorted(maps.Keys(rooms)) {
		if !activeInboxResolutionRequest(ctx, store, q) {
			return "Verifikasi arsip terhenti. Status task belum diperbarui."
		}
		at, failure := s.observeConversationResolution(ctx, id)
		if failure != nil || at == nil || at.Before(archiveAt) {
			return fmt.Sprintf("Task masih tertahan. Status arsip %s belum bisa dikonfirmasi.", id)
		}
		evidence = append(evidence, fmt.Sprintf("- %s — terarsip sejak %s", id, at.UTC().Format(time.RFC3339Nano)))
	}
	if !activeInboxResolutionRequest(ctx, store, q) {
		return "Verifikasi arsip terhenti. Status task belum diperbarui."
	}

	summary := fmt.Sprintf("%d dari %d percakapan terverifikasi terarsip.", len(evidence), len(rooms))
	if item.Status != task.TaskStatusDone {
		detail := summary + "\n\nBukti arsip server yang disetujui pemilik:\n" + strings.Join(evidence, "\n")
		for i := range item.DoDChecklist {
			criterion := &item.DoDChecklist[i]
			if _, approved := criteria[criterion.Text]; approved && !criterion.Completed {
				criterion.Completed = true
				criterion.Evidence = "Terbukti dari hasil pemeriksaan arsip server pada catatan penyelesaian, sesuai persetujuan pemilik."
			}
		}
		reviewCtx := context.WithValue(ctx, taskReviewCompletionKey{}, true)
		if _, err := s.taskSvc.AcceptInboxResolution(reviewCtx, item, taskActivityID("inbox-archive-review", item.ID, q.RequestID), detail); err != nil {
			log.Printf("accept historical inbox resolution task=%s request=%s: %v", item.ID, q.RequestID, err)
			return summary + "\n\nCuan belum bisa menyimpan penyelesaian task."
		}
	}
	return summary + "\n\nTask terkait sudah tuntas. Riwayat percobaan tetap tersimpan."
}

// Bind a legacy task to the same Owner's original Inbox request, then locate
// a distinct earlier native approval for exactly the rooms being reviewed.
func (s *Server) approvedInboxArchiveTime(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, item *task.Task, rooms map[string]struct{}) time.Time {
	origin, err := s.projectStudioRepo.GetMessageByID(ctx, item.SourceMessageID)
	if err != nil || origin == nil || origin.RoomID != q.RoomID || origin.AuthorType != "user" || origin.AuthorID != "operator_user" {
		return time.Time{}
	}
	requests, err := store.ListInboxRequests(ctx, q.RoomID)
	if err != nil {
		return time.Time{}
	}
	originHash := fmt.Sprintf("%x", sha256.Sum256([]byte(origin.Content)))
	ownsTask := false
	var archiveAt time.Time
	for _, previous := range requests {
		if previous.OwnerID != q.OwnerID || previous.State != "completed" || !previous.CreatedAt.Before(q.CreatedAt) {
			continue
		}
		if previous.MessageID == origin.ID && previous.PayloadHash == originHash {
			ownsTask = true
			if original := inboxResolutionApproval(previous, origin); original != nil &&
				!maps.Equal(rooms, inboxResolutionRoomSet(original.Plan.ResolveRoomIDs)) {
				return time.Time{}
			}
			continue
		}
		if previous.CreatedAt.Before(origin.CreatedAt) || !previous.CreatedAt.After(archiveAt) {
			continue
		}
		message, err := s.projectStudioRepo.GetMessageByID(ctx, previous.MessageID)
		if err != nil {
			return time.Time{}
		}
		if previousApproval := inboxResolutionApproval(previous, message); previousApproval != nil &&
			previousApproval.Plan.coordinatorResolution() && len(previousApproval.Plan.ResolutionReviewCriteria) == 0 &&
			maps.Equal(rooms, inboxResolutionRoomSet(previousApproval.Plan.ResolveRoomIDs)) {
			archiveAt = previous.CreatedAt
		}
	}
	if !ownsTask {
		return time.Time{}
	}
	return archiveAt
}

func inboxResolutionRoomSet(ids []string) map[string]struct{} {
	rooms := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		rooms[id] = struct{}{}
	}
	return rooms
}

func activeInboxResolutionRequest(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest) bool {
	state, err := store.GetInboxRequestState(ctx, q.RoomID, q.RequestID)
	return err == nil && state == "running" && ctx.Err() == nil && q.Deadline.After(time.Now())
}
