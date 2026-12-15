package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// An OpenCode brain is a real harness with workspace tools. The runner must run
// that CLI against the brain's own endpoint; a raw BYOK completion cannot write
// files, so it emitted tool markup as text and finished without a task report.
func TestExecuteBrainTaskRunsOpenCodeHarness(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	recordedArgs := filepath.Join(home, "opencode-args.txt")
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(binDir, "opencode")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + recordedArgs + "\"\nprintf 'OPENCODE_CONFIG=%s\\n' \"$OPENCODE_CONFIG\" >> \"" + recordedArgs + "\"\necho \"done via opencode harness\"\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	store := agent.DefaultAIProviderStore()
	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "https://router.example.test/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	brain, err := agent.EnsureBYOKProviderAccount("owner", agent.ProviderOpenCode, "kiro", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)

	workDir := t.TempDir()
	tk := &task.Task{ID: "task_opencode", Title: "OpenCode smoke", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_opencode"}

	var count int64
	res, err := r.executeBrainTask(context.Background(),
		brain,
		ClaimTaskResponse{OwnerID: "owner"},
		tk, att,
		"Do the work", workDir,
		map[string]string{"HOME": home},
		2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeBrainTask failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Stdout, "done via opencode harness") {
		t.Fatalf("runner did not return the harness output: %q", res.Stdout)
	}

	recorded, err := os.ReadFile(recordedArgs)
	if err != nil {
		t.Fatalf("the runner did not execute the opencode harness: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(recorded)), "\n")
	if len(lines) < 3 || lines[0] != "run" || lines[1] != "--standalone" || lines[2] != "Do the work" {
		t.Fatalf("runner must invoke `opencode run --standalone <prompt>`, got %v", lines)
	}
	configPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	if !strings.Contains(string(recorded), "OPENCODE_CONFIG="+configPath) {
		t.Fatalf("runner did not point the harness at the brain config: %v", lines)
	}
	rawConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("runner did not prepare the brain config: %v", err)
	}
	var cfg struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(rawConfig, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "kiro/deepseek-flash" {
		t.Fatalf("brain config must select the chosen model, got %q", cfg.Model)
	}
}

// A BYOK brain with no installed harness still runs through the universal
// provider and returns the answer as the task result.
func TestExecuteBrainTaskFallsBackToBYOKHTTP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var gotAuth, gotModel, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotModel = req.Model
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"done via byok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	store := agent.DefaultAIProviderStore()
	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderDeepSeek,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         srv.URL + "/v1",
		DefaultModel:    "deepseek-chat",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	// DeepSeek has no agent runtime, so it can no longer become a brain at all.
	// A record seeded by an older build still reaches executeBrainTask, and the
	// runner must refuse it loudly instead of falling back to a text-only
	// completion that reports success while being unable to do the work.
	if _, err := agent.EnsureBYOKProviderAccount("owner", agent.ProviderDeepSeek, "DeepSeek", "deepseek-chat"); err == nil {
		t.Fatal("an endpoint-only provider must not become a new brain")
	}
	brain := agent.SeedLegacyBYOKAccountForTest("owner", agent.ProviderDeepSeek, "DeepSeek", "deepseek-chat")

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)

	tk := &task.Task{ID: "task_byok", Title: "BYOK smoke", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_byok"}

	var count int64
	res, err := r.executeBrainTask(context.Background(),
		brain,
		ClaimTaskResponse{OwnerID: "owner"},
		tk, att,
		"Do the work", t.TempDir(),
		map[string]string{},
		2*time.Minute, &count)
	if err == nil {
		t.Fatalf("runner must refuse a brain with no agent runtime, got %+v", res)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "cannot run tasks") {
		t.Fatalf("refusal must explain that it cannot run tasks: %v", err)
	}
	if gotPath != "" {
		t.Fatalf("runner must not call the endpoint for task work, it called %q", gotPath)
	}
	_, _ = gotModel, gotAuth
}

// An OpenCode brain must not silently degrade to a non-agentic completion when
// its CLI is missing. That path writes no files and ends without a task report,
// which is precisely how the cloke attempts failed in seconds.
func TestExecuteBrainTaskFailsClosedWhenOpenCodeHarnessMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	previous := detectOpenCodeHarness
	detectOpenCodeHarness = func() agent.HarnessBinaryStatus {
		return agent.HarnessBinaryStatus{Name: agent.HarnessOpenCode, Installed: false, Source: "missing"}
	}
	t.Cleanup(func() { detectOpenCodeHarness = previous })

	brain := &agent.ProviderAccount{
		ID:       "byok_opencode",
		Label:    "OpenCode",
		Provider: agent.ProviderOpenCode,
		ModelID:  "deepseek-flash",
	}
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	tk := &task.Task{ID: "task_openDocument", Title: "OpenCode without CLI", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_openDocument"}

	var count int64
	res, err := r.executeBrainTask(context.Background(), brain,
		ClaimTaskResponse{OwnerID: "owner"}, tk, att,
		"Do the work", t.TempDir(), map[string]string{}, time.Minute, &count)
	if err == nil {
		t.Fatalf("expected a clear failure, got result %+v", res)
	}
	if !strings.Contains(err.Error(), "OpenCode CLI harness") {
		t.Fatalf("failure must name the missing harness, got %q", err)
	}
	if res != nil {
		t.Fatalf("a missing harness must not produce a fake completion result: %+v", res)
	}
}
