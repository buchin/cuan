package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
