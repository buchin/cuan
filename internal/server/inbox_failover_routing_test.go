package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

func TestInboxFailoverRoutingPrefersFree(t *testing.T) {
	if inboxPrefersFree(context.Background()) {
		t.Fatalf("inboxPrefersFree(Background) = true, want false")
	}
	if inboxPrefersFree(context.WithValue(context.Background(), inboxWorkRouteKey{}, true)) {
		t.Fatalf("inboxPrefersFree(workRoute) = true, want false")
	}
}

func TestInboxRoutePriority(t *testing.T) {
	sub := &agent.ProviderAccount{
		ID:                 "acct_sub",
		ModelID:            "gemini-2.5-pro",
		FallbackModelID:    "gemini-2.5-flash",
		AllowModelFallback: true,
	}
	subNoFallback := &agent.ProviderAccount{
		ID:                 "acct_sub_nofb",
		ModelID:            "gemini-2.5-pro",
		FallbackModelID:    "gemini-2.5-flash",
		AllowModelFallback: false,
	}
	byok := &agent.ProviderAccount{
		ID:      "byok_openai",
		ModelID: "gpt-4o-mini",
	}

	tests := []struct {
		name       string
		profile    *agent.ProviderAccount
		model      string
		preferFree bool
		want       int
	}{
		{
			name:    "subscription primary model",
			profile: sub,
			model:   "gemini-2.5-pro",
			want:    0,
		},
		{
			name:    "subscription allowed fallback model",
			profile: sub,
			model:   "gemini-2.5-flash",
			want:    0,
		},
		{
			name:    "subscription fallback disabled demotes fallback model",
			profile: subNoFallback,
			model:   "gemini-2.5-flash",
			want:    2,
		},
		{
			name:    "catalog discovery model demoted behind owner active model",
			profile: sub,
			model:   "claude-sonnet-4",
			want:    2,
		},
		{
			name:    "metered byok model maps priority 2 to 3",
			profile: byok,
			model:   "gpt-4o-mini",
			want:    3,
		},
		{
			name:       "free model stays behind included when preferFree is false",
			profile:    sub,
			model:      "openrouter/free",
			preferFree: false,
			want:       2,
		},
		{
			name: "free primary model returns 1 when preferFree is false",
			profile: &agent.ProviderAccount{
				ID:      "acct_free",
				ModelID: "openrouter/free",
			},
			model:      "openrouter/free",
			preferFree: false,
			want:       1,
		},
		{
			name: "free primary model returns 0 when preferFree is true",
			profile: &agent.ProviderAccount{
				ID:      "acct_free",
				ModelID: "openrouter/free",
			},
			model:      "openrouter/free",
			preferFree: true,
			want:       0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := inboxRoutePriority(tc.profile, tc.model, tc.preferFree); got != tc.want {
				t.Fatalf("inboxRoutePriority(%q, preferFree=%v) = %d, want %d", tc.model, tc.preferFree, got, tc.want)
			}
		})
	}
}

