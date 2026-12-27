package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
)

// agy ends its own turn on a deadline and reports DEADLINE_EXCEEDED with partial
// output. Production treated that as a hard provider timeout and discarded the
// user's message even though Cuan's own context was still alive.
func TestProviderTurnDeadlineIsClassifiedAsRetryableCapacity(t *testing.T) {
	cases := []inboxAgyResult{
		{Status: "ERROR", Reason: "print_timeout", ShortError: "print timeout after 120s with turn in progress"},
		{Status: "ERROR", ShortError: "error: print timeout after 360s with the turn still in progress"},
		{Status: "DEADLINE_EXCEEDED"},
	}
	for _, result := range cases {
		if !providerTurnDeadlineExceeded(result, "") {
			t.Fatalf("provider deadline was not recognised: %+v", result)
		}
	}
}

// A genuine application error must stay a provider failure, not be retried as a
// capacity wait, so a broken reply does not loop through every account.
func TestProviderTurnDeadlineIgnoresUnrelatedFailures(t *testing.T) {
	for _, result := range []inboxAgyResult{
		{Status: "ERROR", ShortError: "invalid api key"},
		{Status: "ERROR", Reason: "bad_request"},
		{Status: "ERROR", ShortError: "model not found"},
	} {
		if providerTurnDeadlineExceeded(result, "") {
			t.Fatalf("unrelated failure was misread as a provider deadline: %+v", result)
		}
	}
}

// A generic timeout on a turn that may have done unseen work stays pinned:
// only a proven tool-free stage may trade its timeout for a capacity sentinel
// at the source. The direct BYOK inference path is tool-free by construction,
// so its generic error string is the one timeout-shaped failure the pool may
// re-ask elsewhere.
func TestRetryableProviderFailurePinsMutatingTimeouts(t *testing.T) {
	for _, failure := range []string{
		inboxProviderCapacityWait,
		inboxReviewProviderWaiting,
		"Provider timed out. Your message is saved, but the result is unknown. Refresh history. The request will not be rerun automatically.",
		"The reply could not be formatted in time. Your message is saved; no new task was started by this reply.",
	} {
		if isRetryableProviderFailure(failure) {
			t.Fatalf("%q must stay pinned, not replayed as a generic provider retry", failure)
		}
	}
	if !isRetryableProviderFailure("AI provider (OpenRouter) error: connection reset") {
		t.Fatal("a tool-free BYOK inference failure must be retryable on another brain")
	}
}

// A tool-free stage that exhausts only its own budget maps to the review
// sentinel only when the review arrived without attachments; a review that
// carried images (or any non-review stage) is a plain capacity wait.
func TestReadOnlyStageTimeoutSentinelKeysOnOriginalAttachments(t *testing.T) {
	if got := readOnlyStageTimeoutSentinel(true, 0); got != inboxReviewProviderWaiting {
		t.Fatalf("tool-free review without attachments = %q, want review waiting", got)
	}
	if got := readOnlyStageTimeoutSentinel(true, 2); got != inboxProviderCapacityWait {
		t.Fatalf("review with attachments stripped by the harness = %q, want capacity wait", got)
	}
	if got := readOnlyStageTimeoutSentinel(false, 0); got != inboxProviderCapacityWait {
		t.Fatalf("non-review tool-free stage = %q, want capacity wait", got)
	}
}

// A tool-free review stage whose provider reports its own deadline must come
// back as the review-waiting sentinel with retrySafe set, so the pool asks
// another brain. The same provider behaviour on a mutating turn stays pinned
// as the generic timeout with retrySafe unset.
func TestToolFreeStageTimeoutBecomesCapacitySentinel(t *testing.T) {
	home, workspace, bin := t.TempDir(), t.TempDir(), t.TempDir()
	script := "#!/bin/sh\necho 'error: print timeout after 45s' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "commandcode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := &Server{cfg: &config.Config{Environment: "staging"}}

	reviewCtx := context.WithValue(context.Background(), inboxTaskReviewKey{}, true)
	reviewSafe := false
	out, failure := s.executeInboxCLIWithSafety(reviewCtx, "Coordinator", "commandcode", "PRIVATE_REVIEW_CONTEXT", home, workspace, nil, &reviewSafe)
	if out != "" || failure != inboxReviewProviderWaiting {
		t.Fatalf("tool-free review timeout = (%q, %q), want the review-waiting sentinel", out, failure)
	}
	if !reviewSafe {
		t.Fatal("a tool-free review timeout must be proven replay-safe")
	}

	answerCtx := context.WithValue(context.Background(), inboxAnswerOnlyKey{}, true)
	answerSafe := false
	out, failure = s.executeInboxCLIWithSafety(answerCtx, "Coordinator", "commandcode", "PRIVATE_REVIEW_CONTEXT", home, workspace, nil, &answerSafe)
	if out != "" || !strings.HasPrefix(failure, "Provider timed out.") {
		t.Fatalf("mutating-turn timeout = (%q, %q), want the pinned provider timeout", out, failure)
	}
	if answerSafe {
		t.Fatal("a mutating-turn timeout must not be marked replay-safe")
	}
}

