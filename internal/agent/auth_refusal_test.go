package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsAuthRefusalMatchesRevokedAndExpiredTokens(t *testing.T) {
	refusals := []string{
		"Error: account/read failed: account/read failed: Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again. (code -32603)",
		"oauth error: invalid_grant: Token has been expired or revoked.",
		"Session expired. Please sign in again.",
		"HTTP 401 Unauthorized: authentication required",
		"You are not logged in. Please log in again.",
	}
	for _, raw := range refusals {
		if !IsAuthRefusal(raw) {
			t.Fatalf("expected auth refusal for %q", raw)
		}
	}

	unrelated := []string{
		"",
		"Error: You've reached your 5-hour usage limit.",
		"Tests failed: 12 assertions",
		"Implemented refresh token rotation endpoint in internal/server/routes_auth.go",
	}
	for _, raw := range unrelated {
		if IsAuthRefusal(raw) {
			t.Fatalf("did not expect auth refusal for %q", raw)
		}
	}
}

func TestRecordProviderAuthRequiredMarksAccountLoginRequired(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p, err := CreateProviderAccount("owner", "codex")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := ProviderAccountHome("owner", p.ID)
	_ = os.MkdirAll(CodexHome(home), 0700)
	_ = os.WriteFile(filepath.Join(CodexHome(home), "auth.json"), []byte(`{"token":"x"}`), 0600)

	retry := time.Now().Add(72 * time.Hour).UTC()
	p.State = "verified"
	p.QuotaRetryAt = &retry
	p.ModelCooldowns = map[string]time.Time{"": retry}
	if err := saveProviderAccount(p); err != nil {
		t.Fatal(err)
	}
	if err := RecordProviderAuthRequired("owner", p.ID, ""); err != nil {
		t.Fatal(err)
	}
	updated, err := GetProviderAccount("owner", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.State != "login_required" {
		t.Fatalf("state = %q, want login_required", updated.State)
	}
	if updated.VerifiedAt != nil {
		t.Fatalf("expected VerifiedAt cleared, got %v", updated.VerifiedAt)
	}
	if updated.Message == "" {
		t.Fatal("expected descriptive login_required message")
	}
	// A login-required account must not keep advertising the old capacity
	// retry — sign-in, not quota, is what blocks it now.
	if updated.QuotaRetryAt != nil {
		t.Fatalf("expected stale quota retry cleared, got %v", updated.QuotaRetryAt)
	}
	if _, kept := updated.ModelCooldowns[""]; kept {
		t.Fatal("expected the auto-route cooldown cleared with the retry")
	}
}
