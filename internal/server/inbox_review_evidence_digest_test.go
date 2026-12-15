package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// Auto-apply replaces the task's CommitSHA with the applied merge commit
// after the review assessment was saved. AttemptChangeEvidence then reports
// the runner record invalid (ResultCommit != CommitSHA), which changed the
// evidence digest and made every digest-bound reader lose the saved
// assessment — the release sweep classified the applied task unclassified
// forever (production: routine audit task applied to dev, deployed, then
// parked blocked with zero recovery activity).
func TestEvidenceDigestMatchesAfterAutoApply(t *testing.T) {
	sourceSHA := strings.Repeat("a", 40)
	appliedSHA := strings.Repeat("c", 40)
	attemptID := "att_digest_test"

	changes, _ := json.Marshal(map[string]any{
		"changes": map[string]any{"result_commit": sourceSHA, "summary": "1 file changed"},
	})
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "task_digest_test",
			Status:       task.TaskStatusReview,
			CommitSHA:    sourceSHA,
			Summary:      "ringkasan pekerjaan",
			CompleteNote: "catatan awal",
			TestSummary:  "tests pass",
			DiffSummary:  "1 file changed",
		},
		LatestAttempt: &task.TaskAttempt{
			ID:       attemptID,
			TaskID:   "task_digest_test",
			RunnerID: "runner-01",
			Status:   task.AttemptStatusSucceeded,
			ExitCode: ptrInt(0),
		},
		Attempts: []*task.TaskAttempt{{
			ID: attemptID, TaskID: "task_digest_test", RunnerID: "runner-01",
			Status: task.AttemptStatusSucceeded, ExitCode: ptrInt(0),
		}},
	}
	detail.Activities = []*task.TaskActivity{{
		ID:           "verification:" + attemptID,
		TaskID:       detail.ID,
		AttemptID:    &attemptID,
		ActivityType: task.ActivityTypeRunnerVerification,
		Author:       "runner-01",
		Message:      string(changes),
	}}

	saved := inboxReviewEvidenceDigest(detail)
	if !inboxReviewEvidenceDigestMatches(detail, saved) {
		t.Fatal("precondition: digest must match its own detail")
	}

	// Mirror autoApplyAndDeployTask's bookkeeping: applied commit identity
	// plus the applied footer appended to the completion note.
	applied := *detail
	applied.CommitSHA = appliedSHA
	applied.CompleteNote = detail.CompleteNote + "\n\n🚀 Perubahan telah berhasil diterapkan (Commit " + appliedSHA + "). Verifikasi deployment production belum dikonfirmasi."
	if !inboxReviewEvidenceDigestMatches(&applied, saved) {
		t.Fatal("digest must still match after auto-apply replaced the commit identity")
	}

	// Negative control: genuine evidence changes must not be forgiven.
	changed := applied
	changed.Summary = detail.Summary + " diubah"
	if inboxReviewEvidenceDigestMatches(&changed, saved) {
		t.Fatal("digest forgiveness must not match altered summary evidence")
	}
	changedBack := applied
	changedBack.CompleteNote = detail.CompleteNote + "\n\ncatatan lain"
	if inboxReviewEvidenceDigestMatches(&changedBack, saved) {
		t.Fatal("digest forgiveness must not match altered completion notes")
	}
}

func ptrInt(v int) *int { return &v }
