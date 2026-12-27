package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// tryDeterministicNativeReleaseCompletion closes a task straight to done when
// independent source review already approved the implementation, native_release
// succeeded with a verified healthy deployment receipt, and no acceptance gap
// remains. This avoids a redundant coordinator LLM evaluation call (~19s) on
// clean releases while keeping every safety gate intact.
func hasHealthyNativeDeployReceipt(detail *task.TaskDetailResponse, attemptID string) bool {
	if detail == nil || attemptID == "" {
		return false
	}
	for _, act := range detail.Activities {
		if act == nil || act.ActivityType != "deployment_verified" || act.Author != "cuan-deploy" || act.AttemptID == nil || *act.AttemptID != attemptID {
			continue
		}
		var payload struct {
			Health string `json:"health"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal([]byte(act.Message), &payload); err == nil {
			if strings.EqualFold(payload.Health, "healthy") || strings.EqualFold(payload.Status, "success") {
				return true
			}
		}
	}
	return false
}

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
	if !allDoDItemsCompleted(detail.DoDChecklist) {
		if len(detail.DoDChecklist) == 0 {
			log.Printf("[DeterministicReleaseDone] task=%s skipped: empty dod_checklist", detail.ID)
		} else {
			for _, item := range detail.DoDChecklist {
				if !item.Completed {
					log.Printf("[DeterministicReleaseDone] task=%s skipped: incomplete DoD item %q", detail.ID, item.Text)
					break
				}
			}
		}
		return false
	}
	gaps := s.executionAcceptanceGaps(ctx, detail)
	if len(gaps) > 0 {
		log.Printf("[DeterministicReleaseDone] task=%s skipped: %d acceptance gap(s): %v", detail.ID, len(gaps), gaps)
		return false
	}
	hasSourceApproval := false
	for _, act := range detail.Activities {
		if act != nil && act.ActivityType == "native_source_review_approved" {
			hasSourceApproval = true
			break
		}
	}
	hasHealthyDeploy := hasHealthyNativeDeployReceipt(detail, detail.LatestAttempt.ID)
	stage := resolveTaskCompletionStage(taskStageInput{
		TaskStatus:          detail.Status,
		LatestAttemptKind:   detail.LatestAttempt.Kind,
		LatestAttemptStatus: detail.LatestAttempt.Status,
		AllDoDCompleted:     true,
		AcceptanceGapCount:  len(gaps),
		HasSourceApproval:   hasSourceApproval,
		HasHealthyDeploy:    hasHealthyDeploy,
	})
	if stage != taskStageDone {
		log.Printf("[DeterministicReleaseDone] task=%s skipped: stage=%s source_approval=%v healthy_deploy=%v attempt=%s", detail.ID, stage, hasSourceApproval, hasHealthyDeploy, detail.LatestAttempt.ID)
		return false
	}
	done := task.TaskStatusDone
	if detail.Status != task.TaskStatusReview {
		review := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{Status: &review}); err != nil {
			log.Printf("[DeterministicReleaseDone] task=%s skipped: review transition failed: %v", detail.ID, err)
			return false
		}
	}
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{
		Status: &done,
	})
	if err != nil || updated == nil {
		log.Printf("[DeterministicReleaseDone] task=%s skipped: done transition failed: %v", detail.ID, err)
		return false
	}
	_ = s.PostTaskCompletionMessage(ctx, updated)
	return true
}
