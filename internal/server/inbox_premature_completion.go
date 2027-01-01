package server

import (
	"context"
	"encoding/json"
	"log"

	"github.com/buchin/cuan/internal/task"
)

func currentUnfinishedInboxReview(detail *task.TaskDetailResponse) (*task.TaskActivity, bool) {
	if detail == nil || detail.LatestAttempt == nil || detail.SourceRoomID == "" {
		return nil, false
	}
	digest := inboxReviewEvidenceDigest(detail)
	var selected *task.TaskActivity
	var verdict inboxReviewEvaluation
	for _, activity := range detail.Activities {
		if activity == nil || activity.TaskID != detail.ID || activity.AttemptID == nil || *activity.AttemptID != detail.LatestAttempt.ID || activity.ActivityType != reviewAssessmentActivity || activity.Author != "coordinator" {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(activity.Message), &record) != nil || record.InstructionsHash != task.LaunchInstructionsHash(detail.Instructions) || record.EvidenceDigest != digest {
			continue
		}
		raw, _ := json.Marshal(record.Assessment)
		parsed, err := parseInboxReviewEvaluation(string(raw))
		if err != nil {
			continue
		}
		if selected == nil || activity.CreatedAt.After(selected.CreatedAt) || (activity.CreatedAt.Equal(selected.CreatedAt) && activity.ID > selected.ID) {
			selected, verdict = activity, parsed
		}
	}
	if selected == nil || (verdict.Decision == "pass" && verdict.RemainingWork == "none" && verdict.RequestedOutcome != "needs_input") {
		return nil, false
	}
	return selected, true
}

// Reopen only watchdog-closed Inbox tasks whose latest evidence still has an
// unfinished coordinator verdict. Owner or coordinator acceptance remains final.
func (s *Server) reopenWatchdogClosedInboxTasks(ctx context.Context) {
	if s.taskSvc == nil {
		return
	}
	done, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusDone})
	if err != nil {
		return
	}
	for _, item := range done {
		if item == nil || item.ID == "" || item.Status != task.TaskStatusDone || item.SourceRoomID == "" || item.LatestAttempt == nil {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil || detail == nil || detail.Status != task.TaskStatusDone || detail.LatestAttempt == nil {
			continue
		}
		verdictActivity, unfinished := currentUnfinishedInboxReview(detail)
		if !unfinished || s.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
			continue
		}
		var latestStatus *task.TaskActivity
		for _, activity := range detail.Activities {
			if activity == nil || activity.ActivityType != task.ActivityTypeStatusChange || (latestStatus != nil && (!activity.CreatedAt.After(latestStatus.CreatedAt) || (activity.CreatedAt.Equal(latestStatus.CreatedAt) && activity.ID <= latestStatus.ID))) {
				continue
			}
			latestStatus = activity
		}
		if latestStatus == nil || latestStatus.Author != "scrum_master" || latestStatus.NewStatus != task.TaskStatusDone || !latestStatus.CreatedAt.After(verdictActivity.CreatedAt) {
			continue
		}
		review := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{Status: &review, ExpectedUpdatedAt: &detail.UpdatedAt}); err != nil {
			log.Printf("[Inbox review recovery] Could not reopen task %s with an unfinished verdict: %v", detail.ID, err)
			continue
		}
		s.publishInbox(detail.SourceRoomID)
		if fresh, err := s.taskSvc.GetTaskDetail(ctx, detail.ID); err == nil && fresh != nil {
			s.queueInboxTaskReview(ctx, fresh)
		}
	}
}
