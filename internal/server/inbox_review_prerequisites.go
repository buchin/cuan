package server

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/task"
)

const inboxPrerequisiteReviewPolicy = "Native prerequisite review: v1"

const inboxProjectCheckFailurePolicy = "Native project check correction: v2"

// Keep the failure tail rather than successful setup chatter. Full output stays
// in the native record and is available through the bound task tools.
func nativeCheckDiagnostic(summary string) string {
	const limit = 2400
	if len(summary) <= limit {
		return summary
	}
	lines := strings.SplitN(summary, "\n", 2)
	tail := summary
	if len(tail) > 1800 {
		tail = tail[len(tail)-1800:]
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
	}
	return truncateProjectText(lines[0], 200) + "\n[Earlier output retained in runner_verification; showing failure tail]\n" + tail
}

// Only a native, current developer completion can establish a source-test gap.
// Inspection failures retain their separate read-only recovery boundaries.
func failedRunnerCheckSummary(d *task.TaskDetailResponse) string {
	a := d.LatestAttempt
	for _, e := range d.Activities {
		if e == nil || e.ID != "verification:"+a.ID || e.TaskID != d.ID || e.AttemptID == nil || *e.AttemptID != a.ID || e.Author != a.RunnerID || e.ActivityType != task.ActivityTypeRunnerVerification || e.CreatedAt.Before(*a.FinishedAt) {
			continue
		}
		var record task.RunnerVerificationRecord
		if json.Unmarshal([]byte(e.Message), &record) == nil && strings.HasPrefix(record.Summary, "Project verification:") && !task.PassingProjectCheckSummary(record.Summary) {
			return record.Summary
		}
	}
	return ""
}

func nativeProjectCheckFailure(d *task.TaskDetailResponse) string {
	if d == nil || d.LatestAttempt == nil || d.ExecutionCategory != task.ExecutionCategoryCode || d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" {
		return ""
	}
	a := d.LatestAttempt
	if a.Status != task.AttemptStatusFailed || a.ErrorMessage != "Project verification failed" || a.ExitCode == nil || *a.ExitCode != 0 || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.RunnerID == "" || inboxReportEvidence(d).Provenance != "current_attempt_report" {
		return ""
	}
	return failedRunnerCheckSummary(d)
}

func attemptResultCommit(d *task.TaskDetailResponse, attempt *task.TaskAttempt) string {
	if d == nil || attempt == nil || attempt.RunnerID == "" {
		return ""
	}
	for _, e := range d.Activities {
		if e == nil || e.ID != "verification:"+attempt.ID || e.TaskID != d.ID || e.AttemptID == nil || *e.AttemptID != attempt.ID || e.Author != attempt.RunnerID || e.ActivityType != task.ActivityTypeRunnerVerification {
			continue
		}
		var record task.RunnerVerificationRecord
		if json.Unmarshal([]byte(e.Message), &record) == nil && record.Changes != nil && releaseObjectID.MatchString(record.Changes.ResultCommit) {
			return record.Changes.ResultCommit
		}
	}
	return ""
}

// repeatedUnchangedNativeCheckFailure detects when two consecutive finished
// developer attempts failed native project verification on the exact same
// commit SHA. Re-running the developer agent blindly loops forever on
// pre-existing baseline failures outside task scope.
func repeatedUnchangedNativeCheckFailure(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || len(d.Attempts) < 2 {
		return false
	}
	var prev *task.TaskAttempt
	for _, a := range d.Attempts {
		if a == nil || a.ID == d.LatestAttempt.ID || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil {
			continue
		}
		if prev == nil || a.AttemptNumber > prev.AttemptNumber {
			prev = a
		}
	}
	if prev == nil || prev.Status != task.AttemptStatusFailed || prev.ErrorMessage != "Project verification failed" || prev.RunnerID == "" {
		return false
	}
	latestCommit := attemptResultCommit(d, d.LatestAttempt)
	prevCommit := attemptResultCommit(d, prev)
	return latestCommit != "" && prevCommit != "" && latestCommit == prevCommit
}

func nativeInspectionCheckFailure(d *task.TaskDetailResponse) string {
	if d == nil || d.LatestAttempt == nil || d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" {
		return ""
	}
	a := d.LatestAttempt
	if a.Status != task.AttemptStatusFailed || a.ErrorMessage != "Live result inspection project checks did not pass" || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.RunnerID == "" {
		return ""
	}
	return failedRunnerCheckSummary(d)
}

