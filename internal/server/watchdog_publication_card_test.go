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
