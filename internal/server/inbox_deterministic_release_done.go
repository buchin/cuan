package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/task"
)

type deploymentReceiptPayload struct {
	Health     string `json:"health"`
	Status     string `json:"status"`
	ReleaseSHA string `json:"release_sha"`
	CommitSHA  string `json:"commit_sha"`
}

func parseHealthyDeploymentReceiptActivity(act *task.TaskActivity) (string, bool) {
	if act == nil || act.ActivityType != "deployment_verified" || act.Author != "cuan-deploy" {
		return "", false
	}
	var payload deploymentReceiptPayload
	if err := json.Unmarshal([]byte(act.Message), &payload); err != nil {
		return "", false
	}
	if !strings.EqualFold(payload.Health, "healthy") && !strings.EqualFold(payload.Status, "success") {
		return "", false
	}
	sha := strings.TrimSpace(payload.ReleaseSHA)
	if sha == "" {
		sha = strings.TrimSpace(payload.CommitSHA)
	}
	return sha, true
}

// latestHealthyDeploymentReceipt returns the most recent verified healthy
// deployment receipt recorded for the task (regardless of which attempt ran it).
func latestHealthyDeploymentReceipt(detail *task.TaskDetailResponse) (releaseSHA string, verifiedAt time.Time, ok bool) {
	if detail == nil {
		return "", time.Time{}, false
	}
	var best *task.TaskActivity
	for _, act := range detail.Activities {
		sha, healthy := parseHealthyDeploymentReceiptActivity(act)
		if !healthy {
			continue
		}
		if best == nil || act.CreatedAt.After(best.CreatedAt) || (act.CreatedAt.Equal(best.CreatedAt) && act.ID > best.ID) {
			best = act
			releaseSHA = sha
			verifiedAt = act.CreatedAt
		}
	}
	if best == nil {
		return "", time.Time{}, false
	}
	return releaseSHA, verifiedAt, true
}

// tryDeterministicNativeReleaseCompletion closes a task straight to done when
// independent source review already approved the implementation, native_release
// succeeded with a verified healthy deployment receipt, and no acceptance gap
// remains. This avoids a redundant coordinator LLM evaluation call (~19s) on
// clean releases while keeping every safety gate intact.
func healthyNativeDeployReceipt(detail *task.TaskDetailResponse, attemptID string) (string, bool) {
	if detail == nil || attemptID == "" {
		return "", false
	}
	for _, act := range detail.Activities {
		if act == nil || act.AttemptID == nil || *act.AttemptID != attemptID {
			continue
		}
		if sha, healthy := parseHealthyDeploymentReceiptActivity(act); healthy {
			return sha, true
		}
	}
	return "", false
}

func hasHealthyNativeDeployReceipt(detail *task.TaskDetailResponse, attemptID string) bool {
	_, ok := healthyNativeDeployReceipt(detail, attemptID)
	return ok
}

// canClosePublicationDoDFromNativeRelease reports whether the only remaining
// incomplete DoD items are publication/live-health checks already satisfied by
// the native release receipt, on a commit that touches no UI, migration, deploy,
// or HTTP route/handler surface.
func (s *Server) canClosePublicationDoDFromNativeRelease(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s.projectSvc == nil || detail == nil || detail.ProjectID == "" || detail.CommitSHA == "" {
		return false
	}
	if !allIncompleteDoDArePublicationOrHealth(detail.DoDChecklist) {
		return false
	}
	files, err := s.projectSvc.ChangedFilesForCommit(ctx, detail.ProjectID, detail.CommitSHA)
	if err != nil {
		return false
	}
	return isNonRuntimeChangedFiles(files) || !requiresPostDeployLiveInspectionFiles(files)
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
	hasSourceApproval := !task.RequiresVerify(detail.RequiredStages)
	if !hasSourceApproval {
		for _, act := range detail.Activities {
			if act != nil && act.ActivityType == "native_source_review_approved" {
				hasSourceApproval = true
				break
			}
		}
	}
	deploySHA, hasHealthyDeploy := healthyNativeDeployReceipt(detail, detail.LatestAttempt.ID)

	evalDetail := detail
	var updatedChecklist *[]task.DoDItem
	if !allDoDItemsCompleted(detail.DoDChecklist) {
		if hasSourceApproval && hasHealthyDeploy && s.canClosePublicationDoDFromNativeRelease(ctx, detail) {
			evidence := "Verified by native release delivery & healthy deployment receipt (attempt " + detail.LatestAttempt.ID + ")."
			if deploySHA != "" {
				evidence = "Verified by native release delivery & healthy deployment receipt (" + deploySHA + ", attempt " + detail.LatestAttempt.ID + ")."
			}
			closed := make([]task.DoDItem, len(detail.DoDChecklist))
			copy(closed, detail.DoDChecklist)
			for i := range closed {
				if !closed[i].Completed {
					closed[i].Completed = true
					if strings.TrimSpace(closed[i].Evidence) == "" {
						closed[i].Evidence = evidence
					}
				}
			}
			cloned := *detail
			cloned.Task = detail.Task
			cloned.DoDChecklist = closed
			evalDetail = &cloned
			updatedChecklist = &closed
		} else {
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
	}
	gaps := s.executionAcceptanceGaps(ctx, evalDetail)
	if len(gaps) > 0 {
		log.Printf("[DeterministicReleaseDone] task=%s skipped: %d acceptance gap(s): %v", detail.ID, len(gaps), gaps)
		return false
	}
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
	req := task.UpdateTaskRequest{Status: &done}
	if updatedChecklist != nil {
		req.DoDChecklist = updatedChecklist
	}
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", req)
	if err != nil || updated == nil {
		log.Printf("[DeterministicReleaseDone] task=%s skipped: done transition failed: %v", detail.ID, err)
		return false
	}
	_ = s.PostTaskCompletionMessage(ctx, updated)
	return true
}
