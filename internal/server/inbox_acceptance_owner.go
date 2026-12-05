package server

import (
	"context"

	"github.com/buchin/cuan/internal/task"
)

// executionAcceptanceOwnership identifies the original obligations the current
// attempt is not authorized to satisfy. Publication belongs to the coordinator
// whenever the approved task scope permits it but this exact attempt is
// read-only (independent verification, live inspection, native release) or is a
// managed-release developer session that may not push or deploy.
//
// The saved launch policy is the authority; a model report cannot grant or
// remove publication ownership. Detail-only callers use
// task.DetailAcceptanceOwnership so the same invariant applies without a store.
func (s *Server) executionAcceptanceOwnership(ctx context.Context, d *task.TaskDetailResponse) task.AcceptanceOwnership {
	if d == nil || d.LatestAttempt == nil {
		return task.AcceptanceOwnership{}
	}
	own := task.DetailAcceptanceOwnership(d)
	if own.CoordinatorOwnsPublication || s == nil || s.taskSvc == nil {
		return own
	}
	policy, err := task.AttemptPublicationPolicy(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err == nil && task.PublicationOwnedByCoordinator(&d.Task, policy) {
		own.CoordinatorOwnsPublication = true
	}
	return own
}

// executionAcceptanceGaps reports only the gaps this exact attempt can close.
// Coordinator-owned publication criteria stay in the checklist and remain
// enforced by the native publication gate; grading a read-only attempt on them
// is what requeued the same work forever.
func (s *Server) executionAcceptanceGaps(ctx context.Context, d *task.TaskDetailResponse) []string {
	if d == nil {
		return nil
	}
	return task.AcceptanceGapsFor(&d.Task, s.executionAcceptanceOwnership(ctx, d))
}

// detailAcceptanceGaps applies the same invariant for predicates that only have
// saved task detail (no store handle or request context).
func detailAcceptanceGaps(d *task.TaskDetailResponse) []string {
	if d == nil {
		return nil
	}
	return task.AcceptanceGapsFor(&d.Task, task.DetailAcceptanceOwnership(d))
}

// coordinatorPublicationCriteria lists the checklist items this exact attempt
// must leave to the coordinator's publication stage. The assessor sees the
// exact text so it never routes one of them back to implementation or
// verification, and it can still judge any non-publication requirement the
// same criterion carries.
func coordinatorPublicationCriteria(d *task.TaskDetailResponse, own task.AcceptanceOwnership) []string {
	if d == nil || !own.CoordinatorOwnsPublication {
		return nil
	}
	var criteria []string
	for _, item := range d.DoDChecklist {
		if task.RequiresPublicationText(item.Text) && !item.Completed {
			criteria = append(criteria, item.Text)
		}
	}
	return criteria
}

// rerouteCoordinatorPublicationGap stops a revise decision from becoming
// another implementation or verification attempt when this exact attempt has no
// responsible gap left. The only unmet original criteria are publication
// criteria owned by the coordinator, which this attempt is contractually
// forbidden to satisfy. The remaining work is therefore publication and must
// follow the native release path. Without this, an assessor that reads an
// unfinished publication criterion as "the attempt failed" requeues the same
// work forever, even though no attempt in that loop may push or deploy.
func (s *Server) rerouteCoordinatorPublicationGap(ctx context.Context, d *task.TaskDetailResponse, decision inboxReviewEvaluation) inboxReviewEvaluation {
	if d == nil || d.LatestAttempt == nil || decision.Decision != "revise" || decision.RequestedOutcome == "needs_input" {
		return decision
	}
	if decision.RemainingWork != "implementation" && decision.RemainingWork != "verification" {
		return decision
	}
	if !inboxReviewExecutionSucceeded(d) || nativeProjectCheckFailure(d) != "" {
		return decision
	}
	// A missing independent review is the verifier's authorized work, not a
	// publication gap. Never suppress that admission.
	if s.independentCodeReviewMissing(ctx, d) {
		return decision
	}
	own := s.executionAcceptanceOwnership(ctx, d)
	if !own.CoordinatorOwnsPublication || len(coordinatorPublicationCriteria(d, own)) == 0 {
		return decision
	}
	if len(s.executionAcceptanceGaps(ctx, d)) > 0 {
		return decision
	}
	decision.RemainingWork = "publication"
	decision.SourceReview = "pass"
	decision.RequestedOutcome = "unfinished"
	if decision.ManagerAction == "" {
		decision.ManagerAction = "continue"
	}
	if decision.ManagerReason == "" {
		decision.ManagerReason = "Every original criterion this attempt is authorized to satisfy is evidenced; only native publication remains."
	}
	if decision.Finding == "" {
		decision.Finding = publicationGapIncomplete
	}
	if decision.Explanation == "" {
		decision.Explanation = decision.Finding
	}
	return decision
}
