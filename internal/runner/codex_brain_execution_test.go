package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestCodexTaskPTYAcceptsSteeringAndStopsOnSavedReport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "ambient")
	t.Setenv("CODEX_HOME", "/other-account")
	cli := filepath.Join(home, "codex")
	script := `#!/bin/sh
[ -t 0 ] && [ -z "$OPENAI_API_KEY" ] && [ "$CODEX_HOME" = "$HOME/.codex" ] || exit 1
previous=
modules=0
objects=0
checksums=0
for arg do
  if [ "$previous" = "--add-dir" ]; then
    case "$arg" in
      "$GOMODCACHE") modules=$((modules + 1));;
      "$GOCACHE") objects=$((objects + 1));;
      "$GOPATH/pkg/sumdb") checksums=$((checksums + 1));;
      *) exit 4;;
    esac
  fi
  if [ "$previous" = "--sandbox" ]; then [ "$arg" = workspace-write ] || exit 5; fi
  previous=$arg
done
[ "$modules" = 1 ] && [ "$objects" = 1 ] && [ "$checksums" = 1 ] || exit 6
for last do :; done
/bin/cat "${last##* }" > received-prompt.txt || exit 2
read direction || exit 3
printf '%s' "$direction" > report-ready
/bin/sleep 30
`
	if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	original := detectHarnessBinary
	t.Cleanup(func() { detectHarnessBinary = original })
	detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
		return agent.HarnessBinaryStatus{Installed: harness == agent.HarnessCodex, Path: cli}
	}

	dir := t.TempDir()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/report" {
			if req.Header.Get("Authorization") != "Bearer fixture-capability" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if direction, _ := os.ReadFile(filepath.Join(dir, "report-ready")); string(direction) == "continue approved work" {
				fmt.Fprint(w, `{"summary":"approved work continued","complete_note":"fixture verified","activities":[{"attempt_id":"attempt_codex_pty","activity_type":"agent_report","new_status":"review"}]}`)
				return
			}
		}
		fmt.Fprint(w, "{}")
	}))
	defer api.Close()
	r := NewRunner(&config.Config{RunnerID: "test-runner", RunnerServerURL: api.URL}, nil)

	prompt := strings.Repeat("approved scope\n", 15000)
	brain := &agent.ProviderAccount{ID: "acct_codex", Provider: "openai", ModelID: "chosen-model"}
	harness, interactive := interactiveHarnessForBrain(brain, prompt, dir)
	if !interactive || !harness.Codex {
		t.Fatal("an installed Codex brain must get a task PTY")
	}
	env := map[string]string{"HOME": home, "CODEX_HOME": "/other-account", "OPENAI_API_KEY": "ambient"}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cacheEnv, err := managedGoBuildEnvironment(dir, t.TempDir(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range cacheEnv {
		env[key] = value
	}
	if key, _, err := prepareCodexTaskEnv(brain, env); err != nil || key != "" {
		t.Fatalf("expected an isolated subscription profile: %v", err)
	}
	taskRecord := &task.Task{ID: "task_codex_pty", Title: "Approved scope"}
	attempt := &task.TaskAttempt{ID: "attempt_codex_pty"}
	active := &activeAttempt{}
	r.activeAttempts[attempt.ID] = active
	claim := ClaimTaskResponse{
		Task: taskRecord, Attempt: attempt,
		TaskAgent:         &TaskAgentCapability{API: api.URL + "/report", Token: "fixture-capability"},
		PublicationLimits: executionpolicy.PublicationPolicy{ReadOnlyRepository: true},
		managedGoBuildEnv: cacheEnv,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	type outcome struct {
		result *agent.ExecutionResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		var count int64
		result, err := r.executeHarnessInPTY(ctx, claim, taskRecord, attempt, prompt, dir, env, 12*time.Second, &count, harness)
		done <- outcome{result, err}
	}()

	var steer func(string) error
	for steer == nil {
		r.mu.Lock()
		steer = active.steerFunc
		r.mu.Unlock()
		select {
		case outcome := <-done:
			t.Fatalf("terminal exited before it could be steered: %+v %v", outcome.result, outcome.err)
		case <-ctx.Done():
			t.Fatal("PTY did not register steering")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := steer("continue approved work"); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.err != nil || result.result == nil || result.result.Status != "SUCCESS" {
		t.Fatalf("PTY did not finish from its saved final report: %+v %v", result.result, result.err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "received-prompt.txt")); err != nil || string(data) != prompt {
		t.Fatalf("approved instructions were not retained: %d bytes, %v", len(data), err)
	}
}
