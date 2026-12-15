package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

func initTestGitWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	return dir
}

func writeFakeCodexAccount(t *testing.T, owner, model string, allowFailover bool) *agent.ProviderAccount {
	t.Helper()
	p, err := agent.SaveCodexSubscription(owner, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"tok","refresh_token":"ref"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.UpdateProviderAccountSettings(owner, p.ID, "OpenAI (Codex)", model); err != nil {
		t.Fatal(err)
	}
	updated, err := agent.SetProviderAccountFailover(owner, p.ID, allowFailover)
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

// Reproduces production room 398e8a52: when a Codex account crashes on startup
// with a revoked refresh token, the runner must mark it login_required and
// fail over to the next healthy brain inside the same attempt instead of
// burning retries into the dead brain.
func TestExecuteWithBrainsAuthFailureMarksLoginRequiredAndFailsOver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brokenCodex := writeFakeCodexAccount(t, "owner", "gpt-6.2-sol", true)
	healthyBackup := writeStallBrain(t, "owner")
	if _, err := agent.SetProviderAccountFailover("owner", healthyBackup.ID, true); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	codexCallsFile := filepath.Join(t.TempDir(), "codex-calls")
	agyScript := "#!/bin/sh\n" +
		"echo \"answered:$HOME\" > \"$WORKSPACE_DIR/result.txt\"\n" +
		"exit 0\n"
	codexScript := "#!/bin/sh\n" +
		"printf 'x' >> \"" + codexCallsFile + "\"\n" +
		"echo 'Error: account/read failed: Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again. (code -32603)'\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(agyScript), 0700); err != nil {
		t.Fatal(err)
	}
	codexBin := filepath.Join(bin, "codex")
	if err := os.WriteFile(codexBin, []byte(codexScript), 0700); err != nil {
		t.Fatal(err)
	}
	origDetect := detectHarnessBinary
	t.Cleanup(func() { detectHarnessBinary = origDetect })
	detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
		if harness == agent.HarnessCodex {
			return agent.HarnessBinaryStatus{Installed: true, Path: codexBin}
		}
		return origDetect(harness)
	}

	ws := initTestGitWorkspace(t)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("WORKSPACE_DIR", ws)

	server := stallLogSink(t)
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	claim := ClaimTaskResponse{OwnerID: "owner", AssignedAccountID: brokenCodex.ID}
	tRecord := &task.Task{ID: "task_auth_failover", Title: "Fix button"}
	att := &task.TaskAttempt{ID: "att_auth_failover"}
	var count int64

	res, err := r.executeWithBrains(context.Background(), claim, tRecord, att, "Approved prompt", ws, map[string]string{"WORKSPACE_DIR": ws}, 30*time.Second, &count)
	if err != nil {
		t.Fatalf("executeWithBrains error: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("expected failover to succeed on healthy backup, got %+v", res)
	}
	codexCalls, _ := os.ReadFile(codexCallsFile)
	if string(codexCalls) != "x" {
		t.Fatalf("expected codex binary to be invoked once, got %q", string(codexCalls))
	}
	updated, err := agent.GetProviderAccount("owner", brokenCodex.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.State != "login_required" {
		t.Fatalf("broken codex state = %q, want login_required", updated.State)
	}
	resultBytes, err := os.ReadFile(filepath.Join(ws, "result.txt"))
	if err != nil {
		t.Fatalf("healthy backup did not execute: %v", err)
	}
	backupHome, _ := agent.ProviderAccountHome("owner", healthyBackup.ID)
	if !strings.Contains(string(resultBytes), backupHome) {
		t.Fatalf("expected healthy backup %s to execute, got %q", backupHome, string(resultBytes))
	}
}

// Even when the workspace already contains uncommitted edits from prior work,
// a route that exits immediately without touching the repo must be cooled down
// and failed over to the next healthy brain.
func TestExecuteWithBrainsFastCrashWithPriorEditsCoolsDownAndFailsOver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	crashingCodex := writeFakeCodexAccount(t, "owner", "gpt-6.2-sol", true)
	healthyBackup := writeStallBrain(t, "owner")
	if _, err := agent.SetProviderAccountFailover("owner", healthyBackup.ID, true); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	codexCallsFile := filepath.Join(t.TempDir(), "codex-calls")
	agyScript := "#!/bin/sh\n" +
		"echo 'finished' >> \"$WORKSPACE_DIR/README.md\"\n" +
		"exit 0\n"
	codexScript := "#!/bin/sh\n" +
		"printf 'x' >> \"" + codexCallsFile + "\"\n" +
		"echo '_ OpenAI Codex loading'\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(agyScript), 0700); err != nil {
		t.Fatal(err)
	}
	codexBin := filepath.Join(bin, "codex")
	if err := os.WriteFile(codexBin, []byte(codexScript), 0700); err != nil {
		t.Fatal(err)
	}
	origDetect := detectHarnessBinary
	t.Cleanup(func() { detectHarnessBinary = origDetect })
	detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
		if harness == agent.HarnessCodex {
			return agent.HarnessBinaryStatus{Installed: true, Path: codexBin}
		}
		return origDetect(harness)
	}

	ws := initTestGitWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("prior uncommitted edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("WORKSPACE_DIR", ws)

	server := stallLogSink(t)
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	claim := ClaimTaskResponse{OwnerID: "owner", AssignedAccountID: crashingCodex.ID}
	tRecord := &task.Task{ID: "task_fast_crash", Title: "Fix button"}
	att := &task.TaskAttempt{ID: "att_fast_crash"}
	var count int64

	res, err := r.executeWithBrains(context.Background(), claim, tRecord, att, "Approved prompt", ws, map[string]string{"WORKSPACE_DIR": ws}, 30*time.Second, &count)
	if err != nil {
		t.Fatalf("executeWithBrains error: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("expected failover to healthy backup %s, got %+v", healthyBackup.ID, res)
	}
	codexCalls, _ := os.ReadFile(codexCallsFile)
	if string(codexCalls) != "x" {
		t.Fatalf("expected crashing codex binary to be invoked once, got %q", string(codexCalls))
	}
	savedCodex, err := agent.GetProviderAccount("owner", crashingCodex.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !time.Now().Before(savedCodex.ModelCooldowns["gpt-6.2-sol"]) {
		t.Fatalf("expected crashing codex model to be cooled down, got %+v (state=%q msg=%q)", savedCodex.ModelCooldowns, savedCodex.State, savedCodex.Message)
	}
}
