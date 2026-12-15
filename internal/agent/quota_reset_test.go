package agent

import (
	"os"
	"testing"
	"time"
)

func TestParseProviderQuotaResetDuration(t *testing.T) {
	tests := []struct {
		input       string
		wantDur     time.Duration
		wantStr     string
		wantSuccess bool
	}{
		{
			input:       "RESOURCE_EXHAUSTED (code 429): Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 40h56m3s.",
			wantDur:     40*time.Hour + 56*time.Minute + 3*time.Second,
			wantStr:     "40h56m3s",
			wantSuccess: true,
		},
		{
			input:       "Resets in 63h.",
			wantDur:     63 * time.Hour,
			wantStr:     "63h",
			wantSuccess: true,
		},
		{
			input:       "Resets in 2d5h.",
			wantDur:     2*24*time.Hour + 5*time.Hour,
			wantStr:     "2d5h",
			wantSuccess: true,
		},
		{
			input:       "Resets in 45m",
			wantDur:     45 * time.Minute,
			wantStr:     "45m",
			wantSuccess: true,
		},
		{
			input:       "Resets in 30s",
			wantDur:     30 * time.Second,
			wantStr:     "30s",
			wantSuccess: true,
		},
		{
			input:       "Provider quota is limited (Resets in 68h12m38s). Your message is saved. Wait for the quota to reset; accounts will not be switched automatically.",
			wantDur:     68*time.Hour + 12*time.Minute + 38*time.Second,
			wantStr:     "68h12m38s",
			wantSuccess: true,
		},
		{
			input:       "Error: You've reached your 5-hour usage limit. Resets in 1h 42m (1:20 PM).",
			wantDur:     1*time.Hour + 42*time.Minute,
			wantStr:     "1h 42m",
			wantSuccess: true,
		},
		{
			input:       "Generic error without reset info",
			wantDur:     0,
			wantStr:     "",
			wantSuccess: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			dur, str, ok := ParseProviderQuotaResetDuration(tt.input)
			if ok != tt.wantSuccess {
				t.Fatalf("expected success=%v, got %v", tt.wantSuccess, ok)
			}
			if dur != tt.wantDur {
				t.Fatalf("expected duration=%v, got %v", tt.wantDur, dur)
			}
			if str != tt.wantStr {
				t.Fatalf("expected string=%q, got %q", tt.wantStr, str)
			}
		})
	}
}

func TestQuotaBacksOffAccount(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want bool
	}{
		{0, false},
		{5 * time.Minute, false},
		{2 * time.Hour, false},
		{23 * time.Hour, false},
		{24 * time.Hour, true},
		{35 * time.Hour, true},
	}
	for _, c := range cases {
		if got := QuotaBacksOffAccount(c.d); got != c.want {
			t.Errorf("QuotaBacksOffAccount(%s) = %v, want %v", c.d, got, c.want)
		}
	}
}

func TestEarliestHealthyBrainRetryAtRespectsCooldown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	owner := "quota-owner"
	acct, err := CreateProviderAccount(owner, "commandcode")
	if err != nil {
		t.Fatal(err)
	}
	home, err := ProviderAccountHome(owner, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-only-not-a-real-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	acct.State = "ready"
	if err := saveProviderAccount(acct); err != nil {
		t.Fatal(err)
	}
	if _, healthy := EarliestHealthyBrainRetryAt(owner); !healthy {
		t.Fatal("expected uncooled account to be immediately healthy")
	}
	if err := RecordProviderAccountQuotaWithDuration(owner, acct.ID, 35*time.Hour, "1d 11h"); err != nil {
		t.Fatal(err)
	}
	retryAt, healthy := EarliestHealthyBrainRetryAt(owner)
	if healthy {
		t.Fatal("expected quota_limited account without fallback to report unhealthy")
	}
	if time.Until(retryAt) < 34*time.Hour {
		t.Fatalf("expected retryAt ~35h ahead, got %v", time.Until(retryAt))
	}
}

func TestParseProviderQuotaResetDurationAbsoluteTimestamps(t *testing.T) {
	now := time.Date(2026, 12, 15, 11, 58, 0, 0, time.FixedZone("WITA", 8*3600))
	cases := []struct {
		name      string
		input     string
		wantDur   time.Duration
		wantStr   string
		wantOK    bool
		wantWhole bool
	}{
		{
			name:      "codex multiline try again at ordinal date",
			input:     "■ You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro),\nvisit https://chatgpt.com/settings/usage to purchase more credits or try again\nat Dec 19th, 2026 2:00 PM.",
			wantDur:   98*time.Hour + 2*time.Minute,
			wantStr:   "4d2h2m",
			wantOK:    true,
			wantWhole: true,
		},
		{
			name:      "resets at explicit year and 24h time",
			input:     "Usage quota reached. Resets at Dec 17, 2026 14:30.",
			wantDur:   50*time.Hour + 32*time.Minute,
			wantStr:   "2d2h32m",
			wantOK:    true,
			wantWhole: true,
		},
		{
			name:    "past timestamp ignored",
			input:   "Quota hit; try again at Dec 14th, 2026 2:00 PM.",
			wantOK:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dur, str, ok := parseProviderQuotaResetDurationAt(tc.input, now)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want=%v (dur=%v str=%q)", ok, tc.wantOK, dur, str)
			}
			if !ok {
				return
			}
			if dur != tc.wantDur || str != tc.wantStr {
				t.Fatalf("got (%v, %q), want (%v, %q)", dur, str, tc.wantDur, tc.wantStr)
			}
			if QuotaBacksOffAccount(dur) != tc.wantWhole {
				t.Fatalf("QuotaBacksOffAccount(%v)=%v want=%v", dur, QuotaBacksOffAccount(dur), tc.wantWhole)
			}
			// Must round-trip cleanly through "Resets in <str>." used by runner result normalization.
			reparsedDur, _, reparsedOK := ParseProviderQuotaResetDuration("Provider quota is limited. Resets in " + str + ".")
			if !reparsedOK || reparsedDur != dur {
				t.Fatalf("round-trip ParseProviderQuotaResetDuration failed: got (%v, %v), want (%v, true)", reparsedDur, reparsedOK, dur)
			}
		})
	}
}
