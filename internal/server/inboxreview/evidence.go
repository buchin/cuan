package inboxreview

import (
	"encoding/json"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// ReportedEvidence binds summary/verification evidence to the exact attempt
// that reported it, keeping historical snapshots distinct.
type ReportedEvidence struct {
	Summary, Verification                     string
	HistoricalSummary, HistoricalVerification string
	HistoricalReport, HistoricalAttemptID     string
	AttemptID, Provenance                     string
}

// ReportProvenancePolicy identifies the report provenance evaluation version.
const ReportProvenancePolicy = "Report provenance policy: v1"

// ReportEvidence resolves the provenance-bound summary and verification report
// for d. Task-level summary/evidence survive retries; only the latest attempt's
// own report binds evidence to it.
func ReportEvidence(d *task.TaskDetailResponse) ReportedEvidence {
	var out ReportedEvidence
	if d == nil || d.LatestAttempt == nil {
		return out
	}
	var latest, previous *task.TaskActivity
	historical := len(d.Attempts) > 1
	for _, a := range d.Activities {
		if a == nil || a.ActivityType != "agent_report" || a.AttemptID == nil || (a.TaskID != "" && a.TaskID != d.ID) {
			continue
		}
		if *a.AttemptID != d.LatestAttempt.ID {
			historical = true
			if previous == nil || a.CreatedAt.After(previous.CreatedAt) || (a.CreatedAt.Equal(previous.CreatedAt) && a.ID > previous.ID) {
				previous = a
			}
			continue
		}
		if latest == nil || a.CreatedAt.After(latest.CreatedAt) || (a.CreatedAt.Equal(latest.CreatedAt) && a.ID > latest.ID) {
			latest = a
		}
	}
	if previous != nil {
		out.HistoricalReport = previous.Message
		out.HistoricalAttemptID = *previous.AttemptID
	}
	if latest != nil {
		out.AttemptID = d.LatestAttempt.ID
		out.Provenance = "current_attempt_report"
		if latest.NewStatus == task.TaskStatusReview || latest.NewStatus == task.TaskStatusDone || latest.NewStatus == task.TaskStatusBlocked {
			out.Summary = d.Summary
			out.Verification = d.CompleteNote
			if strings.TrimSpace(out.Summary) == "" {
				out.Summary = latest.Message
			}
			if strings.TrimSpace(out.Verification) == "" {
				out.Verification = latest.Message
			}
		} else {
			out.Summary = latest.Message
			out.HistoricalSummary = d.Summary
			out.HistoricalVerification = d.CompleteNote
		}
		return out
	}
	if d.LatestAttempt.Status == task.AttemptStatusSucceeded {
		for _, a := range d.Activities {
			if a != nil && a.TaskID == d.ID && a.AttemptID != nil && *a.AttemptID == d.LatestAttempt.ID && a.ActivityType == task.ActivityRunnerFinalization && a.Author == d.LatestAttempt.RunnerID {
				var report task.FinalizationReport
				if json.Unmarshal([]byte(a.Message), &report) == nil && report.ManifestHash != "" {
					out.AttemptID = d.LatestAttempt.ID
					out.Provenance = "current_runner_finalization"
					out.Summary = report.Summary
					out.Verification = report.Verification
					out.HistoricalSummary = d.Summary
					out.HistoricalVerification = d.CompleteNote
					return out
				}
			}
		}
	}
	if d.LatestAttempt.Status == task.AttemptStatusSucceeded && !historical {
		out.Summary = d.Summary
		out.Verification = d.CompleteNote
		out.Provenance = "legacy_task_snapshot_unbound"
		return out
	}
	out.Provenance = "no_current_attempt_report"
	out.HistoricalSummary = d.Summary
	out.HistoricalVerification = d.CompleteNote
	return out
}

// ReviewNeedsProvenanceRepair reports whether the latest attempt lacks a
// current report while a historical attempt report exists.
func ReviewNeedsProvenanceRepair(d *task.TaskDetailResponse) bool {
	evidence := ReportEvidence(d)
	return evidence.Provenance == "no_current_attempt_report" && evidence.HistoricalAttemptID != ""
}
