package task

import (
	"strings"
	"time"
)

// FinalAgentReportState identifies the latest durable report for one execution.
// It is shared by harness lifecycle adapters and the runner, and is deliberately
// independent of process exit, publication, verification and task acceptance.
func (d *TaskDetailResponse) FinalAgentReportState(attemptID string) string {
	if d == nil || attemptID == "" || strings.TrimSpace(d.Summary) == "" || strings.TrimSpace(d.CompleteNote) == "" {
		return ""
	}
	for i := len(d.Activities) - 1; i >= 0; i-- {
		a := d.Activities[i]
		if a == nil || a.AttemptID == nil || *a.AttemptID != attemptID || a.ActivityType != "agent_report" {
			continue
		}
		switch a.NewStatus {
		case TaskStatusReview, TaskStatusDone, TaskStatusBlocked:
			return a.NewStatus
		default:
			return ""
		}
	}
	return ""
}

// LatestProgressReportAt returns when the latest durable report for one
// execution was filed as a progress checkpoint. It returns the zero time
// unless that newest report is a progress report bound to the attempt, so a
// stale checkpoint superseded by a final report never counts. Progress
// checkpoints deliberately do not require a summary/complete-note: they are
// intermediate evidence that work is saved, not a completion claim. The
// runner uses this timestamp to tell "agent ended its turn at the composer
// after checkpointing" apart from "agent is still working silently" when
// deciding how long output silence may run before the attempt is stopped
// and resumed from its saved progress.
func (d *TaskDetailResponse) LatestProgressReportAt(attemptID string) time.Time {
	if d == nil || attemptID == "" {
		return time.Time{}
	}
	for i := len(d.Activities) - 1; i >= 0; i-- {
		a := d.Activities[i]
		if a == nil || a.AttemptID == nil || *a.AttemptID != attemptID || a.ActivityType != "agent_report" {
			continue
		}
		if a.NewStatus == "progress" {
			return a.CreatedAt
		}
		return time.Time{}
	}
	return time.Time{}
}
