package server

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// tryDeterministicNativeReleaseCompletion closes a task straight to done when
// independent source review already approved the implementation, native_release
// succeeded with a verified healthy deployment receipt, and no acceptance gap
// remains. This avoids a redundant coordinator LLM evaluation call (~19s) on
// clean releases while keeping every safety gate intact.
func (s *Server) tryDeterministicNativeReleaseCompletion(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s == nil || s.taskSvc == nil || detail == nil || detail.LatestAttempt == nil {
		return false
	}
	if detail.Status == task.TaskStatusDone || detail.Status == "cancelled" || detail.Status == "canceled" {
		return false
	}
	if detail.LatestAttempt.Kind != "native_release" || detail.LatestAttempt.Status != task.AttemptStatusSucceeded {
		return false
	}
	if len(detail.DoDChecklist) == 0 {
		return false
	}
	for _, item := range detail.DoDChecklist {
		if !item.Completed {
			return false
		}
	}
	if len(s.executionAcceptanceGaps(ctx, detail)) > 0 {
		return false
	}
	hasSourceApproval := false
	hasHealthyDeploy := false
	for _, act := range detail.Activities {
		if act == nil {
			continue
		}
		if act.ActivityType == "native_source_review_approved" {
			hasSourceApproval = true
		}
		if act.ActivityType == "deployment_verified" &&
			act.Author == "cuan-deploy" &&
			act.AttemptID != nil && *act.AttemptID == detail.LatestAttempt.ID {
			var payload struct {
				Health string `json:"health"`
				Status string `json:"status"`
			}
			if err := json.Unmarshal([]byte(act.Message), &payload); err == nil {
				if strings.EqualFold(payload.Health, "healthy") || strings.EqualFold(payload.Status, "success") {
					hasHealthyDeploy = true
				}
			}
		}
	}
	if !hasSourceApproval || !hasHealthyDeploy {
		return false
	}
	done := task.TaskStatusDone
	if detail.Status != task.TaskStatusReview {
		review := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{Status: &review}); err != nil {
			return false
		}
	}
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{
		Status: &done,
	})
	if err != nil || updated == nil {
		return false
	}
	_ = s.PostTaskCompletionMessage(ctx, updated)
	return true
}
