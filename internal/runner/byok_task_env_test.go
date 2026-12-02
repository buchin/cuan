package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// A BYOK Claude brain must start its background task carrying the brain's own
// endpoint, key and model. Without this the harness ran with no ANTHROPIC_*
// credentials at all and fell back to whatever account the HOME held — BYOK
// working in chat while tasks silently used the wrong account.
func TestBYOKClaudeBrainTaskCarriesCustomEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUAN_CONFIG_HOME", home)
	binDir := t.TempDir()
	recorded := filepath.Join(t.TempDir(), "env.txt")
	script := "#!/bin/sh\nenv > " + recorded + "\necho done\n"
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	store := agent.DefaultAIProviderStore()
	enc, err := agent.EncryptCredential("sk-ant-byok-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderAnthropic,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "https://proxy.example.test",
		DefaultModel:    "claude-sonnet-x",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	brain, err := agent.EnsureBYOKProviderAccount("owner", agent.ProviderAnthropic, "Claude BYOK", "claude-sonnet-x")
	if err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	var count int64
	res, err := r.executeBrainTask(context.Background(), brain,
		ClaimTaskResponse{OwnerID: "owner"},
		&task.Task{ID: "task_byok_claude", Title: "BYOK claude", Instructions: "say hi"},
		&task.TaskAttempt{ID: "attempt_byok_claude"},
		"Do the work", t.TempDir(), map[string]string{"HOME": home}, 2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeBrainTask failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}

	raw, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatalf("the harness did not run: %v", err)
	}
	env := string(raw)
	for _, want := range []string{
		"ANTHROPIC_BASE_URL=https://proxy.example.test",
		"ANTHROPIC_API_KEY=sk-ant-byok-fixture",
		"ANTHROPIC_MODEL=claude-sonnet-x",
	} {
		if !strings.Contains(env, want) {
			t.Errorf("task did not receive %q\n--- env ---\n%s", want, env)
		}
	}
}

// A Grok brain must run its CLI for a task, not the tool-less HTTP completion.
// Without a grok case it fell through to a text-only client that cannot edit
// files or report completion. The CLI must also receive the custom endpoint.
func TestGrokBrainTaskRunsCLIWithCustomEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CUAN_CONFIG_HOME", home)
	binDir := t.TempDir()
	recorded := filepath.Join(t.TempDir(), "grok.txt")
	script := "#!/bin/sh\nprintf 'ARGS:%s\\n' \"$*\" > " + recorded + "\nenv >> " + recorded + "\necho done\n"
	if err := os.WriteFile(filepath.Join(binDir, "grok"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	store := agent.DefaultAIProviderStore()
	enc, err := agent.EncryptCredential("xai-byok-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderXAI,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "https://proxy.example.test/v1",
		DefaultModel:    "grok-fixture",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}
	brain, err := agent.EnsureBYOKProviderAccount("owner", agent.ProviderXAI, "Grok BYOK", "grok-fixture")
	if err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	var count int64
	res, err := r.executeBrainTask(context.Background(), brain,
		ClaimTaskResponse{OwnerID: "owner"},
		&task.Task{ID: "task_byok_grok", Title: "BYOK grok", Instructions: "say hi"},
		&task.TaskAttempt{ID: "attempt_byok_grok"},
		"Do the work", t.TempDir(), map[string]string{"HOME": home}, 2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeBrainTask failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}

	raw, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatalf("the grok CLI did not run: %v", err)
	}
	out := string(raw)
	if !strings.Contains(out, "ARGS:") || !strings.Contains(out, "--prompt") {
		t.Fatalf("grok was not launched with its prompt flag:\n%s", out)
	}
	if !strings.Contains(out, "CUSTOM_API_KEY=xai-byok-fixture") {
		t.Errorf("grok did not receive the custom key:\n%s", out)
	}
	if !strings.Contains(out, "GROK_HOME=") {
		t.Errorf("grok did not receive an isolated GROK_HOME:\n%s", out)
	}
}

// A subscription brain keeps its credential in its own HOME; the store's key
// belongs to a different account and must never be injected over it.
func TestSubscriptionBrainTaskGetsNoStoreKey(t *testing.T) {
	// Isolate the provider store: another test in this package stores a key, and
	// this test is about the case where no store key exists at all.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_CONFIG_HOME", t.TempDir())
	env := map[string]string{"HOME": t.TempDir()}
	prepareCustomHarnessBrainEnv("claude", &agent.ProviderAccount{ID: "acct_sub", Provider: "anthropic"}, env)
	if _, ok := env["ANTHROPIC_API_KEY"]; ok {
		t.Fatalf("a store key was injected without one being stored: %+v", env)
	}
}
