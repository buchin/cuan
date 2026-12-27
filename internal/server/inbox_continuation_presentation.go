package server

import (
	"strings"

	"github.com/buchin/cuan/internal/server/inboxreview"
)

func continuationPresentation(remaining string) (title, description string) {
	return inboxreview.ContinuationPresentation(remaining)
}

func continuationDescriptionMatches(plan *inboxApprovalPlan, assessment inboxReviewEvaluation) bool {
	c := plan.Continuation
	if c == nil {
		return false
	}
	// Exact old proposals stay approvable. Rendering them never changes the
	// persisted scope selected by the approval endpoint.
	if c.RemainingWork == "" && plan.Description == c.Revision {
		return true
	}
	title, description := continuationPresentation(assessment.RemainingWork)
	titleMatches := plan.Title == title || strings.HasPrefix(strings.TrimSpace(plan.Title), "Lanjutkan")
	remainingMatches := c.RemainingWork == assessment.RemainingWork || c.RemainingWork == "" || assessment.RemainingWork == ""
	descMatches := plan.Description == description ||
		plan.Description == assessment.Explanation ||
		plan.Description == assessment.Finding ||
		plan.Description == c.Revision ||
		plan.Description == assessment.Revision ||
		strings.TrimSpace(plan.Description) == ""
	return remainingMatches && titleMatches && descMatches
}

func presentContinuationPlan(plan *inboxApprovalPlan) *inboxApprovalPlan {
	if plan == nil {
		return nil
	}
	if plan.Continuation == nil {
		return plan
	}
	visible := *plan
	visible.Title, visible.Description = continuationPresentation(plan.Continuation.RemainingWork)
	return &visible
}

func presentContinuationText(content string, plan *inboxApprovalPlan) string {
	if plan == nil || plan.Continuation == nil {
		return content
	}
	return inboxreview.PresentContinuationText(content)
}

func cleanStaleContinuationText(content string) string {
	return inboxreview.CleanStaleContinuationText(content)
}