// A completed worker report cannot override failed native checks. Restrict this
// classification to this exact runner completion; prose and historical reports
// cannot manufacture either a failure or another continuation.
//
// The review contract refuses "source pass with a non-pass decision" unless the
// remaining work is publication, because a passed source normally means the work
// is done. A failed native project check is the one legitimate exception: the
// source really was verified, and the checks really did fail, so revise/blocked
// is the honest verdict. The model emits exactly that and the transport then
// rejects it, which produced three consecutive
// "source pass with unfinished outcome requires publication classification"
// failures for task msg_c7809d93 and left real work blocked on a format rule
// rather than on evidence. Reclassify the source verdict here, before validation,
// so a correct review is not discarded for a shape this pipeline knows is valid.
func normalizeNativeCheckSourceVerdict(d *task.TaskDetailResponse, decision inboxReviewEvaluation) inboxReviewEvaluation {
	projectFailure := nativeProjectCheckFailure(d) != ""
	inspectionFailure := nativeInspectionCheckFailure(d) != ""
	if !projectFailure && !inspectionFailure {
		return decision
	}
	if decision.SourceReview != "pass" || decision.Decision == "pass" {
		return decision
	}
	if strings.TrimSpace(decision.RemainingWork) == "publication" {
		return decision
	}
	// The source was verified but its checks failed; the remaining work is that
	// failure, not publication. Record the honest source state and let the
	// existing feasibility gates decide what happens next.
	decision.SourceReview = "not_checked"
	if strings.TrimSpace(decision.RemainingWork) == "" {
		if inspectionFailure && !projectFailure {
			decision.RemainingWork = "verification"
		} else {
			decision.RemainingWork = "implementation"
		}
	}
	return decision
}

func nativePHPPrerequisiteFailure(d *task.TaskDetailResponse) string {
	if d == nil || d.LatestAttempt == nil || d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" {
		return ""
	}
	a := d.LatestAttempt
	if a.Status != task.AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.RunnerID == "" {
		return ""
	}
	diagnostic := a.ErrorMessage
	if diagnostic != "Registered PHPUnit target or runtime is unavailable outside the private workspace" && !strings.HasPrefix(diagnostic, "Registered PHPUnit target ") && !strings.HasPrefix(diagnostic, "Registered PHPUnit runtime ") && !strings.HasPrefix(diagnostic, "Registered PHPUnit checks cannot run ") {
		return ""
	}
	// Preflight failures stop before the worker writes a report and exit non-zero.
	if a.ExitCode == nil || *a.ExitCode != 0 {
		return diagnostic
	}
	if inboxReportEvidence(d).Provenance != "current_attempt_report" {
		return ""
	}
	for _, e := range d.Activities {
		if e == nil || e.ID != "verification:"+a.ID || e.TaskID != d.ID || e.AttemptID == nil || *e.AttemptID != a.ID || e.Author != a.RunnerID || e.ActivityType != task.ActivityTypeRunnerVerification || e.CreatedAt.Before(*a.FinishedAt) {
			continue
		}
		var record task.RunnerVerificationRecord
		if json.Unmarshal([]byte(e.Message), &record) == nil && !task.PassingProjectCheckSummary(record.Summary) {
			return diagnostic
		}
	}
	return ""
}

func requireNativePrerequisiteReview(d *task.TaskDetailResponse, decision inboxReviewEvaluation) inboxReviewEvaluation {
	diagnostic := nativePHPPrerequisiteFailure(d)
	if decision.Decision != "pass" || diagnostic == "" {
		return decision
	}
	if strings.Contains(strings.ToLower(diagnostic), "project workspace is empty") {
		decision.Decision, decision.RequestedOutcome, decision.SourceReview = "blocked", "unfinished", "not_checked"
		decision.RemainingWork = "external"
		decision.Finding = "Workspace project kosong karena repository belum terhubung atau gagal diambil."
		decision.Explanation = "Task tidak dapat dilanjutkan sampai koneksi repository project diperbaiki di Cuan."
		decision.Revision = ""
		decision.ManagerAction = "wait"
		decision.ManagerReason = "Project workspace is empty; repository must be reconnected before retrying."
		return decision
	}
	decision.Decision, decision.RequestedOutcome, decision.SourceReview = "revise", "unfinished", "not_checked"
	decision.RemainingWork = "implementation"
	decision.Finding = "Pemeriksaan hasil belum berjalan karena prasyarat pengujian belum tersedia."
	decision.Explanation = "Hasil investigasi tersimpan. Cuan perlu menyiapkan prasyarat pengujian dan memeriksa hasilnya sebelum menyatakan selesai."
	decision.Revision = "Native PHPUnit prerequisites failed after the worker's final report. Preserve the original findings and scope. Reconcile the current private workspace, registered test targets and saved Composer lock before choosing preparation. The runner now prepares locked Composer dependencies without scripts/plugins for registered PHP checks; inspect its saved setup diagnostic first. If a registered target is absent from this source, report the exact source/configuration gap; never invent replacement tests, waive checks or change project settings merely to pass. Do not repeat the account investigation, login effects, publication or branch resets solely for missing test prerequisites. Run the registered checks with actual results and submit a factual handoff. Original acceptance and independent verification remain required. Native diagnostic: " + truncateProjectText(diagnostic, 1800)
	decision.ManagerAction = "replan"
	decision.ManagerReason = "Replace repeated repository synchronization with scoped preparation of the missing native test prerequisites."
	return decision
}
