package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// An OpenCode BYOK brain must run work: the runner calls the user's endpoint
// with the chosen model and returns the answer as the task result.
func TestExecuteBrainTaskRunsOpenCodeBYOKBrain(t *testing.T) {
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
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"done via opencode\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	store := agent.DefaultAIProviderStore()
	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         srv.URL + "/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	brain, err := agent.EnsureBYOKProviderAccount("owner", agent.ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)

	tk := &task.Task{ID: "task_opencode", Title: "OpenCode smoke", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_opencode"}

	var count int64
	res, err := r.executeBrainTask(context.Background(),
		brain,
		ClaimTaskResponse{OwnerID: "owner"},
		tk, att,
		"Do the work", t.TempDir(),
		map[string]string{},
		2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeBrainTask failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("runner did not call the user's endpoint: %q", gotPath)
	}
	if gotAuth != "Bearer fixture-router-key" {
		t.Fatalf("runner did not authenticate with the brain key: %q", gotAuth)
	}
	if gotModel != "deepseek-flash" {
		t.Fatalf("runner did not use the chosen model: %q", gotModel)
	}
}
