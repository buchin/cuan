package agent

import "testing"

// Providers word the same capacity refusal differently, and each Cuan layer used
// to keep its own list. A wording one layer knew ("usage limit") was invisible to
// another ("plan limit"), so the account was never cooled down and the room
// reported an unexplained provider failure. One shape matcher covers them all.
func TestIsQuotaRefusalMatchesProviderWordings(t *testing.T) {
	refusals := []string{
		"Error: You've reached your 5-hour usage limit. Resets in 1h 42m (1:20 PM).",
		"You've reached your plan limit for this period.",
		"reached your weekly usage limit",
		"quota exceeded",
		"rate_limit_exceeded",
		"429 Too Many Requests",
		"You have exceeded your token limit",
		"RESOURCE_EXHAUSTED: Quota exceeded for quota metric",
		"Selected model is at capacity. Please try a different model.",
		// Prepaid-balance wording (CommandCode): the TUI answers in one second,
		// then idles at the prompt until the progress watchdog kills it.
		"⚠ Insufficient credits for Command Code.",
		"POST /alpha/generate → 400 error: You have insufficient credits to make this request. Please purchase more credits to continue.",
		"Insufficient credits  esc to interrupt • 1s • ↓ 0",
		"credit balance exhausted",
		"out of credits, please top up",
		// Antigravity CLI modal wording: "quota limit reached" reversed the
		// usual "reached ... limit" word order, so the PTY collector missed it
		// and left the session parked on the upgrade menu instead of failing over.
		"Antigravity CLI  quota limit reached",
		"Quota limit reached  (Google AI Pro · Trial)",
		"plan limit reached for this billing cycle",
		"request limit exceeded",
	}
	for _, raw := range refusals {
		if !IsQuotaRefusal(raw) {
			t.Fatalf("expected quota refusal for %q", raw)
		}
		if _, _, ok := LocateQuotaRefusal(raw); !ok {
			t.Fatalf("expected a located refusal phrase for %q", raw)
		}
	}

	unrelated := []string{
		"",
		"Error: invalid API key",
		"Tests failed: 12 assertions",
		"the agent reached the end of the plan file",
	}
	for _, raw := range unrelated {
		if IsQuotaRefusal(raw) {
			t.Fatalf("did not expect a quota refusal for %q", raw)
		}
	}
}