// A direct-recovery stage (the delegation/validation repair turn) that
// exhausts only its own stage budget while the turn context lives must come
// back as the capacity sentinel with retrySafe set, so the failover pool asks
// another brain. Production room 1e3e6943: the lifecycle pre-wrapped the
// recovery context with its own 120s deadline, so the stage's parent died
// with the stage — no sentinel was emitted, retrySafe stayed false, and the
// backup route was never used even though one was available. The lifecycle
// now passes the plain turn context and lets the stage budget be applied
// inside executeInboxCLIWithSafety; the contrast case pins why pre-wrapping
// a caller deadline on the parent pins the failure instead.
func TestDirectRecoveryStageTimeoutBecomesCapacitySentinel(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 8s sleep subprocess timeout test in short mode")
	}
	home, workspace, bin := t.TempDir(), t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nsleep 60\n"
	if err := os.WriteFile(filepath.Join(bin, "commandcode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "1s")
	s := &Server{cfg: &config.Config{Environment: "staging"}}

	// Fixed lifecycle shape: the direct keys ride on the turn context, and
	// the stage budget (1s + 5s grace) is applied inside the turn.
	recoveryCtx := context.WithValue(context.Background(), inboxCoordinatorDirectKey{}, true)
	recoveryCtx = context.WithValue(recoveryCtx, inboxSchemaRetryKey{}, true)
	recoverySafe := false
	out, failure := s.executeInboxCLIWithSafety(recoveryCtx, "Coordinator", "commandcode", "PRIVATE_RECOVERY_CONTEXT", home, workspace, nil, &recoverySafe)
	if out != "" || failure != inboxProviderCapacityWait {
		t.Fatalf("direct-recovery stage timeout = (%q, %q), want the capacity sentinel", out, failure)
	}
	if !recoverySafe {
		t.Fatal("a direct-recovery stage timeout must be proven replay-safe")
	}

	// Old lifecycle shape: a caller-side deadline as the stage parent makes
	// the stage timeout indistinguishable from turn death, so the failure
	// stays pinned and no other brain is asked.
	parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	preWrappedCtx := context.WithValue(parent, inboxCoordinatorDirectKey{}, true)
	preWrappedSafe := false
	out, failure = s.executeInboxCLIWithSafety(preWrappedCtx, "Coordinator", "commandcode", "PRIVATE_RECOVERY_CONTEXT", home, workspace, nil, &preWrappedSafe)
	if out != "" || !strings.HasPrefix(failure, "Provider timed out.") {
		t.Fatalf("pre-wrapped stage timeout = (%q, %q), want the pinned provider timeout", out, failure)
	}
	if preWrappedSafe {
		t.Fatal("a pre-wrapped stage timeout must not be marked replay-safe")
	}
}

// A limit refusal that shares its diagnostic with a timeout word ("You've hit
// your usage limit... request timed out") must classify as quota, not as a
// generic timeout. Production relaunched the same exhausted Codex brain every
// review tick because the timeout branch won, no cooldown was ever recorded,
// and the pool reported "non-retryable-class" with routes still available.
// A bare timeout with no limit phrase anywhere stays a timeout.
func TestQuotaWordingBeatsTimeoutWordingInProviderFailure(t *testing.T) {
	for _, raw := range []string{
		"Error: You've hit your usage limit. Please try again later. (request timed out after 3s)",
		"429 Too Many Requests: quota exceeded; upstream timeout",
		"insufficient credits for this request, please top up (timeout waiting for credits)",
	} {
		if msg := safeInboxProviderFailure(nil, raw); !isInboxQuotaFailure(msg) {
			t.Fatalf("limit refusal masked by timeout wording: %q -> %q", raw, msg)
		}
	}
	if msg := safeInboxProviderFailure(nil, "provider timeout: connection timed out"); !strings.HasPrefix(msg, "Provider timed out.") {
		t.Fatalf("a bare timeout must stay a timeout, got %q", msg)
	}
}

// A Codex snapshot turn is read-only by construction (read-only sandbox, shell
// disabled) even when it carries delivered images, so it must keep its replay
// proof. Omitting it made every image-carrying Codex review retrySafe=false
// and the pool skipped failover entirely.
func TestInboxReadOnlyAttemptIncludesCodexSnapshotTurn(t *testing.T) {
	if !inboxReadOnlyAttempt(false, false, false, true) {
		t.Fatal("a Codex snapshot turn must be a read-only attempt")
	}
	if inboxReadOnlyAttempt(false, false, false, false) {
		t.Fatal("a mutating turn must not be a read-only attempt")
	}
}

// A quota-classified diagnostic on a tool-free stage must fall through to the
// quota classification (which records the cooldown in the pool) instead of
// being anonymised into the capacity sentinel, which records nothing and
// leaves the exhausted route first in line for the next tick.
func TestInboxReadOnlyTimeoutFailureClassifiesQuotaBeforeSentinel(t *testing.T) {
	failure, ok := inboxReadOnlyTimeoutFailure(true, true, false, false, "error: print timeout after 45s", false, 0)
	if !ok || failure != inboxProviderCapacityWait {
		t.Fatalf("tool-free timeout = (%q, %t), want the capacity sentinel", failure, ok)
	}
	failure, ok = inboxReadOnlyTimeoutFailure(true, true, false, false, "You've hit your usage limit (request timed out)", false, 0)
	if ok || failure != "" {
		t.Fatalf("quota diagnostic = (%q, %t), want fall-through to quota classification", failure, ok)
	}
	if _, ok := inboxReadOnlyTimeoutFailure(false, true, false, false, "error: print timeout after 45s", false, 0); ok {
		t.Fatal("a mutating turn timeout must stay pinned, not become a sentinel")
	}
	failure, ok = inboxReadOnlyTimeoutFailure(true, true, false, true, "", true, 0)
	if !ok || failure != inboxReviewProviderWaiting {
		t.Fatalf("stage-deadline tool-free review = (%q, %t), want the review-waiting sentinel", failure, ok)
	}
	for _, diagnostic := range []string{"Checking provider quota", "request ID job-429-210"} {
		failure, ok = inboxReadOnlyTimeoutFailure(true, true, false, true, diagnostic, false, 0)
		if !ok || failure != inboxProviderCapacityWait {
			t.Errorf("stage deadline with incidental diagnostic %q = (%q, %t), want capacity wait", diagnostic, failure, ok)
		}
	}
	for _, diagnostic := range []string{"You've hit your usage limit", "provider status code 429", "RESOURCE_EXHAUSTED"} {
		failure, ok = inboxReadOnlyTimeoutFailure(true, true, false, true, diagnostic, false, 0)
		if ok || failure != "" {
			t.Errorf("stage deadline with explicit refusal %q = (%q, %t), want quota classification", diagnostic, failure, ok)
		}
	}
}

// End to end through the CLI harness: a review whose provider exits fast with
// a limit phrase plus a timeout word surfaces as the quota failure with
// retrySafe set, so the pool cools the route down and fails over in the same
// turn instead of stranding the review on a generic timeout.
func TestToolFreeReviewQuotaTimeoutSurfacesAsQuotaFailure(t *testing.T) {
	home, workspace, bin := t.TempDir(), t.TempDir(), t.TempDir()
	script := "#!/bin/sh\necho \"Error: You've hit your usage limit. Please try again later. (request timed out after 3s)\" >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "commandcode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := &Server{cfg: &config.Config{Environment: "staging"}}

	image := filepath.Join(t.TempDir(), "delivered.png")
	if err := os.WriteFile(image, []byte("fixture-image"), 0600); err != nil {
		t.Fatal(err)
	}
	reviewCtx := context.WithValue(context.Background(), inboxTaskReviewKey{}, true)
	reviewSafe := false
	out, failure := s.executeInboxCLIWithSafety(reviewCtx, "Coordinator", "commandcode", "PRIVATE_REVIEW_CONTEXT", home, workspace, nil, &reviewSafe, image)
	if out != "" || !isInboxQuotaFailure(failure) {
		t.Fatalf("limit-plus-timeout review = (%q, %q), want the quota failure so the pool cools down and fails over", out, failure)
	}
	if !reviewSafe {
		t.Fatal("a refused review turn must be proven replay-safe for failover")
	}
}

// The capacity sentinel is a routing signal. It must never reach the owner as
// the visible failure text.
func TestCapacityWaitSentinelIsNeverUserFacing(t *testing.T) {
	if !strings.HasPrefix(inboxProviderCapacityWait, "\x00") {
		t.Fatal("capacity sentinel must stay distinguishable from real messages")
	}
	if strings.Contains(inboxQuotaNoBackup, inboxProviderCapacityWait) {
		t.Fatal("capacity wait must not leak into the user-facing message")
	}
	if inboxQuotaNoBackup == inboxProviderCapacityWait {
		t.Fatal("capacity sentinel must map to a human message")
	}
}
