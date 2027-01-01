package server

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/server/inboxreview"
	"github.com/buchin/cuan/internal/task"
)

const (
	inboxReviewChangesInstruction = inboxreview.ChangesInstruction
	inboxReportProvenancePolicy   = inboxreview.ReportProvenancePolicy
	inboxReviewProviderWaiting    = "The review service is temporarily unavailable. Saved work will be reviewed automatically."
	// inboxProviderCapacityWait marks a turn whose provider ended on its own
	// deadline. It is a routing signal for the failover loop, never a user-facing
	// message: another permitted account or model should answer the same turn.
	inboxProviderCapacityWait = "\x00provider_capacity_wait"
	inboxReviewProviderPolicy = "Review inference reliability policy: v1"
)

type inboxReportedEvidence = inboxreview.ReportedEvidence

func reviewableTextMediaType(value string) bool {
	return inboxreview.ReviewableTextMediaType(value)
}

func reviewTextExcerpt(path string, budget int) (text, scope string, err error) {
	return inboxreview.ReviewTextExcerpt(path, budget)
}

func inboxReportEvidence(d *task.TaskDetailResponse) inboxReportedEvidence {
	return inboxreview.ReportEvidence(d)
}

func inboxReviewNeedsProvenanceRepair(d *task.TaskDetailResponse) bool {
	return inboxreview.ReviewNeedsProvenanceRepair(d)
}

// Review context distinguishes owner limits from a stricter automatic verifier
// stage. It never authorizes execution or changes the current attempt's policy.
func (s *Server) inboxApprovedTaskScope(ctx context.Context, d *task.TaskDetailResponse) (*executionpolicy.PublicationPolicy, string) {
	if d == nil {
		return nil, ""
	}
	owner, err := s.ownerContinuationLaunch(ctx, d)
	if err != nil {
		return nil, ""
	}
	policy := task.ScopePublicationPolicy(&d.Task)
	continuation := ""
	if owner != nil {
		policy = policy.Restrict(executionpolicy.FromInstructions(owner.Revision))
		continuation = owner.Revision
	}
	return &policy, continuation
}

// Only a validated tool-free evaluation can retry a transient provider failure.
// Unknown tools, malformed streams, cancellation, credentials and real work do
// not gain replay permission from a timeout-looking string.
func retryableInboxReviewProvider(ctx context.Context, failure string, safe bool, attachments int) bool {
	review, _ := ctx.Value(inboxTaskReviewKey{}).(bool)
	return review && attachments == 0 && safe && ctx.Err() == nil && failure == inboxReviewProviderWaiting
}

// Older workers converted a provider failure into a completed deterministic
// assessment. Re-evaluate that exact snapshot once; do not rerun task execution
// or rewrite the discarded provider result as a successful model review.
func legacyReviewProviderFailed(q db.InboxRequest) bool {
	if q.State != "completed" {
		return false
	}
	for i := len(q.Steps) - 1; i >= 0; i-- {
		step := q.Steps[i]
		if step.Kind == "result_validation" {
			return step.Text == "The provider timed out." || step.Text == "The provider reported a failure." || step.Text == "The runtime stopped without a final result."
		}
	}
	return false
}

// Keep the original policies verbatim. Only definitions of absent optional
// native observations can be omitted; outcome, scope and acceptance rules remain.
// Unknown input falls back to the full contract, never a permissive review.
func inboxReviewInstruction(snapshot string) string {
	var data map[string]json.RawMessage
	if json.Unmarshal([]byte(snapshot), &data) != nil || data == nil {
		return inboxReviewEvaluationInstruction
	}
	optional := map[string]string{
		"native_project_checks_passed, when present,":     "native_project_checks_passed",
		"prepared_inbox_approval, when present,":          "prepared_inbox_approval",
		"native_release_failure contains":                 "native_release_failure",
		"native_visual_verification, when present,":       "native_visual_verification",
		"verification_context, when present,":             "verification_context",
		"native_preparation_history contains":             "native_preparation_history",
		"account_outcome_context.original_scope=":         "account_outcome_context",
		"A publication_context with required=false":       "publication_context",
		"Source and release identity:":                    "publication_context",
		"running_project_release identifies":              "running_project_release",
		"github_connection_observation is":                "github_connection_observation",
		"live_result_context, when present,":              "live_result_context",
		"failed_repository_observation is":                "failed_repository_observation",
		"coordinator_publication_criteria, when present,": "coordinator_publication_criteria",
	}
	paragraphs := strings.Split(inboxReviewEvaluationInstruction, "\n\n")
	kept := make([]string, 0, len(paragraphs))
	for _, paragraph := range paragraphs {
		omit := false
		for prefix, key := range optional {
			if strings.HasPrefix(paragraph, prefix) {
				raw := strings.TrimSpace(string(data[key]))
				omit = raw == "" || raw == "null" || raw == "[]" || raw == "{}"
				break
			}
		}
		if !omit {
			kept = append(kept, paragraph)
		}
	}
	return strings.Join(kept, "\n\n")
}
