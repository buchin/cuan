package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// A continuation is a proposal tied to an independently saved assessment. It
// grants no authority until the owner selects the persisted message.
type inboxContinuationPlan struct {
	RemainingWork       string `json:"remaining_work,omitempty"`
	TaskID              string `json:"task_id"`
	AttemptID           string `json:"attempt_id"`
	AssessmentRequestID string `json:"assessment_request_id"`
	Revision            string `json:"revision"`
}

func continuationPlan(d *task.TaskDetailResponse, request string, decision inboxReviewEvaluation) string {
	if d == nil || d.LatestAttempt == nil || d.ProjectID == "" || (decision.Decision != "revise" && decision.Decision != "blocked") || strings.TrimSpace(decision.Revision) == "" || decision.RemainingWork == "external" {
		return ""
	}
	title, description := continuationPresentation(decision.RemainingWork)
	plan := inboxApprovalPlan{Title: title, Description: description, ProjectID: d.ProjectID,
		Continuation: &inboxContinuationPlan{TaskID: d.ID, AttemptID: d.LatestAttempt.ID, AssessmentRequestID: request, Revision: decision.Revision, RemainingWork: decision.RemainingWork}}
	raw, _ := json.Marshal(plan)
	return "\n\n```cuan-approval\n" + string(raw) + "\n```"
}

var ErrInboxContinuationStale = errors.New("This recommendation is no longer current. Check the latest task result before approving.")

func (s *Server) validateInboxContinuation(ctx context.Context, room string, plan *inboxApprovalPlan) error {
	if plan.Continuation == nil {
		return nil
	}
	c := plan.Continuation
	if s.taskSvc == nil || c.AssessmentRequestID == "" {
		return fmt.Errorf("%w: taskSvc nil or AssessmentRequestID empty", ErrInboxContinuationStale)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, c.TaskID)
	if err != nil || d == nil {
		return fmt.Errorf("%w: get task detail err=%v, d=%v", ErrInboxContinuationStale, err, d)
	}
	if d.SourceRoomID != room {
		return fmt.Errorf("%w: room mismatch: %s != %s", ErrInboxContinuationStale, d.SourceRoomID, room)
	}
	if d.ProjectID != plan.ProjectID {
		return fmt.Errorf("%w: project mismatch: %s != %s", ErrInboxContinuationStale, d.ProjectID, plan.ProjectID)
	}
	if d.Status != task.TaskStatusBlocked {
		return fmt.Errorf("%w: status mismatch: %s != blocked", ErrInboxContinuationStale, d.Status)
	}
	if d.LatestAttempt == nil || d.LatestAttempt.ID != c.AttemptID {
		return fmt.Errorf("%w: attempt mismatch", ErrInboxContinuationStale)
	}
	if d.LatestAttempt.Status == task.AttemptStatusCanceled || d.LatestAttempt.Status == task.AttemptStatusRunning || d.LatestAttempt.Status == task.AttemptStatusQueued {
		return fmt.Errorf("%w: attempt status: %s", ErrInboxContinuationStale, d.LatestAttempt.Status)
	}
	if launch, err := s.taskSvc.LatestLaunch(ctx, d.ID); err != nil && !errors.Is(err, task.ErrTaskNotFound) {
		return fmt.Errorf("%w: launch err=%v", ErrInboxContinuationStale, err)
	} else if launch != nil && (launch.State == "queued" || launch.State == "claimed" || launch.State == "started") {
		return fmt.Errorf("%w: active launch %s", ErrInboxContinuationStale, launch.State)
	}
	assessment, ok := reviewAssessment(d, c.AssessmentRequestID)
	if !ok {
		return fmt.Errorf("%w: reviewAssessment not found", ErrInboxContinuationStale)
	}
	if assessment.Decision != "revise" && assessment.Decision != "blocked" {
		return fmt.Errorf("%w: decision neither revise nor blocked: %s", ErrInboxContinuationStale, assessment.Decision)
	}
	// Execution authority comes from the saved assessment's revision, never from
	// its explanation. A blocked verdict records a question or prerequisite the
	// owner must answer; the review contract forbids it from carrying a revision.
	// Synthesizing one here made a plain question executable, so one tap re-ran
	// the whole task with the question as its prompt and spent an attempt without
	// any new information.
	authored := strings.TrimSpace(assessment.Revision)
	if authored == "" {
		return fmt.Errorf("%w: saved assessment authorizes no revision (decision %s)", ErrInboxContinuationStale, assessment.Decision)
	}
	if strings.TrimSpace(c.Revision) != authored {
		return fmt.Errorf("%w: revision %q does not match the authorized revision", ErrInboxContinuationStale, c.Revision)
	}
	if !continuationDescriptionMatches(plan, assessment) {
		return fmt.Errorf("%w: continuationDescriptionMatches false", ErrInboxContinuationStale)
	}
	return nil
}
