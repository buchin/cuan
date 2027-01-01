package server

import (
	"context"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestPostContinuationActionCardSkipsRedundantApprovalOnAutoApplyFailure(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_auto_apply",
		Title:     "Drag Drop Upload",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:            "msg_auto_apply_1",
			ProjectID:     "proj_auto_apply",
			SourceRoomID:  room.ID,
			AssignedAgent: "agent_cuan",
			Status:        task.TaskStatusBlocked,
			Instructions:  "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nEnable drag-drop upload.",
			CompleteNote:  "5 of 6 DoD PASS.\n\n⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (repository has pending work or cannot be inspected; saved files were preserved). Hasil pekerjaan tetap tersimpan untuk ditinjau.",
		},
		LatestAttempt: &task.TaskAttempt{ID: "att_4"},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "publication",
		Finding:       "Rilis hasil yang diperiksa belum tuntas.",
		Explanation:   "Rilis hasil yang diperiksa belum tuntas.",
		Revision:      "Publish commit 6722426 to live.",
	}

	srv.postContinuationActionCard(ctx, detail, "req_pub", assessment)

	msgs, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	body := msgs[0].Content
	if strings.Contains(body, "```cuan-approval") {
		t.Fatalf("expected no redundant cuan-approval card when allow_push/allow_deploy already granted, got: %s", body)
	}
	if !strings.Contains(body, "repository has pending work or cannot be inspected; saved files were preserved") {
		t.Fatalf("expected concrete auto-apply reason in message, got: %s", body)
	}
	if !strings.Contains(body, "tidak perlu menyetujui ulang") {
		t.Fatalf("expected clear non-reapproval message, got: %s", body)
	}
}

func TestAutoApplyFailureReasonPreservesNestedParentheses(t *testing.T) {
	note := "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (remote merge failed (repository observation unavailable (status 404)); local fallback failed: dirty). Hasil pekerjaan tetap tersimpan."
	want := "remote merge failed (repository observation unavailable (status 404)); local fallback failed: dirty"
	if got := autoApplyFailureReason(note); got != want {
		t.Fatalf("autoApplyFailureReason() = %q, want %q", got, want)
	}
}

func TestPostContinuationActionCardIgnoresLegacyAutoApplyNoteForManagedRelease(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_managed",
		Title:     "Contacts CSV",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	attID := "att_managed_1"
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:            "msg_managed_1",
			ProjectID:     "proj_managed",
			SourceRoomID:  room.ID,
			AssignedAgent: "agent_cuan",
			Status:        task.TaskStatusBlocked,
			Instructions:  "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nAdd CSV export.",
			CompleteNote:  "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (remote merge failed (repository observation unavailable (status 404))).",
		},
		LatestAttempt: &task.TaskAttempt{ID: attID},
		Activities: []*task.TaskActivity{
			{ID: "managed-release-claim:" + attID, TaskID: "msg_managed_1", AttemptID: &attID, ActivityType: "managed_release_claim"},
		},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "publication",
		Finding:       "Perlu verifikasi tambahan.",
		Explanation:   "Perlu verifikasi tambahan.",
		Revision:      "Complete filter CSV assertions.",
	}
	srv.postContinuationActionCard(ctx, detail, "req_pub", assessment)
	msgs, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	if strings.Contains(msgs[0].Content, "penggabungan otomatis ke sistem live tertahan") {
		t.Fatalf("managed release task must not emit legacy auto-apply blocker card: %s", msgs[0].Content)
	}
}

func TestPostContinuationActionCardSuppressesReapprovalForAuthorizedPublication(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_pub", Title: "Project Activity"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:            "msg_pub_1",
			ProjectID:     "proj_pub",
			SourceRoomID:  room.ID,
			AssignedAgent: "agent_cuan",
			Status:        task.TaskStatusBlocked,
			Instructions:  "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nFix Activity branch.",
		},
		LatestAttempt: &task.TaskAttempt{ID: "att_pub_1"},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "publication",
		Finding:       "Rilis hasil yang diperiksa belum tuntas.",
		Explanation:   "Rilis hasil yang diperiksa belum tuntas.",
		Revision:      "Publish verified commit to live.",
	}
	srv.postContinuationActionCard(ctx, detail, "req_pub", assessment)
	msgs, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected redundant publication re-approval card suppressed when allow_push/allow_deploy already granted, got: %s", msgs[0].Content)
	}
}

func TestStoppedLaunchDoesNotGhostPORoom(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "default", Title: "Termapi"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:            "msg_f8e5e79f",
			ProjectID:     "default",
			SourceRoomID:  room.ID,
			AssignedAgent: "agent_cuan",
			Status:        task.TaskStatusBlocked,
			Instructions:  "Cuan managed delegation v1.\nTermapi magic link.",
		},
		LatestAttempt: &task.TaskAttempt{ID: "att_12"},
		Launch: &task.LaunchInfo{
			State:     "stopped",
			SafeError: "The original user authorization is unavailable or cancelled.",
		},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "implementation",
		ManagerAction: "continue",
		Finding:       "Alur magic link sudah dibuat dan tes lokal lulus, tetapi belum dipasang di target.",
		Explanation:   "Alur magic link sudah dibuat dan tes lokal lulus, tetapi belum dipasang di target.",
		Revision:      "Apply and verify on target.",
	}
	if shouldSuppressInternalReviseNotice(detail, assessment, false) {
		t.Fatal("stopped launch with safe_error must never be suppressed from PO room")
	}
	srv.postContinuationActionCard(ctx, detail, "req_12", assessment)
	msgs, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0].Content, "izin awal tugas ini") {
		t.Fatalf("expected clear Indonesian explanation in PO room, got %d msgs: %+v", len(msgs), msgs)
	}
	// Active/no-launch internal revise must still stay suppressed.
	running := *detail
	running.Launch = &task.LaunchInfo{State: "queued"}
	if !shouldSuppressInternalReviseNotice(&running, assessment, false) {
		t.Fatal("queued internal revise must stay suppressed from PO room")
	}
}
