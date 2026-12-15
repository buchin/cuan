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

// A CommandCode subscription brain is an "acct_" account whose CLI sign-in lives
// in its own HOME. The runner must lease that account and run the turn with that
// HOME, so a task assigned to the signed-in brain actually works - not just the
// BYOK shape.
func TestExecuteWithBrainsLeasesSubscriptionCommandCodeBrain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	owner := "owner-cc-sub"
	account, err := agent.EnsureCommandCodeAccount(owner, "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	brainHome, err := agent.ProviderAccountHome(owner, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Mark the CLI sign-in present, exactly as the login flow leaves it.
	if err := os.MkdirAll(filepath.Join(brainHome, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent.CommandCodeAuthFilePath(brainHome), []byte(`{"apiKey":"user_fixture_1234567890","userId":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.VerifyProviderAccount(context.Background(), owner, account.ID); err != nil {
		t.Fatal(err)
	}

	// A fake CLI records argv and proves it ran with the brain's own HOME.
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	recorded := filepath.Join(home, "cc-run.txt")
	script := "#!/bin/sh\nprintf 'HOME=%s\\n%s\\n' \"$HOME\" \"$*\" > \"" + recorded + "\"\necho 'commandcode did the work'\n"
	if err := os.WriteFile(filepath.Join(binDir, "commandcode"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	tk := &task.Task{ID: "task_cc_sub", Title: "CC subscription task", Instructions: "work"}
	att := &task.TaskAttempt{ID: "attempt_cc_sub"}

	var count int64
	res, err := r.executeWithBrains(context.Background(),
		ClaimTaskResponse{OwnerID: owner}, tk, att,
		"Do the work", t.TempDir(), map[string]string{}, 2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeWithBrains failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Stdout, "commandcode did the work") {
		t.Fatalf("runner did not execute the CommandCode harness: %q", res.Stdout)
	}
	out, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatalf("the harness was never run: %v", err)
	}
	content := string(out)
	if !strings.Contains(content, "HOME="+brainHome) {
		t.Fatalf("brain turn did not run with the account's own HOME: %s", content)
	}
	// The argv lands on the second line; pad with spaces so a leading flag matches.
	joined := " " + strings.Join(strings.Fields(content), " ") + " "
	// A CommandCode brain runs as a real terminal now: interactive, with the leased
	// model pinned. Print mode (-p) is what made typing impossible, so it must be
	// absent, and the account's model must be explicit rather than left to the CLI.
	for _, required := range []string{" --yolo ", " --trust ", " --max-turns 1000 ", " -m deepseek/deepseek-v4.1-flash "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("brain turn lost %q: %s", required, content)
		}
	}
	if strings.Contains(joined, " -p ") {
		t.Fatalf("a task terminal must not run in print mode: %s", content)
	}
}