func TestInboxRouteLess(t *testing.T) {
	tests := []struct {
		name  string
		left  inboxAccountRoute
		right inboxAccountRoute
		want  bool
	}{
		{
			name:  "costPriority beats lowQuota, qualityDeprioritized, priority, sticky, remaining, primary",
			left:  inboxAccountRoute{costPriority: 0, remaining: 2, qualityDeprioritized: true, priority: 3, fallback: true},
			right: inboxAccountRoute{costPriority: 1, remaining: 95, sticky: true, primary: true},
			want:  true,
		},
		{
			name:  "healthy remaining beats lowQuota inside same cost class",
			left:  inboxAccountRoute{costPriority: 0, remaining: 50, qualityDeprioritized: true, priority: 3, fallback: true},
			right: inboxAccountRoute{costPriority: 0, remaining: 5, sticky: true, primary: true},
			want:  true,
		},
		{
			name:  "unknown negative remaining is not treated as lowQuota",
			left:  inboxAccountRoute{costPriority: 0, remaining: -1},
			right: inboxAccountRoute{costPriority: 0, remaining: 5, sticky: true, primary: true},
			want:  true,
		},
		{
			name:  "non-deprioritized beats qualityDeprioritized",
			left:  inboxAccountRoute{costPriority: 0, remaining: 40, priority: 2, fallback: true},
			right: inboxAccountRoute{costPriority: 0, remaining: 80, qualityDeprioritized: true, sticky: true, primary: true},
			want:  true,
		},
		{
			name:  "lower priority beats higher priority",
			left:  inboxAccountRoute{costPriority: 0, remaining: 40, priority: 0, fallback: true},
			right: inboxAccountRoute{costPriority: 0, remaining: 80, priority: 2, sticky: true, primary: true},
			want:  true,
		},
		{
			name:  "sticky beats non-sticky fallback and higher remaining",
			left:  inboxAccountRoute{costPriority: 0, remaining: 30, sticky: true, fallback: true},
			right: inboxAccountRoute{costPriority: 0, remaining: 90, primary: true},
			want:  true,
		},
		{
			name:  "non-fallback beats fallback",
			left:  inboxAccountRoute{costPriority: 0, remaining: 30, fallback: false},
			right: inboxAccountRoute{costPriority: 0, remaining: 90, fallback: true, primary: true},
			want:  true,
		},
		{
			name:  "higher remaining beats lower remaining",
			left:  inboxAccountRoute{costPriority: 0, remaining: 80},
			right: inboxAccountRoute{costPriority: 0, remaining: 40, primary: true},
			want:  true,
		},
		{
			name:  "primary breaks remaining tie",
			left:  inboxAccountRoute{costPriority: 0, remaining: 50, primary: true},
			right: inboxAccountRoute{costPriority: 0, remaining: 50, primary: false},
			want:  true,
		},
		{
			name:  "identical non-primary routes return false",
			left:  inboxAccountRoute{costPriority: 0, remaining: 50, primary: false},
			right: inboxAccountRoute{costPriority: 0, remaining: 50, primary: false},
			want:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := inboxRouteLess(tc.left, tc.right); got != tc.want {
				t.Fatalf("inboxRouteLess = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInboxRouteExecutionLess(t *testing.T) {
	base := inboxAccountRoute{costPriority: 0, remaining: 50}
	tests := []struct {
		name        string
		left        inboxAccountRoute
		right       inboxAccountRoute
		leftFailed  bool
		rightFailed bool
		leftTried   bool
		rightTried  bool
		want        bool
	}{
		{
			name:        "unfailed beats failed even at worse costPriority",
			left:        inboxAccountRoute{costPriority: 2, remaining: 5, qualityDeprioritized: true, priority: 3},
			right:       inboxAccountRoute{costPriority: 0, remaining: 90, sticky: true, primary: true},
			leftFailed:  false,
			rightFailed: true,
			want:        true,
		},
		{
			name:        "leftFailed loses to right unfailed",
			left:        inboxAccountRoute{costPriority: 0, remaining: 90, primary: true},
			right:       inboxAccountRoute{costPriority: 2, remaining: 5},
			leftFailed:  true,
			rightFailed: false,
			want:        false,
		},
		{
			name:       "costPriority beats untried",
			left:       inboxAccountRoute{costPriority: 0, remaining: 50},
			right:      inboxAccountRoute{costPriority: 1, remaining: 90},
			leftTried:  true,
			rightTried: false,
			want:       true,
		},
		{
			name:       "healthy quota beats lowQuota even when tried",
			left:       inboxAccountRoute{costPriority: 0, remaining: 50},
			right:      inboxAccountRoute{costPriority: 0, remaining: 5},
			leftTried:  true,
			rightTried: false,
			want:       true,
		},
		{
			name:       "untried beats tried inside same cost, quota, quality, and priority",
			left:       inboxAccountRoute{costPriority: 0, remaining: 40},
			right:      inboxAccountRoute{costPriority: 0, remaining: 90, sticky: true, primary: true},
			leftTried:  false,
			rightTried: true,
			want:       true,
		},
		{
			name:       "leftTried loses to untried peer",
			left:       inboxAccountRoute{costPriority: 0, remaining: 90, sticky: true, primary: true},
			right:      inboxAccountRoute{costPriority: 0, remaining: 40},
			leftTried:  true,
			rightTried: false,
			want:       false,
		},
		{
			name:  "falls back to inboxRouteLess when failed and tried match",
			left:  inboxAccountRoute{costPriority: 0, remaining: 50, sticky: true},
			right: base,
			want:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := inboxRouteExecutionLess(tc.left, tc.right, tc.leftFailed, tc.rightFailed, tc.leftTried, tc.rightTried); got != tc.want {
				t.Fatalf("inboxRouteExecutionLess = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInboxRouteSelectionReason(t *testing.T) {
	tests := []struct {
		name     string
		route    inboxAccountRoute
		attempts int
		wantSub  string
	}{
		{
			name:     "retry after earlier attempt",
			route:    inboxAccountRoute{costPriority: 0},
			attempts: 2,
			wantSub:  "An earlier provider route did not complete",
		},
		{
			name:     "included subscription route",
			route:    inboxAccountRoute{costPriority: 0},
			attempts: 1,
			wantSub:  "included subscription route",
		},
		{
			name:     "free connected provider route",
			route:    inboxAccountRoute{costPriority: 1},
			attempts: 1,
			wantSub:  "free connected provider route",
		},
		{
			name:     "metered route",
			route:    inboxAccountRoute{costPriority: 2},
			attempts: 1,
			wantSub:  "metered model saved for this account",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := inboxRouteSelectionReason(tc.route, tc.attempts)
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("inboxRouteSelectionReason(%+v, %d) = %q, want substring %q", tc.route, tc.attempts, got, tc.wantSub)
			}
		})
	}
}

func TestAutoRouteCooledDown(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	cooldowns := map[string]time.Time{
		"":              now.Add(10 * time.Minute),
		"gemini-2.5-pro": now.Add(5 * time.Minute),
		"expired-model":  now.Add(-1 * time.Minute),
	}

	tests := []struct {
		name  string
		model string
		want  bool
	}{
		{name: "empty Auto route honours empty cooldown key", model: "", want: true},
		{name: "specific model ignores empty Auto cooldown key", model: "claude-sonnet-4", want: false},
		{name: "specific model honours its own active cooldown", model: "gemini-2.5-pro", want: true},
		{name: "specific model with expired cooldown is runnable", model: "expired-model", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := autoRouteCooledDown(cooldowns, tc.model, now); got != tc.want {
				t.Fatalf("autoRouteCooledDown(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
}

func TestAccountQuotaWindowLive(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	future := now.Add(15 * time.Minute)
	past := now.Add(-15 * time.Minute)

	tests := []struct {
		name    string
		account *agent.ProviderAccount
		want    bool
	}{
		{name: "nil account", account: nil, want: false},
		{name: "non-quota_limited state", account: &agent.ProviderAccount{State: "ready", QuotaRetryAt: &future}, want: false},
		{name: "quota_limited with nil retryAt stays live", account: &agent.ProviderAccount{State: "quota_limited", QuotaRetryAt: nil}, want: true},
		{name: "quota_limited with future retryAt is live", account: &agent.ProviderAccount{State: "quota_limited", QuotaRetryAt: &future}, want: true},
		{name: "quota_limited with past retryAt is expired", account: &agent.ProviderAccount{State: "quota_limited", QuotaRetryAt: &past}, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := accountQuotaWindowLive(tc.account, now); got != tc.want {
				t.Fatalf("accountQuotaWindowLive(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
