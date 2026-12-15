package agent

import (
	"context"
	"sort"
	"strings"
	"time"
)

type AccountUsageWindow struct {
	Bucket          string     `json:"bucket"`
	Name            string     `json:"name,omitempty"`
	Window          string     `json:"window"`
	DurationMinutes int        `json:"duration_minutes,omitempty"`
	Remaining       float64    `json:"remaining_percent"`
	ResetAt         *time.Time `json:"reset_at,omitempty"`
}

// FetchCodexSubscriptionUsage is a read-only settings check. Account-level
// windows are intentionally separate from model quotas used for routing.
func FetchCodexSubscriptionUsage(ctx context.Context, owner string, account *ProviderAccount) AccountModelUsage {
	result := AccountModelUsage{Models: []ModelUsage{}, Message: "Codex subscription usage is unavailable."}
	result.CheckedAt = time.Now().UTC()
	if !account.IsCodexSubscription() || !account.CredentialsPresent || account.Legacy {
		return result
	}
	profile, err := ProviderAccountHome(owner, account.ID)
	if err != nil {
		return result
	}
	binary := ResolveHarnessExecutable(HarnessCodex)
	if binary == "" {
		return result
	}
	home, release, err := OpenCodexRunHome(profile)
	if err != nil {
		return result
	}
	defer release()
	windows, err := readCodexUsage(ctx, binary, profile, home)
	result.CheckedAt = time.Now().UTC()
	if err == nil && len(windows) != 0 {
		result.Windows = windows
		result.Available = true
		result.Message = ""
		return result
	}
	if isCodexAuthRevokedError(err) {
		result.Message = codexAuthRevokedMessage
		_, _ = ReconcileCodexAuthRevoked(owner, account.ID, result.Message)
	}
	return result
}

const codexAuthRevokedMessage = "ChatGPT sign-in expired or was revoked. Sign in again."

func isCodexAuthRevokedError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "refresh token was revoked") ||
		strings.Contains(lower, "log out and sign in again") ||
		strings.Contains(lower, "sign in to chatgpt again") ||
		strings.Contains(lower, "token_revoked") ||
		strings.Contains(lower, "invalid_grant")
}

// ReconcileCodexAuthRevoked moves a Codex subscription account back to
// login_required when Codex's app-server reports that its ChatGPT refresh
// token was revoked or needs a fresh sign-in.
func ReconcileCodexAuthRevoked(owner, id, message string) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	current, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if !current.IsCodexSubscription() || current.Legacy {
		return current, nil
	}
	if strings.TrimSpace(message) == "" {
		message = codexAuthRevokedMessage
	}
	now := time.Now().UTC()
	current.State = "login_required"
	current.AuthRequired = true
	current.VerifiedAt = nil
	current.LastCheckedAt = &now
	current.Message = message
	if err := saveProviderAccount(current); err != nil {
		return nil, err
	}
	return current, nil
}

func readCodexUsage(ctx context.Context, binary, profile, home string) ([]AccountUsageWindow, error) {
	type window struct {
		UsedPercent        *float64
		WindowDurationMins int
		ResetsAt           int64
	}
	type bucket struct {
		LimitID, LimitName string
		Primary, Secondary *window
	}
	var reply struct {
		RateLimits          bucket
		RateLimitsByLimitID map[string]bucket
	}
	if err := withCodexSubscriptionRPC(ctx, binary, profile, home, func(call codexRPCCall) error {
		return call(3, "account/rateLimits/read", nil, &reply)
	}); err != nil {
		return nil, err
	}
	var windows []AccountUsageWindow
	appendBucket := func(id string, value bucket) {
		addWindow := func(kind string, w *window) {
			if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 {
				return
			}
			row := AccountUsageWindow{
				Bucket: id, Name: value.LimitName, Window: kind, DurationMinutes: w.WindowDurationMins,
				Remaining: max(0, 100-*w.UsedPercent),
			}
			if w.ResetsAt > 0 {
				reset := time.Unix(w.ResetsAt, 0).UTC()
				row.ResetAt = &reset
			}
			windows = append(windows, row)
		}
		addWindow("primary", value.Primary)
		addWindow("secondary", value.Secondary)
	}
	mainID := reply.RateLimits.LimitID
	if mainID == "" {
		mainID = "codex"
	}
	if main, ok := reply.RateLimitsByLimitID[mainID]; ok && (main.Primary != nil || main.Secondary != nil) {
		appendBucket(mainID, main)
	} else {
		appendBucket(mainID, reply.RateLimits)
	}
	var ids []string
	for id := range reply.RateLimitsByLimitID {
		if id != mainID {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		appendBucket(id, reply.RateLimitsByLimitID[id])
	}
	return windows, nil
}
