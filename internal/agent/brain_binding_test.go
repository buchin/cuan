package agent

import (
	"errors"
	"os"
	"testing"
)

// A saved API-key brain can be materialised after the agent connection was
// created, leaving it unbound. Production hit exactly this: byok_opencode was
// verified and had credentials, agent_opencode pointed at a plain conn_ id, and
// ProviderAccountForConnection returned "not found". The claim then carried no
// brain and the task ran on another harness. The binding must be recoverable
// from the records themselves, and doing it twice must not change anything.
func TestEnsureAgentBrainBindingBindsSingleUnboundBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner-a", ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	// Persist a credential on the brain itself, as the connect flow does; the
	// binding writer refuses an account that has not signed in.
	brain.EncryptedAPIKey = "fixture-only-credential"
	if err := saveProviderAccount(brain); err != nil {
		t.Fatal(err)
	}
	if brain.AgentID != "" || brain.ConnectionID != "" {
		t.Fatalf("fixture brain should start unbound, got agent=%q conn=%q", brain.AgentID, brain.ConnectionID)
	}

	// The production connection is a plain conn_ id: an OpenCode agent created
	// through the subscription branch never got the conn_profile_ prefix.
	bound, err := EnsureAgentBrainBinding("owner-a", "agent_opencode", "conn_3d124d8b", ProviderOpenCode)
	if err != nil {
		t.Fatalf("a single unbound brain must be resolvable: %v", err)
	}
	if bound == nil || bound.ID != brain.ID || bound.AgentID != "agent_opencode" || bound.ConnectionID != "conn_3d124d8b" {
		t.Fatalf("binding was not persisted: %+v", bound)
	}

	// Idempotent: a second resolution returns the same brain and writes nothing
	// that would duplicate or steal the binding.
	again, err := EnsureAgentBrainBinding("owner-a", "agent_opencode", "conn_3d124d8b", ProviderOpenCode)
	if err != nil || again == nil || again.ID != brain.ID {
		t.Fatalf("second resolution changed the binding: %+v %v", again, err)
	}
	resolved, err := ProviderAccountForConnection("owner-a", "agent_opencode", "conn_3d124d8b")
	if err != nil || resolved.ID != brain.ID {
		t.Fatalf("claim path cannot see the binding: %+v %v", resolved, err)
	}
}

// Two unbound brains of the same harness cannot be assigned by guessing. A
// silent pick would recreate the original bug: work running on an account the
// owner never chose for this agent.
func TestEnsureAgentBrainBindingRefusesAmbiguousBrains(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := EnsureBYOKProviderAccount("owner-a", ProviderOpenCode, "OpenCode", "model-a"); err != nil {
		t.Fatal(err)
	}
	second, err := EnsureBYOKProviderAccount("owner-a", ProviderOpenCode, "OpenCode Kedua", "model-b")
	if err != nil {
		t.Fatal(err)
	}
	// Both brains hold a real credential, so the only reason to refuse is the
	// ambiguity itself, not a missing sign-in.
	for _, id := range []string{"byok_opencode", second.ID} {
		b, err := GetProviderAccount("owner-a", id)
		if err != nil {
			t.Fatal(err)
		}
		b.EncryptedAPIKey = "fixture-only-credential"
		if err := saveProviderAccount(b); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := EnsureAgentBrainBinding("owner-a", "agent_opencode", "conn_other", ProviderOpenCode); !errors.Is(err, ErrBrainBindingIncomplete) {
		t.Fatalf("ambiguous brains must fail closed, got %v", err)
	}
	if _, err := ProviderAccountForConnection("owner-a", "agent_opencode", "conn_other"); err == nil {
		t.Fatal("an ambiguous resolution must not bind a brain")
	}
}

// An OpenCode agent must never be bound to an Antigravity brain just because it
// is the only free one. That cross-provider bind is what let an OpenCode task
// execute inside the owner's Google account.
func TestEnsureAgentBrainBindingNeverCrossesHarness(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := EnsureBYOKProviderAccount("owner-a", "antigravity", "Antigravity", "gemini-3"); err != nil {
		t.Fatal(err)
	}
	// The agy brain is genuinely usable; the reason an OpenCode agent must not
	// adopt it is the harness boundary, not a missing sign-in.
	home, err := ProviderAccountHome("owner-a", "byok_antigravity")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(AntigravityConfigDirPath(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AntigravityCredentialsFilePath(home), []byte(`{"access_token":"fixture-only-not-a-real-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureAgentBrainBinding("owner-a", "agent_opencode", "conn_opencode", ProviderOpenCode); !errors.Is(err, ErrBrainBindingIncomplete) {
		t.Fatalf("opencode must not adopt an agy brain, got %v", err)
	}
}

// Every provider the platform considers runnable must have exactly one harness
// that can execute it. Routing, launch and the runner all derive their answer
// from HarnessForProvider; an unmapped provider used to fall through the switch
// and get handed to an unrelated CLI.
func TestEveryRunnableProviderMapsToAHarness(t *testing.T) {
	for _, provider := range []string{
		ProviderAnthropic, "claude", ProviderOpenAI, "codex", ProviderGrok, "xai",
		ProviderOpenCode, ProviderCommandCode, "agy", "antigravity", "google", "gemini",
	} {
		if !ProviderCanRunTasks(provider) {
			t.Fatalf("%q is expected to run tasks", provider)
		}
		if HarnessForProvider(provider) == "" {
			t.Fatalf("provider %q runs tasks but has no harness", provider)
		}
	}
	if HarnessForProvider("deepseek") != "" {
		t.Fatal("an API-only provider must not claim a harness")
	}
}
