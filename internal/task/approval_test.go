package task

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestHasApprovableAttemptTreatsFinishedReadOnlyAuditAsApprovable(t *testing.T) {
	zero, one := 0, 1
	ops := &Task{ExecutionCategory: ExecutionCategoryOps}
	code := &Task{ExecutionCategory: ExecutionCategoryCode}

	finished := &TaskAttempt{Status: AttemptStatusFailed, ExitCode: &zero, ErrorMessage: "Read-only scope verification failed: repository state changed or could not be verified."}
	if !hasApprovableAttempt(ops, []*TaskAttempt{finished}) {
		t.Fatal("a completed read-only audit must be approvable from its report")
	}
	// The same platform check must never approve a code task without a verified
	// result, nor a task where no agent actually ran.
	if hasApprovableAttempt(code, []*TaskAttempt{finished}) {
		t.Fatal("a code task cannot be approved from a read-only scope failure")
	}
	unprepared := &TaskAttempt{Status: AttemptStatusFailed, ExitCode: &one, ErrorMessage: "read-only audit snapshot could not be prepared: saved verification snapshot changed or could not be verified"}
	if hasApprovableAttempt(ops, []*TaskAttempt{unprepared}) {
		t.Fatal("an attempt that never ran produced no result to approve")
	}
	if !hasApprovableAttempt(ops, []*TaskAttempt{{Status: AttemptStatusSucceeded}}) {
		t.Fatal("a succeeded attempt must remain approvable")
	}
}

func TestApproveTaskNamesUnverifiedAcceptanceCriteria(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, nil)
	ctx := context.Background()

	created, err := svc.CreateTask(ctx, "owner", CreateTaskRequest{
		Title:        "Superseded sample",
		DoDChecklist: []DoDItem{
			{Text: "Run build", Completed: true},
			{Text: "Verify live headers", Completed: false},
			{Text: "Confirm CDN cache", Completed: false},
			{Text: "Record screenshot", Completed: false},
			{Text: "Check install script", Completed: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	reviewStatus := TaskStatusReview
	if _, err := svc.UpdateTask(ctx, created.ID, "owner", UpdateTaskRequest{Status: &reviewStatus}); err != nil {
		t.Fatalf("UpdateTask(review): %v", err)
	}
	doneStatus := TaskStatusDone
	note := "Merged via follow-up"
	_, err = svc.UpdateTask(ctx, created.ID, "owner", UpdateTaskRequest{
		Status:       &doneStatus,
		CompleteNote: &note,
	})
	if !errors.Is(err, ErrInvalidTaskInput) {
		t.Fatalf("expected ErrInvalidTaskInput, got %v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"verify every acceptance criterion before approval",
		"Verify live headers",
		"Confirm CDN cache",
		"Record screenshot",
		"(+1 more)",
		"superseded by a completed follow-up task",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing %q", msg, want)
		}
	}
}
