package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func inboxArchiveReviewCommand(text string) (taskID string, command bool) {
	fields := strings.Fields(text)
	if len(fields) == 0 || fields[0] != "/verifikasi-arsip" {
		return "", false
	}
	if len(fields) != 2 || !strings.HasPrefix(fields[1], "msg_") || !db.IsValidUUID(strings.TrimPrefix(fields[1], "msg_")) {
		return "", true
	}
	return fields[1], true
}

// Execute server-owned decisions before loading a model profile or prompt.
func (s *Server) runNativeInboxPlan(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, step func(string, string)) (*db.ProjectMessage, string, bool) {
	source, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil {
		return nil, inboxHandoffPersistenceWaiting, true
	}
	if source == nil {
		return nil, "The accepted message could not be found.", true
	}
	if taskID, command := inboxArchiveReviewCommand(source.Content); command && q.AgentID != "" &&
		source.RoomID == q.RoomID && source.AuthorType == "user" && source.AuthorID == "operator_user" &&
		q.OwnerID != "" && q.PayloadHash == fmt.Sprintf("%x", sha256.Sum256([]byte(source.Content))) {
		return inboxResolutionReply(q, s.prepareInboxArchiveReview(ctx, store, q, taskID)), "", true
	}
	decision := decodeInboxPlanDecision(source.Content)
	if decision == nil {
		return nil, "", false
	}
	if !decision.Plan.coordinatorResolution() || decision.Action == "defer" {
		if db.InboxRetryNeedsReconciliation(q) {
			return nil, "", false
		}
		receipt := inboxPlanReceipt(q, source)
		if receipt == nil || q.OwnerID == "" || q.AgentID == "" {
			return nil, fmt.Sprintf("The saved approval could not be verified (receipt=%t, owner=%t, agent=%t).", receipt != nil, q.OwnerID != "", q.AgentID != ""), true
		}
		if receipt.Action == "defer" {
			return inboxResolutionReply(q, "The plan is saved for later. You can approve it here when you are ready."), "", true
		}
		if err := s.validateInboxContinuation(ctx, q.RoomID, &receipt.Plan); err != nil {
			return nil, "The saved recommendation has changed. Check the latest task result before approving.", true
		}
		step("approved_plan", "Starting the exact plan approved in this conversation.")
		var writeErr error
		// A fresh typed approval fixes the task and launch IDs. Replaying its
		// deterministic write after a storage failure cannot duplicate work.
		if receipt.Plan.Continuation == nil {
			ctx = context.WithValue(ctx, inboxReviewLaunchErrorKey{}, &writeErr)
		}
		payload := approvedPlanDelegationPayload(receipt, q.MessageID)
		result := s.applyInboxDelegationRequest(ctx, q, "", &payload)
		if retryableReviewLaunchError(writeErr) {
			return nil, inboxHandoffPersistenceWaiting, true
		}
		return inboxResolutionReply(q, result), "", true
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

func (s *Server) prepareInboxArchiveReview(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, taskID string) string {
	const unavailable = "Kartu verifikasi belum bisa dibuat. Cuan perlu satu cakupan arsip yang sudah disetujui dan terverifikasi untuk task ini."
	if s.authSvc == nil {
		return unavailable
	}
	if _, err := s.authSvc.ActiveOwnerByID(ctx, q.OwnerID); err != nil {
		return unavailable
	}
	item := s.inboxArchiveReviewTask(ctx, q.RoomID, taskID)
	if item == nil || (item.Status != task.TaskStatusBlocked && item.Status != task.TaskStatusReview) {
		return "Pilih task arsip yang sedang tertahan atau menunggu tinjauan di percakapan ini."
	}
	rooms, archiveAt := s.approvedInboxArchiveScope(ctx, store, q, item, nil)
	if archiveAt.IsZero() {
		return unavailable
	}
	ids := slices.Sorted(maps.Keys(rooms))
	for _, id := range ids {
		at, failure := s.observeConversationResolution(ctx, id)
		if failure != nil || at == nil || at.Before(archiveAt) {
			return unavailable
		}
	}
	plan := inboxApprovalPlan{
		Title:            "Verifikasi arsip Inbox",
		Description:      "Percakapan yang diperiksa\n- " + strings.Join(ids, "\n- "),
		ApproveLabel:     "Setuju & Verifikasi",
		ResolveRoomIDs:   ids,
		ResolutionTaskID: taskID,
	}
	seenCriteria := make(map[string]bool)
	for _, criterion := range item.DoDChecklist {
		if !criterion.Completed && !seenCriteria[criterion.Text] {
			seenCriteria[criterion.Text] = true
			plan.ResolutionReviewCriteria = append(plan.ResolutionReviewCriteria, criterion.Text)
		}
	}
	if len(plan.ResolutionReviewCriteria) == 0 {
		return "Checklist task ini sudah lengkap. Gunakan kontrol tinjauan task untuk menuntaskannya."
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return unavailable
	}
	// JSON escapes preserve checklist text containing Markdown fences.
	content := "```cuan-approval\n" + strings.ReplaceAll(string(raw), "`", "\\u0060") + "\n```"
	if parseInboxApprovalPlan(content) == nil {
		return "Kartu verifikasi belum bisa dibuat. Periksa kriteria yang masih terbuka di task."
	}
	return fmt.Sprintf("Bukti arsip ditemukan untuk %d percakapan. Persetujuan tersedia di Inbox.\n\n%s", len(ids), content)
}

func (s *Server) inboxArchiveReviewTask(ctx context.Context, roomID, taskID string) *task.Task {
	if s.taskSvc == nil || taskID == "" {
		return nil
	}
	item, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil || item == nil || item.SourceRoomID != roomID || item.ID != "msg_"+item.SourceMessageID ||
		item.ExecutionCategory != task.ExecutionCategoryOps || task.RequiresPublish(item.RequiredStages) {
		return nil
	}
	return item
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
	item := s.inboxArchiveReviewTask(ctx, q.RoomID, plan.ResolutionTaskID)
	if item == nil {
		return unbound
	}
	rooms := inboxResolutionRoomSet(plan.ResolveRoomIDs)
	_, archiveAt := s.approvedInboxArchiveScope(ctx, store, q, item, rooms)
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

// Require the original Owner request plus a distinct prior native archive
// approval. Without a supplied or originally recorded room set, all candidate
// approvals must describe the same scope.
func (s *Server) approvedInboxArchiveScope(ctx context.Context, store db.InboxLifecycleRepository, q db.InboxRequest, item *task.Task, rooms map[string]struct{}) (map[string]struct{}, time.Time) {
	requests, err := store.ListInboxRequests(ctx, q.RoomID)
	if err != nil {
		return nil, time.Time{}
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return nil, time.Time{}
	}
	byID := make(map[string]*db.ProjectMessage, len(messages))
	for i := range messages {
		byID[messages[i].ID] = &messages[i]
	}
	origin := byID[item.SourceMessageID]
	if origin == nil || origin.RoomID != q.RoomID || origin.AuthorType != "user" || origin.AuthorID != "operator_user" {
		return nil, time.Time{}
	}
	originHash := fmt.Sprintf("%x", sha256.Sum256([]byte(origin.Content)))
	ownsTask := false
	var priorApprovals []db.InboxRequest
	for _, previous := range requests {
		if previous.OwnerID != q.OwnerID || previous.State != "completed" || !previous.CreatedAt.Before(q.CreatedAt) {
			continue
		}
		if previous.MessageID != origin.ID {
			if !previous.CreatedAt.Before(origin.CreatedAt) {
				priorApprovals = append(priorApprovals, previous)
			}
			continue
		}
		if previous.PayloadHash != originHash {
			continue
		}
		ownsTask = true
		if original := inboxResolutionApproval(previous, origin); original != nil {
			originalRooms := inboxResolutionRoomSet(original.Plan.ResolveRoomIDs)
			if rooms != nil && !maps.Equal(rooms, originalRooms) {
				return nil, time.Time{}
			}
			rooms = originalRooms
		}
	}
	if !ownsTask {
		return nil, time.Time{}
	}
	selected := rooms
	var archiveAt time.Time
	for _, previous := range priorApprovals {
		approval := inboxResolutionApproval(previous, byID[previous.MessageID])
		if approval == nil || !approval.Plan.coordinatorResolution() || len(approval.Plan.ResolutionReviewCriteria) != 0 {
			continue
		}
		approved := inboxResolutionRoomSet(approval.Plan.ResolveRoomIDs)
		if rooms != nil && !maps.Equal(rooms, approved) {
			continue
		}
		if selected != nil && !maps.Equal(selected, approved) {
			return nil, time.Time{}
		}
		selected = approved
		if previous.CreatedAt.After(archiveAt) {
			archiveAt = previous.CreatedAt
		}
	}
	return selected, archiveAt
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
