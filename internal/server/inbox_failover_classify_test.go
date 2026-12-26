package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

func TestAutoDefaultModel(t *testing.T) {
	if got := autoDefaultModel("unknown-provider-without-catalog"); got != "" {
		t.Fatalf("expected empty model for unknown provider, got %q", got)
	}
	if want := agent.BalancedModelID(agent.CatalogModelIDs("anthropic")); autoDefaultModel("anthropic") != want {
		t.Fatalf("autoDefaultModel(anthropic) = %q, want %q", autoDefaultModel("anthropic"), want)
	}
}

func TestIsRetryableReplyFailure(t *testing.T) {
	cases := []struct {
		name    string
		failure string
		want    bool
	}{
		{"agent response", "The agent's response could not be validated: bad json", true},
		{"coordinator response", "The coordinator response could not be validated.", true},
		{"task review response", "The task review response could not be validated.", true},
		{"regenerated draft", "The regenerated draft could not be validated.", true},
		{"retry response", "The retry response could not be validated.", true},
		{"unreadable agent result", "Could not read the agent's result: eof", true},
		{"invalid runtime final result", "Invalid runtime final result: missing status", true},
		{"quota failure", "Provider quota is limited until later", false},
		{"timeout failure", "The request timed out before completion", false},
		{"provider failure", "The provider could not reply right now", false},
		{"empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryableReplyFailure(tc.failure); got != tc.want {
				t.Fatalf("isRetryableReplyFailure(%q) = %v, want %v", tc.failure, got, tc.want)
			}
		})
	}
}

func TestReplyFailureCanFailover(t *testing.T) {
	baseCtx := context.Background()
	reconcileTrueCtx := context.WithValue(baseCtx, inboxRetryReconcileKey{}, true)
	reconcileFalseCtx := context.WithValue(baseCtx, inboxRetryReconcileKey{}, false)

	cases := []struct {
		name    string
		ctx     context.Context
		failure string
		want    bool
	}{
		{
			name:    "non-retryable failure without reconcile key",
			ctx:     baseCtx,
			failure: "Provider quota is limited",
			want:    false,
		},
		{
			name:    "non-retryable failure with reconcile key true",
			ctx:     reconcileTrueCtx,
			failure: "The provider could not reply",
			want:    false,
		},
		{
			name:    "coordinator validation failure without reconcile key",
			ctx:     baseCtx,
			failure: "The coordinator response could not be validated.",
			want:    true,
		},
		{
			name:    "coordinator validation failure with reconcile key true",
			ctx:     reconcileTrueCtx,
			failure: "The coordinator response could not be validated.",
			want:    true,
		},
		{
			name:    "retry validation failure without reconcile key",
			ctx:     baseCtx,
			failure: "The retry response could not be validated. Saved request.",
			want:    true,
		},
		{
			name:    "retry validation failure with reconcile key false",
			ctx:     reconcileFalseCtx,
			failure: "The retry response could not be validated. Saved request.",
			want:    true,
		},
		{
			name:    "retry validation failure blocked when reconcile key true",
			ctx:     reconcileTrueCtx,
			failure: "The retry response could not be validated. Saved request.",
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := replyFailureCanFailover(tc.ctx, tc.failure); got != tc.want {
				t.Fatalf("replyFailureCanFailover(%v, %q) = %v, want %v", tc.ctx, tc.failure, got, tc.want)
			}
		})
	}
}

func TestIsReplyContractFailure(t *testing.T) {
	cases := []struct {
		name    string
		failure string
		want    bool
	}{
		{"coordinator contract failure", "The coordinator response could not be validated.", true},
		{"agent contract failure", "The agent's response could not be validated: bad format", true},
		{"task review contract failure", "The task review response could not be validated.", true},
		{"retry response excluded", "The retry response could not be validated. Original request saved.", false},
		{"unrelated failure", "Provider quota is limited", false},
		{"empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isReplyContractFailure(tc.failure); got != tc.want {
				t.Fatalf("isReplyContractFailure(%q) = %v, want %v", tc.failure, got, tc.want)
			}
		})
	}
}

