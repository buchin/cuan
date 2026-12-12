package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// A CommandCode subscription signs in through the CLI, which writes auth.json
// into the brain's own HOME. The account read path must treat that as a real
// credential so the pool can lease it; judging it by a BYOK store key marked a
// signed-in brain login_required and kept it out of the pool.
func TestCommandCodeAccountReadsCredentialFromHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := "owner-cc-home"
	a, err := EnsureCommandCodeAccount(owner, "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	if a.Provider != ProviderCommandCode {
		t.Fatalf("expected commandcode brain, got %q", a.Provider)
	}
	home, err := ProviderAccountHome(owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Before sign-in the brain is not runnable.
	if got, _ := GetProviderAccount(owner, a.ID); got.CredentialsPresent || got.State != "login_required" {
		t.Fatalf("fresh brain must be login_required, got %#v", got)
	}
	// The CLI writes exactly this into $HOME/.commandcode/auth.json after login.
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CommandCodeAuthFilePath(home), []byte(`{"apiKey":"user_fixture_key_1234567890","userId":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := GetProviderAccount(owner, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CredentialsPresent || got.State != "verified" {
		t.Fatalf("signed-in brain must be runnable, got %#v", got)
	}

	if got.AccountIdentifier != "fixture" || got.Email != "" {
		t.Fatalf("expected the account's user ID, got %q and email %q", got.AccountIdentifier, got.Email)
	}

	// A brain with a CLI sign-in is a candidate the pool can lease.
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	homeDir, brain, release, leaseErr := LeaseSpecificBrain(owner, a.ID)
	if leaseErr != nil || brain == nil {
		t.Fatalf("pool could not lease the signed-in CommandCode brain: %v", leaseErr)
	}
	defer release()
	if homeDir != home {
		t.Fatalf("lease returned home %q, want the brain's own %q", homeDir, home)
	}

	// The project terminal leases via the project pool, which must also see the
	// signed-in CommandCode brain and use its own HOME.
	projectHome, projectBrain, projectRelease, projectErr := LeaseHealthyBrainForProject(owner, "proj-cc", nil)
	if projectErr != nil || projectBrain == nil {
		t.Fatalf("project pool could not lease the CommandCode brain: %v", projectErr)
	}
	defer projectRelease()
	if projectBrain.ID != a.ID {
		t.Fatalf("project terminal leased %s instead of the CommandCode brain", projectBrain.ID)
	}
	if projectHome != home {
		t.Fatalf("project terminal used home %q, want the brain's own %q", projectHome, home)
	}
}

// Connecting twice with the same identity must reuse the same CommandCode
// brain: spawning a new account each retry would abandon a completed sign-in
// and split the brain across homes. A reconnect that only changes the model
// still edits the same brain.
func TestEnsureCommandCodeAccountReusesBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	first, err := EnsureCommandCodeAccount("owner-reuse", "CommandCode", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureCommandCodeAccount("owner-reuse", "", "google/gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("reconnect created a second CommandCode brain: %q vs %q", first.ID, second.ID)
	}
	if second.ModelID != "google/gemini-4-neon" {
		t.Fatalf("reconnect did not update the model: %q", second.ModelID)
	}
	// And the first brain now carries that model too — it is the same brain.
	reloaded, err := GetProviderAccount("owner-reuse", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ModelID != "google/gemini-4-neon" {
		t.Fatalf("reconnect did not persist the model on the shared brain: %q", reloaded.ModelID)
	}
}
