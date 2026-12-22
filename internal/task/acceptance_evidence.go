package task

import (
	"context"
	"strings"

	"github.com/buchin/cuan/internal/executionpolicy"
)

// AcceptanceOwnership records which original acceptance obligations this exact
// attempt is not authorized to satisfy. Publication belongs to the coordinator:
// a read-only verifier or a managed-release developer session is contractually
// forbidden from pushing or deploying, so grading it against a publication
// criterion guarantees a gap no attempt can ever close. That impossible gap is
// what made tasks cycle working -> verification -> working forever.
//
// Ownership is derived from the attempt's saved launch policy and the canonical
// native managed-release admission, never from report prose or task wording.
type AcceptanceOwnership struct {
	// CoordinatorOwnsPublication is true when the original task scope permits
	// publication but this exact attempt is not authorized to perform it.
	CoordinatorOwnsPublication bool
}

// AcceptanceGaps distinguishes a reported result from an unsubstantiated exit 0.
// Evidence is recorded per original criterion; these are reported observations,
// not a substitute for the runner's independent verification checks.
func AcceptanceGaps(t *Task) []string {
	return AcceptanceGapsFor(t, AcceptanceOwnership{})
}

// AcceptanceGapsFor reports only the gaps this exact attempt is responsible for.
// Coordinator-owned publication criteria stay in the checklist and remain
// enforced by the native publication gate; they are not this attempt's defect.
func AcceptanceGapsFor(t *Task, own AcceptanceOwnership) []string {
	var gaps []string
	if strings.TrimSpace(t.Summary) == "" {
		gaps = append(gaps, "A work summary is required.")
	}
	if strings.TrimSpace(t.CompleteNote) == "" {
		gaps = append(gaps, "Verification evidence is required.")
	}
	for _, item := range t.DoDChecklist {
		if own.CoordinatorOwnsPublication && executionpolicy.RequiresPublication(item.Text) {
			continue
		}
		if item.Completed && item.NotApplicable {
			gaps = append(gaps, "Acceptance criterion has conflicting verified and not-applicable states: "+item.Text)
			continue
		}
		if (!item.Completed && !item.NotApplicable) || strings.TrimSpace(item.Evidence) == "" {
			gaps = append(gaps, "Acceptance criterion needs verification evidence: "+item.Text)
		}
	}
	return gaps
}

// RequiresPublicationText reports whether one original criterion demands that
// the result reach a publication destination. Callers use it only to decide who
// is graded on that criterion; it never grants publication or waives a gap.
func RequiresPublicationText(text string) bool {
	return executionpolicy.RequiresPublication(text)
}

// PublicationPermittedByScope reports whether the original task itself allows
// publication. A task that forbids it has no coordinator publication stage, so
// a contradictory checklist item stays a planning finding instead of delegated
// work.
func PublicationPermittedByScope(t *Task) bool {
	if t == nil {
		return false
	}
	// Ops work runs on the installation, and read-only work never writes, so
	// neither has a release surface: their completion is the report. Grading
	// them as publishable made a real ops task (safe-disk-cleanup policy) park
	// as blocked with "atur target publikasi di Pengaturan Proyek" — an action
	// that cannot exist for it — which kept its Inbox conversation open with no
	// way to finish.
	if category := NormalizeExecutionCategory(t.ExecutionCategory); category == ExecutionCategoryOps || category == ExecutionCategoryReadOnly {
		return false
	}
	scope := ScopePublicationPolicy(t)
	return !scope.ReadOnlyRepository && !scope.DenyPush && !scope.DenyDeploy
}

// PublicationOwnedByCoordinator reports whether the exact attempt's launch
// policy forbids publication that the original task scope permits.
func PublicationOwnedByCoordinator(t *Task, policy executionpolicy.PublicationPolicy) bool {
	return PublicationPermittedByScope(t) && (policy.ReadOnlyRepository || policy.DenyPush || policy.DenyDeploy)
}

// AttemptAcceptanceOwnership derives ownership from the saved launch policy and
// the canonical native managed-release admission for one exact attempt.
func AttemptAcceptanceOwnership(ctx context.Context, store Store, t *Task, attemptID string) (AcceptanceOwnership, error) {
	if t == nil || strings.TrimSpace(attemptID) == "" || !PublicationPermittedByScope(t) {
		return AcceptanceOwnership{}, nil
	}
	policy, err := AttemptPublicationPolicy(ctx, store, t, attemptID)
	if err != nil {
		return AcceptanceOwnership{}, err
	}
	if PublicationOwnedByCoordinator(t, policy) {
		return AcceptanceOwnership{CoordinatorOwnsPublication: true}, nil
	}
	att, err := store.GetAttempt(ctx, attemptID)
	if err != nil || att == nil || att.TaskID != t.ID {
		return AcceptanceOwnership{}, err
	}
	activities, err := store.ListActivities(ctx, t.ID)
	if err != nil {
		return AcceptanceOwnership{}, err
	}
	admission, err := ManagedReleaseAdmission(t, att, activities)
	if err != nil {
		return AcceptanceOwnership{}, err
	}
	return AcceptanceOwnership{CoordinatorOwnsPublication: admission != nil}, nil
}

// coordinatorPublicationAttemptKinds are launch intents that exist only to
// supply independent evidence or to execute the coordinator's release stage.
// None of them may satisfy a publication criterion on its own.
var coordinatorPublicationAttemptKinds = map[string]bool{
	"verification":   true,
	"inspection":     true,
	"native_release": true,
}

// DetailAcceptanceOwnership resolves ownership from saved task detail alone, so
// predicates without a store handle apply the same invariant as the runner.
func DetailAcceptanceOwnership(d *TaskDetailResponse) AcceptanceOwnership {
	if d == nil || d.LatestAttempt == nil || !PublicationPermittedByScope(&d.Task) {
		return AcceptanceOwnership{}
	}
	if coordinatorPublicationAttemptKinds[d.LatestAttempt.Kind] {
		return AcceptanceOwnership{CoordinatorOwnsPublication: true}
	}
	admission, err := ManagedReleaseAdmission(&d.Task, d.LatestAttempt, d.Activities)
	return AcceptanceOwnership{CoordinatorOwnsPublication: err == nil && admission != nil}
}