func TestIsRetryableProviderFailure(t *testing.T) {
	cases := []struct {
		name    string
		failure string
		want    bool
	}{
		{"provider could not reply", "The provider could not reply to this request", true},
		{"empty response", "The provider returned an empty response", true},
		{"provider reported failure", "The provider reported a failure while running", true},
		{"runtime process failed", "Runtime process failed with exit status 1", true},
		{"stopped without final result", "The runtime stopped without a final result", true},
		{"returned no final result", "The runtime returned no final result", true},
		{"could not validate runtime events", "Could not validate runtime events", true},
		{"runtime activity size limit", "Runtime activity size limit reached", true},
		{"direct byok inference error", "AI provider (openrouter) returned status 502", true},
		{"sign-in status check", "Check the provider's sign-in status and try again", true},
		{"negative quota failure", "Provider quota is limited", false},
		{"negative validation failure", "The coordinator response could not be validated", false},
		{"negative timeout", "Request timed out waiting for response", false},
		{"negative empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryableProviderFailure(tc.failure); got != tc.want {
				t.Fatalf("isRetryableProviderFailure(%q) = %v, want %v", tc.failure, got, tc.want)
			}
		})
	}
}

func TestIsInboxQuotaFailure(t *testing.T) {
	cases := []struct {
		name    string
		failure string
		want    bool
	}{
		{"exact prefix", "Provider quota is limited", true},
		{"prefix with detail", "Provider quota is limited until 14:00 UTC", true},
		{"lowercase does not match", "provider quota is limited", false},
		{"other failure", "The provider could not reply", false},
		{"empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isInboxQuotaFailure(tc.failure); got != tc.want {
				t.Fatalf("isInboxQuotaFailure(%q) = %v, want %v", tc.failure, got, tc.want)
			}
		})
	}
}

func TestIsInboxCreditFailure(t *testing.T) {
	cases := []struct {
		name  string
		lower string
		want  bool
	}{
		{"insufficient credit", "insufficient credits for this request", true},
		{"insufficient funds", "error: insufficient funds", true},
		{"insufficient balance", "account has insufficient balance", true},
		{"insufficient_credit", "code=insufficient_credit", true},
		{"insufficient_quota", "error: insufficient_quota", true},
		{"payment required", "http 402 payment required", true},
		{"please top up", "please top up to continue", true},
		{"top up your", "top up your account balance", true},
		{"out of credit", "you are out of credits", true},
		{"credit balance is", "your credit balance is too low", true},
		{"exceeded your current quota", "you exceeded your current quota", true},
		{"negative generic error", "internal server error", false},
		{"negative rate limit only", "too many requests", false},
		{"negative empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isInboxCreditFailure(tc.lower); got != tc.want {
				t.Fatalf("isInboxCreditFailure(%q) = %v, want %v", tc.lower, got, tc.want)
			}
		})
	}
}

func TestIsInboxQuotaDiagnostic(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"antigravity quota limit reached", "Antigravity: quota limit reached for this account", true},
		{"uppercase quota", "QUOTA exceeded for model", true},
		{"http 429", "HTTP status 429 from upstream", true},
		{"resource exhausted", "rpc error: code = RESOURCE_EXHAUSTED", true},
		{"usage limit", "The AI provider reported a usage limit.", true},
		{"rate limit", "Rate limit exceeded, retry later", true},
		{"rate_limit", "error_type: rate_limit", true},
		{"too many requests", "400 Too Many Requests", true},
		{"credit exhaustion", "Insufficient credits for this request, please top up", true},
		{"negative generic failure", "connection reset by peer", false},
		{"negative syntax error", "json: cannot unmarshal object into Go value", false},
		{"negative empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isInboxQuotaDiagnostic(tc.raw); got != tc.want {
				t.Fatalf("isInboxQuotaDiagnostic(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}
