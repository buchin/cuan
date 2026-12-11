package task

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Production regression (msg_be911c00...): a read-only verifier succeeded
// against source commit A, then One-Click Apply recorded merge commit B over
// task.CommitSHA. The native source receipt stopped validating and the task
// parked blocked behind contradicting reviews. Restoring the exact bound
// source identity (the merge stays in the note) makes the proof valid again.
func TestReconcileVerificationIdentityRestoresAppliedOverwrite(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	item := &Task{
		ID: "msg_verify_identity", ProjectID: "proj_test", Title: "Verify identity",
		Instructions: "Do the work.", Status: TaskStatusBlocked,
		SourceRoomID: "room-1", AssignedAgent: "agent_cuan", ExecutionCategory: ExecutionCategoryCode,
		CreatedAt: time.Now().UTC(),
	}
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	zero := 0
	source, err := svc.CreateAttempt(ctx, item.ID, "owner", CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
	must(err)
	time.Sleep(time.Millisecond)
	source.Status = AttemptStatusSucceeded
	source.RunnerID = "runner-01"
	dst := source.CreatedAt.Add(time.Minute)
	source.StartedAt = &source.CreatedAt
	source.FinishedAt = &dst
	source.ExitCode = &zero
	must(store.UpdateAttempt(ctx, source))

	sourceCommit := strings.Repeat("a", 40)
	appliedCommit := strings.Repeat("d", 40)
	summary := "Project verification: go test ./... (exit 0)"
	rawRecord, _ := json.Marshal(RunnerVerificationRecord{Summary: summary})
	must(store.CreateActivity(ctx, &TaskActivity{
		ID: "verification:" + source.ID, TaskID: item.ID, AttemptID: &source.ID,
		Author: "runner-01", ActivityType: ActivityTypeRunnerVerification,
		Message: string(rawRecord), CreatedAt: dst,
	}))

	proof := VerificationIntent{
		SourceAttemptID:        source.ID,
		SourceCommit:           sourceCommit,
		InstructionsHash:       LaunchInstructionsHash(item.Instructions),
		OwnerID:                "owner",
		RoomID:                 "room-1",
		SourceRequestID:        "req-source",
		AssessmentRequestID:    "req-assess",
		SourceVerificationHash: VerificationSummaryHash(summary),
	}
	rawProof, _ := json.Marshal(proof)
	now := time.Now().UTC()
	launch := &TaskLaunch{
		TaskID: item.ID, ProjectID: item.ProjectID,
		RequestID:        VerificationRequestID(item.ID, proof.SourceCommit, proof.SourceAttemptID),
		OwnerID:          "owner",
		RoomID:           "room-1",
		SourceRequestID:  "req-source",
		AgentID:          "agent_cuan",
		InstructionsHash: proof.InstructionsHash,
		Revision:         readOnlyIntentScope + VerificationIntentMarker + string(rawProof),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}
	saved, err := svc.SaveLaunch(ctx, *launch)
	must(err)
	_, err = svc.ClaimLaunch(ctx, time.Now(), "dispatcher", saved.ID)
	must(err)
	verifier, err := svc.CreateAttempt(ctx, item.ID, "owner", CreateAttemptRequest{
		RunnerID:  "runner-01",
		AgentName: "agent_cuan",
		RequestID: launch.RequestID,
	})
	must(err)
	vStart := verifier.CreatedAt
	vFinish := vStart.Add(time.Minute)
	verifier.Status = AttemptStatusSucceeded
	verifier.StartedAt = &vStart
	verifier.FinishedAt = &vFinish
	verifier.ExitCode = &zero
	must(store.UpdateAttempt(ctx, verifier))
	must(store.CreateActivity(ctx, &TaskActivity{
		ID: "verification-source:" + verifier.ID, TaskID: item.ID, AttemptID: &verifier.ID,
		Author: "runner-01", ActivityType: "verification_source_verified",
		Message: sourceCommit, CreatedAt: vFinish,
	}))
	must(svc.FinishLaunch(ctx, saved.ID, "dispatcher", "stopped", vFinish, ""))

	// Simulate One-Click Apply overwriting CommitSHA with the merge commit.
	current := store.tasks[item.ID]
	current.CommitSHA = appliedCommit
	current.CompleteNote = "Verified.\n\n🚀 Perubahan telah berhasil diterapkan (Commit " + appliedCommit + "). Verifikasi deployment production belum dikonfirmasi."
	must(store.UpdateTask(ctx, current))

	restored, err := svc.ReconcileVerificationIdentity(ctx, item.ID)
	if err != nil || !restored {
		t.Fatalf("expected overwritten CommitSHA to be restored, restored=%v err=%v", restored, err)
	}
	if store.tasks[item.ID].CommitSHA != sourceCommit {
		t.Fatalf("expected CommitSHA %s, got %s", sourceCommit, store.tasks[item.ID].CommitSHA)
	}
	if !strings.Contains(store.tasks[item.ID].CompleteNote, appliedCommit) {
		t.Fatal("applied merge record must remain in the completion note")
	}
	again, err := svc.ReconcileVerificationIdentity(ctx, item.ID)
	if err != nil || again {
		t.Fatalf("second reconcile must be a no-op, again=%v err=%v", again, err)
	}
	if _, err := ValidateVerificationSource(ctx, store, store.tasks[item.ID], verifier.ID); err != nil {
		t.Fatalf("verification source must validate after restore: %v", err)
	}
}
