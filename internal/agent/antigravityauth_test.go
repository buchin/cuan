package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestIsAntigravityLoggedIn(t *testing.T) {
	tempHome := t.TempDir()

	// Initially not logged in
	if IsAntigravityLoggedInInDir(tempHome) {
		t.Fatal("expected IsAntigravityLoggedIn to return false for empty dir")
	}

	// Create fake credentials
	credDir := AntigravityConfigDirPath(tempHome)
	_ = os.MkdirAll(credDir, 0700)
	credFile := AntigravityCredentialsFilePath(tempHome)

	fakeToken := `{"auth_method":"oauth","id_token":"mock-id-token-123456","token":"mock-access-token-123456"}`
	if err := os.WriteFile(credFile, []byte(fakeToken), 0600); err != nil {
		t.Fatalf("failed to write fake token: %v", err)
	}

	if !IsAntigravityLoggedInInDir(tempHome) {
		t.Fatal("expected IsAntigravityLoggedIn to return true after writing token")
	}

	// Check with status helper
	status := GetAntigravityAuthStatus()
	if status["harness"] != "agy" {
		t.Fatalf("expected harness agy, got %v", status["harness"])
	}
}

// A saved model id can outlive the CLI catalog: agy starts rejecting an id the
// release dropped ("not recognized as a known model"). The account, its
// credentials and the provider are still fine, so readiness must be probed
// again on the provider default instead of reporting an outage — otherwise a
// working brain is removed from the pool for a stale preference.
func TestVerifyAntigravityProfileFallsBackWhenSavedModelIsUnknown(t *testing.T) {
	tempHome := t.TempDir()
	credDir := AntigravityConfigDirPath(tempHome)
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}
	token := `{"auth_method":"oauth","id_token":"mock-id-token-123456","token":"mock-access-token-123456"}`
	if err := os.WriteFile(AntigravityCredentialsFilePath(tempHome), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	// Reject the retired id exactly as the real CLI does, answer anything else.
	script := `#!/bin/sh
for a in "$@"; do
  if [ "$a" = "gemini-3.8-flash-medium" ]; then
    echo 'error: invalid model selection: model gemini-3.8-flash-medium is not recognized as a known model or custom model in settings' >&2
    exit 1
  fi
  if [ "$a" = "--model" ]; then shift; fi
done
echo CUAN_AUTH_OK
`
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	if err := VerifyAntigravityProfile(context.Background(), tempHome, "gemini-3.8-flash-medium"); err != nil {
		t.Fatalf("a stale model id was reported as a provider outage: %v", err)
	}
}
