package server

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/task"
)

func TestTaskLaunchPolicy(t *testing.T) {
	stall := func(id string, number int) *task.TaskAttempt {
		code := 124
		return &task.TaskAttempt{ID: id, AttemptNumber: number, Status: task.AttemptStatusFailed, ExitCode: &code, ErrorMessage: task.ProgressStalledMessage}
	}
	checks := []struct {
		name string
		run  func(*testing.T)
	}{
		{"typed revision classification", func(t *testing.T) {
			for _, tc := range []struct {
				name, revision string
				want           bool
			}{
				{"read only scope", readOnlyLaunchScope + "review", true},
				{"verification intent", task.VerificationIntentMarker + `{}`, true},
				{"inspection intent", task.LiveInspectionMarker + `{}`, true},
				{"release intent", task.NativeReleaseIntentMarker + `{}`, true},
				{"quoted marker", "Continue then quote: " + task.VerificationIntentMarker + `{}`, false},
				{"ordinary revision", "Fix the failing check", false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := isTypedSystemLaunchRevision(tc.revision); got != tc.want {
						t.Fatalf("got %v, want %v", got, tc.want)
					}
				})
			}
		}},
		{"publication authority", func(t *testing.T) {
			for _, tc := range []struct {
				typed          bool
				revision, want string
			}{{false, "restriction", ""}, {true, "system scope", "system scope"}} {
				got := publicationAuthorityFor(tc.typed, tc.revision)
				if got == nil || *got != tc.want {
					t.Fatalf("authority=%v, want %q", got, tc.want)
				}
			}
		}},
		{"earlier time", func(t *testing.T) {
			a, b := time.Unix(10, 0), time.Unix(20, 0)
			for _, tc := range []struct{ a, b, want time.Time }{{a, b, a}, {b, a, a}, {a, a, a}} {
				if got := earlierTime(tc.a, tc.b); !got.Equal(tc.want) {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		}},
		{"bounded continuation", func(t *testing.T) {
			short := boundContinuationRevision("scope", "feedback")
			if short != continuationBindingHeader+"scope"+continuationFeedbackLabel+"feedback" {
				t.Fatalf("short revision changed: %q", short)
			}
			long := boundContinuationRevision(strings.Repeat("界", task.MaxTaskFeedbackRunes), strings.Repeat("🙂", task.MaxTaskFeedbackRunes))
			if n := utf8.RuneCountInString(long); n > task.MaxTaskFeedbackRunes {
				t.Fatalf("revision has %d runes", n)
			}
			if !strings.HasPrefix(long, continuationBindingHeader) || !strings.Contains(long, continuationFeedbackLabel) || !strings.Contains(long, "…") {
				t.Fatalf("truncated revision lost structure: %q", long)
			}
		}},
		{"stall-like attempt", func(t *testing.T) {
			code := 124
			for _, tc := range []struct {
				name    string
				attempt *task.TaskAttempt
				want    bool
			}{
				{"nil", nil, false},
				{"watchdog stall", stall("stall", 1), true},
				{"adaptive timeout", &task.TaskAttempt{ExitCode: &code, ErrorMessage: "Execution timed out after adaptive timeout (25m)"}, true},
				{"wrong exit", &task.TaskAttempt{ExitCode: policyTestIntPtr(1), Status: task.AttemptStatusFailed, ErrorMessage: task.ProgressStalledMessage}, false},
				{"cancel requested", func() *task.TaskAttempt { a := stall("cancel", 1); a.CancelRequested = true; return a }(), false},
				{"canceled timestamp", func() *task.TaskAttempt { a := stall("canceled", 1); now := time.Now(); a.CanceledAt = &now; return a }(), false},
				{"ordinary failure", &task.TaskAttempt{ExitCode: &code, Status: task.AttemptStatusFailed, ErrorMessage: "build failed"}, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := stallLikeAttempt(tc.attempt); got != tc.want {
						t.Fatalf("got %v, want %v", got, tc.want)
					}
				})
			}
		}},
		{"stall resume backoff", func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				attempts []*task.TaskAttempt
				want     time.Duration
			}{
				{"nil detail", nil, 0},
				{"one stall", []*task.TaskAttempt{stall("a1", 1)}, 0},
				{"two stalls", []*task.TaskAttempt{stall("a1", 1), stall("a2", 2)}, 10 * time.Minute},
				{"three stalls", []*task.TaskAttempt{stall("a1", 1), stall("a2", 2), stall("a3", 3)}, 15 * time.Minute},
				{"ordinary latest resets", []*task.TaskAttempt{stall("a1", 1), {ID: "a2", AttemptNumber: 2, Status: task.AttemptStatusFailed, ExitCode: policyTestIntPtr(1)}}, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var detail *task.TaskDetailResponse
					if tc.attempts != nil {
						detail = &task.TaskDetailResponse{Attempts: tc.attempts, LatestAttempt: tc.attempts[len(tc.attempts)-1]}
					}
					if got := stallResumeBackoff(detail); got != tc.want {
						t.Fatalf("got %s, want %s", got, tc.want)
					}
				})
			}
		}},
		{"concurrent response classification", func(t *testing.T) {
			for _, tc := range []struct {
				code, reason string
				want         bool
			}{
				{taskLaunchBusyCode, "", true}, {taskExecutionActiveCode, "", true},
				{"", task.ConcurrentTaskLaunchError, true}, {"", task.ActiveAttemptLaunchError, true},
				{"", taskSessionStartingLaunchError, true}, {"", taskActiveExecutionLaunchError, true}, {"", "other", false},
			} {
				if got := isConcurrentTaskLaunchResponse(tc.code, tc.reason); got != tc.want {
					t.Errorf("(%q,%q)=%v, want %v", tc.code, tc.reason, got, tc.want)
				}
			}
		}},
		{"ambiguous failure classification", func(t *testing.T) {
			for _, tc := range []struct {
				reason string
				want   bool
			}{{task.TaskAuthorizationRecordLaunchError, true}, {task.UnconfirmedExecutionLaunchError, true}, {"ordinary failure", false}} {
				if got := isAmbiguousTaskLaunchFailure(tc.reason); got != tc.want {
					t.Errorf("%q=%v, want %v", tc.reason, got, tc.want)
				}
			}
		}},
		{"unconfirmed response", func(t *testing.T) {
			state, reason := unconfirmedTaskLaunchResponse()
			if state != "queued" || reason != unconfirmedLaunchResponseReason {
				t.Fatalf("got (%q,%q)", state, reason)
			}
		}},
		{"unconfirmed retry delay", func(t *testing.T) {
			for _, tc := range []struct {
				checks int
				want   time.Duration
			}{{0, 5 * time.Second}, {1, 5 * time.Second}, {2, 10 * time.Second}, {3, 20 * time.Second}, {1000, maxUnconfirmedLaunchRetryDelay}} {
				if got := unconfirmedTaskLaunchRetryDelay(tc.checks); got != tc.want {
					t.Errorf("checks=%d got %s, want %s", tc.checks, got, tc.want)
				}
			}
		}},
		{"retryable problem classification", func(t *testing.T) {
			for _, code := range []string{"execution_storage", taskLaunchStorageUnavailableCode, "provider_capacity", "provider_unavailable", "provider_vision_unsupported", "repository_preparing", "project_concurrency_busy"} {
				if !isRetryableTaskLaunchProblem(code) {
					t.Errorf("%q should retry", code)
				}
			}
			for _, code := range []string{"", "task_launch_conflict", "unknown"} {
				if isRetryableTaskLaunchProblem(code) {
					t.Errorf("%q should not retry", code)
				}
			}
		}},
		{"normalized retry reason", func(t *testing.T) {
			for _, code := range []string{"execution_storage", taskLaunchStorageUnavailableCode} {
				if got := normalizedTaskLaunchRetryReason(code, "detail"); got != taskLaunchStorageUnavailableText {
					t.Errorf("%q normalized to %q", code, got)
				}
			}
			if got := normalizedTaskLaunchRetryReason("provider_capacity", "capacity detail"); got != "capacity detail" {
				t.Fatalf("reason=%q", got)
			}
		}},
		{"queued preparation stop", func(t *testing.T) {
			state, reason, ok := queuedLaunchPreparationStop("inspection_snapshot_unavailable")
			if !ok || state != "stopped" || reason != task.InspectionSnapshotPreparationError {
				t.Fatalf("got (%q,%q,%v)", state, reason, ok)
			}
			if state, reason, ok = queuedLaunchPreparationStop("other"); ok || state != "" || reason != "" {
				t.Fatalf("unexpected mapping (%q,%q,%v)", state, reason, ok)
			}
		}},
		{"suppressed stopped reason", func(t *testing.T) {
			for _, reason := range []string{
				"",
				task.StrandedBlockedLaunchError,
				"Execution attempt is no longer active (orphan launch reconciled).",
				"Recorded execution is terminal; launch reconciled.",
				"This request already has a recorded execution.",
			} {
				if !isSuppressedStoppedLaunchReason(reason) {
					t.Errorf("%q should be suppressed", reason)
				}
			}
			for _, reason := range []string{"provider is temporarily unavailable", "The task failed to compile", "authorization failure", "unexpected error mentioning reconciled"} {
				if isSuppressedStoppedLaunchReason(reason) {
					t.Errorf("%q should be visible", reason)
				}
			}
		}},
	}
	for _, check := range checks {
		t.Run(check.name, check.run)
	}
}

func policyTestIntPtr(value int) *int { return &value }
