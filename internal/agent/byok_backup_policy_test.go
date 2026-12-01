package agent

import (
	"testing"
)

// The backup checkbox was a one-way door for every API-key brain: it could be
// switched off but never on again, because the setter demanded an agent binding
// that API-key brains do not have. An owner who turned it off could not undo it,
// and the failure surfaced as "Account connection does not match its agent".
func TestBYOKBrainCanToggleBackupBothWays(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	// Mirror the real connect flow: the account is materialised, then its own key
	// is stored on it.
	enc, err := EncryptCredential("sk-live")
	if err != nil {
		t.Fatal(err)
	}
	brain.EncryptedAPIKey = enc
	brain.BaseURL = "https://gateway.example.com/v1"
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	if brain.AgentID != "" || brain.ConnectionID != "" {
		t.Fatalf("an API-key brain has no persona binding: agent=%q conn=%q", brain.AgentID, brain.ConnectionID)
	}
	for _, want := range []bool{false, true, false, true} {
		updated, err := SetProviderAccountFailover("owner", brain.ID, want)
		if err != nil {
			t.Fatalf("setting backup=%v failed: %v", want, err)
		}
		if updated.AllowFailover != want {
			t.Fatalf("backup=%v stored as %v", want, updated.AllowFailover)
		}
		reloaded, err := GetProviderAccount("owner", brain.ID)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.AllowFailover != want {
			t.Fatalf("backup=%v did not persist", want)
		}
	}
}

// A new brain must be usable without the owner finding a checkbox. Both policies
// default on; the per-turn refusal rules decide what must not fail over.
func TestNewBYOKBrainDefaultsToBackupAndModelFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Fresh", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := EncryptCredential("sk-fresh")
	if err != nil {
		t.Fatal(err)
	}
	brain.EncryptedAPIKey = enc
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	if !brain.AllowFailover {
		t.Fatal("a new brain should be usable as a backup by default")
	}
	if !brain.AllowModelFallback {
		t.Fatal("a new brain should switch model by default")
	}
	reloaded, err := GetProviderAccount("owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.AllowFailover || !reloaded.AllowModelFallback {
		t.Fatalf("defaults did not persist: failover=%v fallback=%v", reloaded.AllowFailover, reloaded.AllowModelFallback)
	}
}

// A brain with no credential must not claim backup duty: it cannot answer at all.
func TestBackupStillRequiresCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Empty", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	brain.CredentialsPresent = false
	brain.EncryptedAPIKey = ""
	if err := saveProviderAccount(brain); err != nil {
		t.Fatal(err)
	}
	if _, err := SetProviderAccountFailover("owner", brain.ID, true); err == nil {
		t.Fatal("a brain without a credential should not become a backup")
	}
	if _, err := SetProviderAccountFailover("owner", brain.ID, false); err != nil {
		t.Fatalf("turning backup off must always work: %v", err)
	}
}
