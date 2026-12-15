package task

import (
	"fmt"
	"strings"
	"time"
)

func latestFinalAgentReport(d *TaskDetailResponse, attemptID string) (string, string) {
	if d == nil || attemptID == "" || strings.TrimSpace(d.Summary) == "" || strings.TrimSpace(d.CompleteNote) == "" {
		return "", ""
	}
	count := 0
	var latest *TaskActivity
	for _, a := range d.Activities {
		if a == nil || a.AttemptID == nil || *a.AttemptID != attemptID || a.ActivityType != "agent_report" {
			continue
		}
		count++
		latest = a
	}
	if latest == nil {
		return "", ""
	}
	switch latest.NewStatus {
	case TaskStatusReview, TaskStatusDone, TaskStatusBlocked:
		marker := fmt.Sprintf("%d|%s|%s|%s", count, latest.ID, latest.CreatedAt.UTC().Format(time.RFC3339Nano), latest.NewStatus)
		return latest.NewStatus, marker
	default:
		return "", ""
	}
}

// FinalAgentReportState identifies the latest durable report for one execution.
// It is shared by harness lifecycle adapters and the runner, and is deliberately
// independent of process exit, publication, verification and task acceptance.
func (d *TaskDetailResponse) FinalAgentReportState(attemptID string) string {
	state, _ := latestFinalAgentReport(d, attemptID)
	return state
}

// FinalAgentReportMarker returns an opaque identity for the latest durable
// final report on attemptID so a resumed or repair session can distinguish a
// freshly submitted report from one already recorded in an earlier session.
func (d *TaskDetailResponse) FinalAgentReportMarker(attemptID string) string {
	_, marker := latestFinalAgentReport(d, attemptID)
	return marker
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
