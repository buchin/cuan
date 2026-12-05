package task

// hasApprovableAttempt reports whether an attempt history already contains a
// result the task service can accept as the basis of approval.
//
// The service is authoritative and validates this invariant on write. Keep this
// predicate as the single source of truth for both the write path and read-side
// orchestrators: a reconciler that promotes a task to review must only do so
// when the service can approve it. Otherwise a task whose attempts all failed
// is promoted and refused every watchdog cycle, which strands it in review and
// churns status, activities and updated_at forever.
func hasApprovableAttempt(t *Task, attempts []*TaskAttempt) bool {
	// A non-publishing task's deliverable is its report. Its work can finish
	// while the local read-only checkout check cannot prove the workspace was
	// untouched (production msg_c848687d: the live ops work was done and
	// reported, but every attempt was marked failed by that platform check).
	nonPublishing := publishesNothing(t)
	for _, a := range attempts {
		if a == nil {
			continue
		}
		if a.Status == AttemptStatusSucceeded {
			return true
		}
		if a.ExitCode == nil || *a.ExitCode != 0 {
			continue
		}
		if a.ErrorMessage == PublicationReceiptRequiredMessage {
			return true
		}
		if nonPublishing && ReadOnlyVerificationAttemptCompleted(a) {
			return true
		}
	}
	return false
}

// publishesNothing reports whether the task's completion is its report rather
// than a source publication. Read-only scope failures only occur for those
// tasks, and their completion never depends on a release.
func publishesNothing(t *Task) bool {
	if t == nil {
		return false
	}
	return t.ExecutionCategory == ExecutionCategoryOps || t.ExecutionCategory == ExecutionCategoryReadOnly
}

// Approvable exposes the service's approval invariant on a task snapshot so
// read-side orchestrators can avoid an approval that is guaranteed to be
// refused.
func (d *TaskDetailResponse) Approvable() bool {
	if d == nil || d.LatestAttempt == nil {
		return true
	}
	return d.LatestAttempt.Status == AttemptStatusSucceeded || hasApprovableAttempt(&d.Task, d.Attempts)
}
