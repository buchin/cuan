package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A hosted Cuan cannot finish CommandCode's browser sign-in (the provider accepts
// only a localhost callback), so it drives the CLI's own login with the user's
// API key instead. This runs the REAL CLI in a PTY against an isolated brain HOME
// and asserts a genuine sign-in lands there — the exact chain the Add Brain modal
// uses for a key. Skipped unless a real key is provided.
func TestCommandCodeLoginAcceptsPastedAPIKey(t *testing.T) {
	key := os.Getenv("CUAN_COMMANDCODE_API_KEY")
	if key == "" {
		t.Skip("set CUAN_COMMANDCODE_API_KEY to exercise the real key-paste login")
	}
	if _, err := commandCodeLookPath(); err != nil {
		t.Skip("CommandCode CLI is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	s := StartCommandCodeAuth("owner-key")
	if s.AuthURL == "" {
		t.Skipf("login did not start on this host: %q", s.Message)
	}
	brainHome, err := ProviderAccountHome("owner-key", s.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if IsCommandCodeLoggedInInDir(brainHome) {
		t.Fatal("brain must start signed out")
	}

	done, err := CompleteCommandCodeAuthWithKey(s.ID, "owner-key", key)
	if err != nil {
		t.Fatalf("key-paste login failed: %v", err)
	}
	if !done.Verified {
		t.Fatalf("sign-in was not verified: %q", done.Message)
	}
	if !IsCommandCodeLoggedInInDir(brainHome) {
		t.Fatal("verified but the brain HOME holds no sign-in")
	}

	// The written sign-in must itself authenticate a headless CLI call.
	raw, err := os.ReadFile(CommandCodeAuthFilePath(brainHome))
	if err != nil {
		t.Fatal(err)
	}
	var cred struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.Unmarshal(raw, &cred); err != nil || cred.APIKey == "" {
		t.Fatalf("sign-in file has no apiKey: %v", err)
	}
	if _, err := os.Stat(filepath.Join(brainHome, ".commandcode", "auth.json")); err != nil {
		t.Fatal(err)
	}
}
