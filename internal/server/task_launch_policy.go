package server

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/task"
)

// Tool-free review and typed approval paths can observe a handoff write error.
// Ordinary chat turns cannot be replayed after a launch write fails.
const readOnlyLaunchScope = "Scope: read-only repository. Do not push. Do not deploy.\n"

func isTypedSystemLaunchRevision(revision string) bool {
	// Only an anchored marker makes a launch typed. A marker quoted later in
	// execution prose (basis continuations, recovery context) is content, and
	// treating it as typed would strip the launch of the task scope and make
	// every intent parser reject it forever.
	return strings.HasPrefix(revision, readOnlyLaunchScope) ||
		task.HasAnchoredIntent(revision, task.VerificationIntentMarker) ||
		task.HasAnchoredIntent(revision, task.LiveInspectionMarker) ||
		task.HasAnchoredIntent(revision, task.NativeReleaseIntentMarker)
}

// publicationAuthorityFor records which text may restrict publication for a
// new launch. Revision is execution feedback: coordinator corrections, reviewer
// prose and owner-turn continuations are all generated copy, so they must never
// become an owner push/deploy ban. Only a typed system envelope carries its own
// scope. Everything else is governed by the task's approved scope alone, which
// is why the returned authority is explicit (never nil) and empty.
func publicationAuthorityFor(typed bool, revision string) *string {
	authority := ""
	if typed {
		authority = revision
	}
	return &authority
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

const (
	continuationBindingHeader = "Binding approved continuation:\n"
	continuationFeedbackLabel = "\n\nAutomatic correction feedback:\n"
)

// boundContinuationRevision composes the approved scope and this turn's
// correction feedback inside the launch store limit.
func boundContinuationRevision(basis, feedback string) string {
	limit := task.MaxTaskFeedbackRunes
	room := limit - utf8.RuneCountInString(continuationBindingHeader) - utf8.RuneCountInString(continuationFeedbackLabel)
	if room <= 0 {
		return continuationBindingHeader + continuationFeedbackLabel
	}
	basisRunes, feedbackRunes := []rune(basis), []rune(feedback)
	if len(basisRunes)+len(feedbackRunes) <= room {
		return continuationBindingHeader + basis + continuationFeedbackLabel + feedback
	}
	room -= 2
	feedbackKeep := min(len(feedbackRunes), room/2)
	basisKeep := room - feedbackKeep
	if basisKeep > len(basisRunes) {
		basisKeep = len(basisRunes)
		feedbackKeep = room - basisKeep
	}
	parts := continuationBindingHeader + string(basisRunes[:basisKeep])
	if basisKeep < len(basisRunes) {
		parts += "…"
	}
	parts += continuationFeedbackLabel + string(feedbackRunes[:feedbackKeep])
	if feedbackKeep < len(feedbackRunes) {
		parts += "…"
	}
	return parts
}

func stallLikeAttempt(a *task.TaskAttempt) bool {
	if a == nil || a.CancelRequested || a.CanceledAt != nil || a.ExitCode == nil || *a.ExitCode != 124 {
		return false
	}
	return task.ProgressStalledAttempt(a) ||
		strings.HasPrefix(a.ErrorMessage, "Execution timed out after adaptive timeout")
}

func stallResumeBackoff(d *task.TaskDetailResponse) time.Duration {
	if d == nil || !stallLikeAttempt(d.LatestAttempt) {
		return 0
	}
	attempts := make([]*task.TaskAttempt, 0, len(d.Attempts)+1)
	seen := map[string]bool{}
	for _, a := range d.Attempts {
		if a == nil {
			continue
		}
		if a.ID != "" {
			if seen[a.ID] {
				continue
			}
			seen[a.ID] = true
		}
		attempts = append(attempts, a)
	}
	if d.LatestAttempt.ID == "" || !seen[d.LatestAttempt.ID] {
		attempts = append(attempts, d.LatestAttempt)
	}
	sort.SliceStable(attempts, func(i, j int) bool {
		if attempts[i].AttemptNumber != attempts[j].AttemptNumber {
			return attempts[i].AttemptNumber > attempts[j].AttemptNumber
		}
		return attempts[i].CreatedAt.After(attempts[j].CreatedAt)
	})
	count := 0
	for _, a := range attempts {
		if !stallLikeAttempt(a) {
			break
		}
		count++
	}
	switch {
	case count <= 1:
		return 0
	case count == 2:
		return 10 * time.Minute
	default:
		return 15 * time.Minute
	}
}

const (
	taskLaunchBusyCode               = "task_launch_busy"
	taskExecutionActiveCode          = "task_execution_active"
	taskLaunchStorageUnavailableCode = "task_launch_storage"
	taskLaunchStorageUnavailableText = "Task launch storage is temporarily unavailable. No execution was started."
	taskSessionStartingLaunchError   = task.SessionStartingLaunchError
	taskActiveExecutionLaunchError   = "This work still has an active process. No replacement was started."
	unconfirmedLaunchResponseReason  = "Execution confirmation is temporarily unavailable; the saved request is being checked again."
	baseUnconfirmedLaunchRetryDelay  = 5 * time.Second
	maxUnconfirmedLaunchRetryDelay   = 5 * time.Minute
)

func isConcurrentTaskLaunchResponse(code, reason string) bool {
	if code == taskLaunchBusyCode || code == taskExecutionActiveCode {
		return true
	}
	return reason == task.ConcurrentTaskLaunchError || reason == task.ActiveAttemptLaunchError || reason == taskSessionStartingLaunchError || reason == taskActiveExecutionLaunchError
}

func isAmbiguousTaskLaunchFailure(reason string) bool {
	return task.UnstartedLaunchRecoveryKind(task.TaskLaunch{SafeError: reason}) == task.AmbiguousLaunchAdmissionRecoveryKind
}

func unconfirmedTaskLaunchResponse() (string, string) {
	return "queued", unconfirmedLaunchResponseReason
}

func unconfirmedTaskLaunchRetryDelay(checks int) time.Duration {
	delay := baseUnconfirmedLaunchRetryDelay
	for retry := 1; retry < checks && delay < maxUnconfirmedLaunchRetryDelay; retry++ {
		delay *= 2
		if delay > maxUnconfirmedLaunchRetryDelay {
			return maxUnconfirmedLaunchRetryDelay
		}
	}
	return delay
}

func isRetryableTaskLaunchProblem(code string) bool {
	switch code {
	case "execution_storage", taskLaunchStorageUnavailableCode, "provider_capacity", "provider_unavailable", "provider_vision_unsupported", "repository_preparing", "project_concurrency_busy":
		return true
	default:
		return false
	}
}

func normalizedTaskLaunchRetryReason(code, reason string) string {
	if code == "execution_storage" || code == taskLaunchStorageUnavailableCode {
		return taskLaunchStorageUnavailableText
	}
	return reason
}

func queuedLaunchPreparationStop(code string) (state, reason string, ok bool) {
	if code == "inspection_snapshot_unavailable" {
		return "stopped", task.InspectionSnapshotPreparationError, true
	}
	return "", "", false
}

func isSuppressedStoppedLaunchReason(safeError string) bool {
	errLower := strings.ToLower(safeError)
	if errLower == "" {
		return true
	}
	for _, needle := range []string{
		"orphan launch",
		"launch stranded on a blocked task",
		"reconciled",
		"terminal status",
		"release activation",
		"completed release",
		"recorded execution",
		"authorization",
	} {
		if strings.Contains(errLower, needle) {
			return true
		}
	}
	return false
}
