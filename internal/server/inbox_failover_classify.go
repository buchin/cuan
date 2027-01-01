package server

import (
	"context"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

// autoDefaultModel is the model an Auto route is expected to select. It is read
// from the provider's published catalog, never from a hardcoded id: the id this
// used to name was later dropped by the installed CLI. An empty result means the
// provider has no tiered catalog to describe, so the caller keeps its own label.
func autoDefaultModel(provider string) string {
	return agent.BalancedModelID(agent.CatalogModelIDs(provider))
}

// isRetryableReplyFailure reports failures where the brain ran and finished but
// its reply did not satisfy the chat contract. Those are safe to re-ask of
// another brain; transport, quota and timeout failures have their own handling.
// The task-review prefix belongs here for the same reason: validateReply is
// the only gate before a verdict is applied, so an unvalidated review reply
// changed nothing. Omitting it made the pool log "non-retryable-class" and
// return immediately — no other brain was ever asked — in the prod traces.
func isRetryableReplyFailure(failure string) bool {
	switch {
	case strings.HasPrefix(failure, "The agent's response could not be validated"),
		strings.HasPrefix(failure, "The coordinator response could not be validated"),
		strings.HasPrefix(failure, "The task review response could not be validated"),
		strings.HasPrefix(failure, "The regenerated draft could not be validated"),
		strings.HasPrefix(failure, "The retry response could not be validated"),
		strings.HasPrefix(failure, "Could not read the agent's result"),
		strings.HasPrefix(failure, "Invalid runtime final result"):
		return true
	}
	return false
}

// replyFailureCanFailover gates reply-contract failover by stage. A retry
// reconciliation that already produced a reply, failed format repair, and
// still cannot be validated must end there: failing over re-runs the whole
// reconciliation evaluation on another brain, which is exactly the replay of
// uncertain actions the stage exists to prevent (one evaluation + one format
// repair, then the saved request waits for the owner). Other reply failures
// keep the bounded pool retry.
func replyFailureCanFailover(ctx context.Context, failure string) bool {
	if !isRetryableReplyFailure(failure) {
		return false
	}
	if reconcile, _ := ctx.Value(inboxRetryReconcileKey{}).(bool); reconcile && strings.HasPrefix(failure, "The retry response could not be validated") {
		return false
	}
	return true
}

func isReplyContractFailure(failure string) bool {
	return strings.Contains(failure, "response could not be validated") &&
		!strings.Contains(failure, "retry response could not be validated")
}

// isRetryableProviderFailure reports a generic provider failure from a turn the
// caller already proved safe to replay. A read-only attempt that exited without
// output did no work, so the room should try another permitted brain rather than
// surface a dead end.
func isRetryableProviderFailure(failure string) bool {
	switch {
	case strings.HasPrefix(failure, "The provider could not reply"),
		strings.HasPrefix(failure, "The provider returned an empty response"),
		strings.HasPrefix(failure, "The provider reported a failure"),
		strings.HasPrefix(failure, "Runtime process failed"),
		strings.HasPrefix(failure, "The runtime stopped without a final result"),
		strings.HasPrefix(failure, "The runtime returned no final result"),
		strings.HasPrefix(failure, "Could not validate runtime events"),
		strings.HasPrefix(failure, "Runtime activity size limit reached"),
		// The direct BYOK inference path is tool-free by construction (its
		// retrySafe flag is set before generation), so its generic error
		// string is a proven-safe failure the pool may re-ask elsewhere.
		strings.HasPrefix(failure, "AI provider ("),
		strings.HasPrefix(failure, "Provider is unavailable"),
		strings.HasPrefix(failure, "Could not prepare the selected Codex account"),
		strings.HasPrefix(failure, "Could not load the selected Codex account"),
		strings.HasPrefix(failure, "Check the provider's sign-in status"):
		return true
	}
	return false
}

func isInboxQuotaFailure(failure string) bool {
	return strings.HasPrefix(failure, "Provider quota is limited")
}

// isInboxCreditFailure recognizes an endpoint refusal caused by an empty
// credit/billing balance rather than a rate limit. OpenAI-compatible routers
// (OpenRouter and its clones) answer with HTTP 402 and a body like
// "insufficient credits for this request, please top up", and some harnesses
// print exactly that line on stderr instead of surfacing a status code. It
// belongs in the quota class so the route is cooled down and the next permitted
// brain answers, instead of being reported as an unreadable provider failure.
func isInboxCreditFailure(lower string) bool {
	for _, needle := range []string{
		"insufficient credit",
		"insufficient funds",
		"insufficient balance",
		"insufficient_credit",
		"insufficient_quota",
		"payment required",
		"please top up",
		"top up your",
		"out of credit",
		"credit balance is",
		"exceeded your current quota",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// isInboxQuotaDiagnostic reports whether raw provider output is a quota/credit
// refusal rather than a turn that may have done work. It is used to decide that
// an attempt is safe to repeat on another brain: the provider declined before
// inference, so no workspace action can have happened.
func isInboxQuotaDiagnostic(raw string) bool {
	lower := strings.ToLower(raw)
	return agent.IsQuotaRefusal(raw) ||
		strings.Contains(lower, "quota") ||
		strings.Contains(lower, "429") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "usage limit") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "too many requests") ||
		isInboxCreditFailure(lower)
}

// isInboxAuthDiagnostic reports whether raw provider output indicates an
// authentication/credential refusal rather than a transient execution error.
func isInboxAuthDiagnostic(raw string) bool {
	lower := strings.ToLower(raw)
	return agent.IsAuthRefusal(raw) ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "401") ||
		strings.Contains(lower, "invalid_grant")
}
