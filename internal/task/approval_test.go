package task

import "testing"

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
