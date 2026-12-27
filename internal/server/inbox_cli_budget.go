package server

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

const inboxFormatRepairBudget = 45 * time.Second

// Threshold past which a slow free model with malformed JSON skips in-place
// format_repair when an alternate healthy route is waiting in the pool.
var inboxSlowFreeRepairThreshold = inboxFormatRepairBudget

// Formatting a completed answer cannot consume the full investigation budget.
// Keep the parent's earlier deadline/cancellation and never renew a turn.
func inboxFormatRepairContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, inboxFormatRepairBudget)
}

func inboxDirectReplyBudget() time.Duration {
	for _, key := range []string{"INBOX_CLI_DIRECT_RECOVERY_TIMEOUT", "INBOX_DIRECT_RECOVERY_TIMEOUT"} {
		if value, err := time.ParseDuration(os.Getenv(key)); err == nil && value > 0 {
			return value
		}
	}
	return 120 * time.Second
}

// Evaluating a saved result is distinct from synthesizing a short chat reply.
// Keep one bounded inference alive rather than repeatedly discarding an
// unfinished review at the direct-recovery cap. The request deadline still wins.
func inboxReviewReplyBudget() time.Duration {
	if value, err := time.ParseDuration(os.Getenv("INBOX_REVIEW_TIMEOUT")); err == nil && value > 0 && value <= 4*time.Minute {
		return value
	}
	return 4 * time.Minute
}

func inboxToolFreeBudget(ctx context.Context) time.Duration {
	if review, _ := ctx.Value(inboxTaskReviewKey{}).(bool); review && ctx.Value(inboxCustomerReplyKey{}) != true {
		return inboxReviewReplyBudget()
	}
	if work, _ := ctx.Value(inboxWorkRouteKey{}).(bool); work && ctx.Value(inboxTerminalInspectionKey{}) != true {
		return 35 * time.Second
	}
	return inboxDirectReplyBudget()
}

func inboxToolFreeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, inboxToolFreeBudget(parent)+5*time.Second)
}

// readOnlyStageTimeoutSentinel maps a tool-free stage that exhausted only its
// own budget onto the routing sentinel the failover loop understands. A review
// that arrived without attachments keeps the review-waiting sentinel (whose
// retry proof keys on the original attachment count); any other tool-free
// stage — including a CommandCode review whose images were stripped before
// the turn — is a plain capacity wait.
// reviewRetryInstruction builds the one bounded full-review re-run used when a
// review reply carried no verdict at all. A turn that can actually open the
// delivered images is told to inspect them now; a text-only turn (CommandCode
// strips its attachments) is told to judge the supplied report evidence now.
// Telling a stripped turn to inspect files it cannot open reproduces the
// intent-only reply ("I will check the screenshots") that needed the retry.
func reviewRetryInstruction(imagesAvailable bool) string {
	if imagesAvailable {
		return "\n\nReview retry: the previous reply contained no verdict and no inspection result. Inspect the delivered images now and return exactly one JSON object for the review schema. Do not announce a future step."
	}
	return "\n\nReview retry: the previous reply contained no verdict and no inspection result. Return exactly one JSON object for the review schema now, judging the supplied evidence as instructed above. Do not announce a future step."
}

func readOnlyStageTimeoutSentinel(toolFreeReview bool, attachmentsAtEntry int) string {
	if toolFreeReview && attachmentsAtEntry == 0 {
		return inboxReviewProviderWaiting
	}
	return inboxProviderCapacityWait
}

// inboxReadOnlyAttempt reports whether this turn is read-only by contract, so
// a failure that produced no output (or only a stage-budget timeout) may be
// replayed on another permitted brain. A Codex snapshot turn counts: it runs
// in a read-only sandbox with the shell tool disabled even when it carries
// delivered images, so image attachments must not strip its replay proof the
// way they do for a workspace-capable harness. Omitting it left every
// image-carrying Codex review retrySafe=false, so the pool refused to fail
// over and relaunched the same limited brain on each review tick.
func inboxReadOnlyAttempt(directCoordinator, formatRepair, toolFreeReview, codexSnapshotTurn bool) bool {
	return directCoordinator || formatRepair || toolFreeReview || codexSnapshotTurn
}

// inboxReadOnlyTimeoutFailure maps a tool-free stage timeout onto the
// capacity sentinel the failover pool understands. A quota/credit diagnostic
// deliberately does not map here: it falls through to
// safeInboxProviderFailure so the pool records the route cooldown and fails
// over as a proven limit, instead of an anonymous capacity wait that leaves
// the exhausted route looking healthy for the next tick.
func inboxReadOnlyTimeoutFailure(readOnlyAttempt, parentAlive, overflow, stageDeadline bool, diagnostic string, toolFreeReview bool, attachmentsAtEntry int) (string, bool) {
	if !readOnlyAttempt || !parentAlive || overflow {
		return "", false
	}
	lower := strings.ToLower(diagnostic)
	if stageDeadline {
		// The process was stopped by Cuan's own deadline. Its partial
		// transcript can contain words such as "quota" or numeric IDs.
		// Require an explicit refusal before cooling down the account.
		if agent.IsQuotaRefusal(diagnostic) || strings.Contains(lower, "resource_exhausted") ||
			strings.Contains(lower, "http 429") || strings.Contains(lower, "status code 429") {
			return "", false
		}
	} else if isInboxQuotaDiagnostic(diagnostic) || !strings.Contains(lower, "timeout") {
		return "", false
	}
	return readOnlyStageTimeoutSentinel(toolFreeReview, attachmentsAtEntry), true
}

// boundedInboxOutput prevents noisy subprocesses exhausting server memory.
// Live activity contains only application-owned labels, never stderr/reasoning.
type boundedInboxOutput struct {
	mu       sync.Mutex
	data     []byte
	first    func()
	once     sync.Once
	overflow bool
}

func (b *boundedInboxOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	remaining := 1024*1024 - len(b.data)
	if len(p) > remaining {
		b.overflow = true
	}
	if remaining > 0 {
		n := len(p)
		if n > remaining {
			n = remaining
		}
		b.data = append(b.data, p[:n]...)
	}
	b.mu.Unlock()
	if len(p) > 0 && b.first != nil {
		b.once.Do(b.first)
	}
	return len(p), nil
}

func (b *boundedInboxOutput) String() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }
