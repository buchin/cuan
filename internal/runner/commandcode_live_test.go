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

// realHome is the machine's real HOME captured at package init, before any test
// isolates HOME. It is where the developer's CommandCode sign-in lives.
var realHome = os.Getenv("HOME")

// liveCommandCodeSignIn returns the machine's real CommandCode sign-in, or skips.
// These tests drive the REAL CLI through the runner path a claimed task uses, so
// they only run when explicitly enabled: they prove the brain does real work,
// not just that its argv is right.
func liveCommandCodeSignIn(t *testing.T) string {
	t.Helper()
	if os.Getenv("CUAN_LIVE_COMMANDCODE") != "1" {
		t.Skip("set CUAN_LIVE_COMMANDCODE=1 to run the live CommandCode brain test")
	}
	if !agent.DefaultBinaryManager().DetectHarness(agent.HarnessCommandCode).Installed {
		t.Skip("CommandCode CLI is not installed")
	}
	source, err := os.ReadFile(agent.CommandCodeAuthFilePath(realHome))
	if err != nil {
		t.Skipf("no real CommandCode sign-in to seed the brain: %v", err)
	}
	return string(source)
}

func seedCommandCodeBrain(t *testing.T, owner string) (*agent.ProviderAccount, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	authJSON := liveCommandCodeSignIn(t)
	account, err := agent.EnsureCommandCodeAccount(owner, "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	home, err := agent.ProviderAccountHome(owner, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent.CommandCodeAuthFilePath(home), []byte(authJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.VerifyProviderAccount(context.Background(), owner, account.ID); err != nil {
		t.Fatal(err)
	}
	return account, home
}

// A claimed task must run through executeWithBrains and actually write its work
// product, proving the CommandCode brain executes a task to completion.
func TestLiveCommandCodeBrainExecutesClaimedTask(t *testing.T) {
	owner := "live-cc-task"
	_, _ = seedCommandCodeBrain(t, owner)

	workDir := t.TempDir()
	r := NewRunner(&config.Config{RunnerID: "live-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	tk := &task.Task{ID: "live-task", Title: "Live CommandCode task", Instructions: "write a proof file"}
	att := &task.TaskAttempt{ID: "live-attempt"}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var count int64
	res, err := r.executeWithBrains(ctx, ClaimTaskResponse{OwnerID: owner}, tk, att,
		"Create a file named proof.txt in the current directory containing exactly the word DONE. Then stop.",
		workDir, map[string]string{}, 3*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeWithBrains failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("CommandCode brain did not finish the task: %+v", res)
	}
	proof, readErr := os.ReadFile(filepath.Join(workDir, "proof.txt"))
	if readErr != nil {
		t.Fatalf("the CommandCode brain did no work (proof.txt missing): %v\noutput=%s", readErr, res.Stdout)
	}
	if !strings.Contains(string(proof), "DONE") {
		t.Fatalf("proof.txt has unexpected content: %q", proof)
	}
}
