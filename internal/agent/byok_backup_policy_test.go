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
	// Model switching stays off on an API-key brain until a model is named: there
	// is no catalog to resolve one from, so enabling it early would promise a
	// switch with nowhere to switch.
	if brain.AllowModelFallback {
		t.Fatal("model switching must not start enabled without a fallback model")
	}
	reloaded, err := GetProviderAccount("owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.AllowFailover || reloaded.AllowModelFallback {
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

// Enabling model switching without a model is a promise with nothing behind it:
// the provider has no catalog to resolve one from, so a quota-limited brain would
// stay in the pool with no other model to run. That state was reachable through
// the API even though the drawer blocked it.
func TestModelSwitchingRequiresANamedFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "NoFallback", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := EncryptCredential("sk-nf")
	brain.EncryptedAPIKey = enc
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	if _, err := SetProviderAccountModelFallback("owner", brain.ID, true); err == nil {
		t.Fatal("enabling model switching without a fallback model must be refused")
	}
	var err2 error
	if _, err2 = SetProviderAccountModelFallback("owner", brain.ID, false); err2 != nil {
		t.Fatalf("disabling must always work: %v", err2)
	}
	// Naming a model enables it in the same step.
	if _, err := SetProviderAccountFallbackModel("owner", brain.ID, "deepseek-pro"); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := GetProviderAccount("owner", brain.ID)
	if !reloaded.AllowModelFallback || reloaded.FallbackModelID != "deepseek-pro" {
		t.Fatalf("naming a model should enable switching: allow=%v model=%q", reloaded.AllowModelFallback, reloaded.FallbackModelID)
	}
}

// The catalog declares vision per model, and that declaration is authoritative.
// Name inference got several real models wrong: deepseek-v4-pro and the Grok
// entries matched no keyword and were treated as text-only.
func TestDeclaredVisionMatchesTheCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	DefaultCatalogCache().Invalidate("commandcode")
	t.Cleanup(func() { DefaultCatalogCache().Invalidate("commandcode") })
	cases := []struct {
		model string
		want  bool
	}{
		{"deepseek/deepseek-v4-flash-vision-exp", true},
		{"reflection/beam:free", false},
		{"deepseek/deepseek-v4-pro", false},
		{"xai/grok-4.5", false},
		{"google/gemini-3.8-flash", true},
		{"claude-sonnet-5-5", true},
	}
	for _, c := range cases {
		got, ok := DeclaredModelVision("commandcode", c.model)
		if !ok {
			t.Fatalf("%s: the catalog should know this model", c.model)
		}
		if got != c.want {
			t.Fatalf("%s: catalog says vision=%v, want %v", c.model, got, c.want)
		}
	}
	// An unknown model must report "no opinion" so callers can fall back.
	if _, ok := DeclaredModelVision("commandcode", "no-such-model"); ok {
		t.Fatal("an unknown model should not claim a declared capability")
	}
}
