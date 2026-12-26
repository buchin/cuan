package agent

import "regexp"

// quotaRefusalPattern matches the shapes providers use to refuse a request for
// capacity rather than for content. Providers word the same refusal differently
// ("reached your 5-hour usage limit", "reached your plan limit", "quota
// exceeded", "rate limit reached"), and a harness may only reveal it in its
// final output line, so matching the shape instead of one exact sentence keeps a
// new plan name or quota bucket from being mistaken for a generic failure.
//
// One definition is shared by the PTY collector, the non-PTY CLI harness and the
// Inbox reply path. Each used to carry its own needle list, so a wording one
// layer knew ("usage limit") was invisible to another ("plan limit") and the
// account was never cooled down.
//
// Prepaid-credit exhaustion is the same refusal in different words: a paid
// balance provider (CommandCode) answers "Insufficient credits for Command
// Code" / "you have insufficient credits to make this request", works for 1s,
// and leaves its TUI idle at the prompt. Without this shape the PTY collector
// never cancels the turn, the progress watchdog burns the full idle timeout,
// and every automatic resume relaunches into the same dead brain while the
// account stays "verified" — production showed three consecutive 7-minute
// stalls and a lane blocked behind them.
var quotaRefusalPattern = regexp.MustCompile(`(?i)(reached|hit|exceeded)[^.\n]{0,40}(usage|quota|rate|request|plan|billing|token)[^.\n]{0,20}limit|(usage|quota|rate|request|plan|billing|token)[_ ]limit[_ ](exceeded|reached)|quota[_ ](exceeded|reached)|too many requests|\b(?:selected|requested) model is at capacity\b|insufficient[^.\n]{0,24}(credits?|balance|funds)|(credits?|balance)[^.\n]{0,16}(exhausted|depleted)|out of credits|not enough[^.\n]{0,16}(credits?|balance|funds)`)

// IsQuotaRefusal reports whether raw provider output is a capacity refusal
// (usage limit, quota, rate limit) whose message does not depend on content. It
// says nothing about whether the turn was retry-safe; callers decide that.
func IsQuotaRefusal(raw string) bool {
	_, _, ok := LocateQuotaRefusal(raw)
	return ok
}

// LocateQuotaRefusal returns the byte range of the refusal phrase so callers can
// keep the surrounding line, including a "Resets in ..." window that follows it.
func LocateQuotaRefusal(raw string) (int, int, bool) {
	loc := quotaRefusalPattern.FindStringIndex(raw)
	if loc == nil {
		return 0, 0, false
	}
	return loc[0], loc[1], true
}
