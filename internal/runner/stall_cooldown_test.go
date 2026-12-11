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

func stallLogSink(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// stallFramesScript mirrors the production AGY hang: cursor-up braille
// redraw frames of one sentence. The collector holds them as a redraw
// group, so they never credit work output and never refresh the watchdog —
// exactly the spinner-only retained logs of eliminasi att2/att3. Bytes are
// built in Go so the fixture does not depend on shell printf escapes.
func stallFramesScript() string {
	frame := string([]byte{0x1b}) + "[A" + string(rune(0x2819)) + " eliminating legacy personas..."
	return "i=0; while [ $i -lt 200 ]; do printf '" + frame + "\\r'; sleep 0.2; i=$((i+1)); done\n"
}

func writeStallBrain(t *testing.T, owner string) *agent.ProviderAccount {
	t.Helper()
	p, err := agent.CreateProviderAccount(owner, "brain")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := agent.ProviderAccountHome(owner, p.ID)
	_ = os.MkdirAll(agent.AntigravityConfigDirPath(home), 0700)
	_ = os.WriteFile(agent.AntigravityCredentialsFilePath(home), []byte("fixture-credentials-only"), 0600)
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
	raw, _ := os.ReadFile(metaPath)
	var meta map[string]any
	_ = json.Unmarshal(raw, &meta)
	meta["state"] = "unknown"
	raw, _ = json.Marshal(meta)
	if err := os.WriteFile(metaPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The CLI harness watchdog must tell a provider that hung before producing
// anything (zero-output stall: route evidence) from one that hung after real
// work (no cooldown). Production eliminasi attempts att2/att3 were the first
// kind — spinner only — and were relaunched against the same route instantly.
func TestCLIHarnessStallReportsWorkOutputPresence(t *testing.T) {
	server := stallLogSink(t)
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: server.URL}, nil)
	run := func(t *testing.T, script string) *agent.ExecutionResult {
		t.Helper()
		binDir := t.TempDir()
		fake := filepath.Join(binDir, "hung-harness")
		if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		var count int64
		start := time.Now()
		result, err := r.executeCLIHarnessWithIdle(context.Background(), "attempt_hung", fake,
			nil, t.TempDir(), map[string]string{"HOME": t.TempDir()}, 30*time.Second, time.Second, &count)
		if err != nil {
			t.Fatalf("executeCLIHarnessWithIdle failed: %v", err)
		}
		if result == nil || result.Status != "STALLED" {
			t.Fatalf("expected STALLED result, got %+v", result)
		}
		if elapsed := time.Since(start); elapsed >= 6*time.Second {
			t.Fatalf("stall detection took %s", elapsed)
		}
		return result
	}

	t.Run("silent hang has no work output", func(t *testing.T) {
		result := run(t, "#!/bin/sh\nsleep 30\n")
		if result.SawWorkOutput {
			t.Fatal("silent hang reported work output")
		}
	})
	t.Run("hang after work reports work output", func(t *testing.T) {
		result := run(t, "#!/bin/sh\necho starting-work\nsleep 30\n")
		if !result.SawWorkOutput {
			t.Fatal("hang after real output reported no work output")
		}
	})
}

// An unpinned task whose first route hangs with spinner-only output must
// bench that route and continue the same saved work on another healthy
// brain in the same attempt — the stall mirror of the quota failover.
func TestExecuteWithBrainsZeroOutputStallCoolsRouteAndFailsOver(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "2s")
	writeStallBrain(t, "owner")
	writeStallBrain(t, "owner")

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ ! -f \"$WORKSPACE_DIR/progress\" ]; then\n" +
		"  echo kept > \"$WORKSPACE_DIR/progress\"\n" +
		"  " + stallFramesScript() +
		"  sleep 30\n" +
		"else\n" +
		"  case \"$*\" in *'Continue the SAME approved task'*) echo resumed >> \"$WORKSPACE_DIR/progress\";; *) exit 9;; esac\n" +
		"  sleep 0.1\n" +
		"  exit 0\n" +
		"fi\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := stallLogSink(t)
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())
	work := t.TempDir()
	claim := ClaimTaskResponse{OwnerID: "owner", Task: &task.Task{ID: "stall-failover-task"}, Attempt: &task.TaskAttempt{ID: "stall-failover-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 60*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatalf("stall failover failed: %+v %v", result, err)
	}
	raw, _ := os.ReadFile(filepath.Join(work, "progress"))
	if string(raw) != "kept\nresumed\n" {
		t.Fatalf("existing work lost or scope replayed: %q", string(raw))
	}
	profiles, _ := agent.ListProviderAccounts("owner")
	cooled := 0
	for _, p := range profiles {
		if time.Now().Before(p.ModelCooldowns[""]) {
			cooled++
			if time.Until(p.ModelCooldowns[""]) < 14*time.Minute {
				t.Fatalf("stall cooldown too short: %v", time.Until(p.ModelCooldowns[""]))
			}
		}
	}
	if cooled != 1 {
		t.Fatalf("expected exactly the hung route cooled down, got %d", cooled)
	}
}

// A task pinned to one brain must not silently fail over when that brain
// hangs with no output: the attempt stalls, the route is benched, and the
// immediate relaunch is refused as capacity until the cooldown expires —
// the launch queue then re-times the resume instead of leasing the hung
// route one second later.
func TestExecuteWithBrainsAssignedStallCoolsRouteAndRefusesRelaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "2s")
	p := writeStallBrain(t, "owner")

	work := t.TempDir()
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo run >> '" + work + "/invocations'\n" +
		stallFramesScript() +
		"sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := stallLogSink(t)
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())

	claim := ClaimTaskResponse{OwnerID: "owner", AssignedAccountID: p.ID, Task: &task.Task{ID: "assigned-stall-task"}, Attempt: &task.TaskAttempt{ID: "assigned-stall-attempt-1"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 60*time.Second, &count)
	if err != nil || result == nil || result.Status != "STALLED" {
		t.Fatalf("assigned stall not reported: %+v %v", result, err)
	}
	if result.SawWorkOutput {
		t.Fatal("spinner-only stall reported work output")
	}
	saved, _ := agent.GetProviderAccount("owner", p.ID)
	if !time.Now().Before(saved.ModelCooldowns[""]) {
		t.Fatalf("assigned route was not cooled down after zero-output stall: %+v", saved.ModelCooldowns)
	}
	invocations := func() int {
		raw, _ := os.ReadFile(filepath.Join(work, "invocations"))
		return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
	}
	if got := invocations(); got != 1 {
		t.Fatalf("expected one provider invocation, got %d", got)
	}

	claim.Attempt = &task.TaskAttempt{ID: "assigned-stall-attempt-2"}
	start := time.Now()
	result, err = r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 10*time.Second, &count)
	if err != nil || result == nil || result.Status != "QUOTA_LIMITED" || result.ExitCode != 75 {
		t.Fatalf("cooling assigned route not refused as capacity: %+v %v", result, err)
	}
	if elapsed := time.Since(start); elapsed >= 8*time.Second {
		t.Fatalf("refusal took %s; expected fail-fast without provider invocation", elapsed)
	}
	if got := invocations(); got != 1 {
		t.Fatalf("cooling route was invoked again: %d invocations", got)
	}
}
