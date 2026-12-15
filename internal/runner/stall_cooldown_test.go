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
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "500ms")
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

// Production 2026-12-12: a CommandCode PTY route hung before its first
// token, but the harness had already echoed the prompt, a session header
// and startup notices into the transcript. Those factual-looking lines
// latched SawWorkOutput, so the stall branch never benched the route and
// every relaunch leased it again. Durable evidence (a filed checkpoint)
// is the only PTY work signal; transcript lines must not bench-proof a
// hung route, and the attempt must still fail over within itself.
func TestExecuteWithBrainsPTYHeaderStallStillBenchesRoute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "500ms")
	writeStallBrain(t, "owner")
	writeStallBrain(t, "owner")

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ ! -f \"$WORKSPACE_DIR/progress\" ]; then\n" +
		"  echo kept > \"$WORKSPACE_DIR/progress\"\n" +
		"  echo '# models: fake-model · taste-1'\n" +
		"  echo 'fake-model available in Provider and above plans or extra on demand usage'\n" +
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
	claim := ClaimTaskResponse{OwnerID: "owner", Task: &task.Task{ID: "pty-header-stall-task"}, Attempt: &task.TaskAttempt{ID: "pty-header-stall-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 60*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatalf("header stall did not bench and fail over: %+v %v", result, err)
	}
	profiles, _ := agent.ListProviderAccounts("owner")
	cooled := 0
	for _, p := range profiles {
		if time.Now().Before(p.ModelCooldowns[""]) {
			cooled++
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
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "500ms")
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

func patchStallBrainMeta(t *testing.T, p *agent.ProviderAccount, patch map[string]any) {
	t.Helper()
	metaPath := filepath.Join(agent.ConfigHome(), ".local", "share", "cuan", "accounts", p.ID, "account.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	for k, v := range patch {
		meta[k] = v
	}
	raw, _ = json.Marshal(meta)
	if err := os.WriteFile(metaPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// Production 2026-12-11: agent_cuan tasks pinned to @pin5 sat queued until
// its Dec 13 cooldown reset while healthy brains idled, because the pinned
// lease path never read AllowFailover. When the assigned account opted into
// failover and its route is cooling, the same attempt must continue on an
// allowed backup brain — the cooling route itself is never invoked.
func TestExecuteWithBrainsAssignedCoolingFailsOverToAllowedBackup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "500ms")
	assigned := writeStallBrain(t, "owner")
	patchStallBrainMeta(t, assigned, map[string]any{"allow_failover": true})
	backup := writeStallBrain(t, "owner")
	patchStallBrainMeta(t, backup, map[string]any{"allow_failover": true})
	if err := agent.RecordProviderRouteStall("owner", assigned.ID, "", 15*time.Minute); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo run >> '" + work + "/invocations'\n" +
		"case \"$*\" in *'Continue the SAME approved task'*) echo resumed >> '" + work + "/progress';; *) exit 9;; esac\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := stallLogSink(t)
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())

	claim := ClaimTaskResponse{OwnerID: "owner", AssignedAccountID: assigned.ID, Task: &task.Task{ID: "assigned-cooling-task"}, Attempt: &task.TaskAttempt{ID: "assigned-cooling-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 60*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatalf("assigned cooling failover failed: %+v %v", result, err)
	}
	raw, _ := os.ReadFile(filepath.Join(work, "invocations"))
	if got := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); got != 1 {
		t.Fatalf("expected only the backup invocation, got %d", got)
	}
	raw, _ = os.ReadFile(filepath.Join(work, "progress"))
	if string(raw) != "resumed\n" {
		t.Fatalf("backup did not receive the saved-work continuation prompt: %q", string(raw))
	}
}

// The stall mirror: a pinned route that hangs with no output benches itself,
// and when its account allowed failover the same saved work continues on an
// allowed backup in the same attempt instead of parking until the assigned
// brain's window expires (eliminasi att2/att3/att4 each burned the full
// silence ceiling and relaunched into the identical route).
func TestExecuteWithBrainsAssignedStallFailsOverToAllowedBackup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CUAN_TASK_IDLE_TIMEOUT", "500ms")
	assigned := writeStallBrain(t, "owner")
	patchStallBrainMeta(t, assigned, map[string]any{"allow_failover": true})
	backup := writeStallBrain(t, "owner")
	patchStallBrainMeta(t, backup, map[string]any{"allow_failover": true})

	work := t.TempDir()
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"n=$(cat '" + work + "/count' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '" + work + "/count'\n" +
		"if [ \"$n\" = \"1\" ]; then\n" +
		"  echo kept > '" + work + "/progress'\n" +
		"  " + stallFramesScript() +
		"  sleep 30\n" +
		"fi\n" +
		"case \"$*\" in *'Continue the SAME approved task'*) echo resumed >> '" + work + "/progress';; *) exit 9;; esac\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := stallLogSink(t)
	adapter, _ := agent.NewAGYAdapter(filepath.Join(bin, "agy"))
	r := NewRunner(&config.Config{RunnerID: "test", RunnerServerURL: server.URL}, adapter, server.Client())

	claim := ClaimTaskResponse{OwnerID: "owner", AssignedAccountID: assigned.ID, Task: &task.Task{ID: "assigned-stall-failover-task"}, Attempt: &task.TaskAttempt{ID: "assigned-stall-failover-attempt"}}
	var count int64
	result, err := r.executeWithBrains(context.Background(), claim, claim.Task, claim.Attempt, "original approved scope", work, map[string]string{}, 60*time.Second, &count)
	if err != nil || result == nil || result.Status != "SUCCESS" {
		t.Fatalf("assigned stall failover failed: %+v %v", result, err)
	}
	raw, _ := os.ReadFile(filepath.Join(work, "progress"))
	if string(raw) != "kept\nresumed\n" {
		t.Fatalf("saved work lost across failover: %q", string(raw))
	}
	saved, _ := agent.GetProviderAccount("owner", assigned.ID)
	if !time.Now().Before(saved.ModelCooldowns[""]) {
		t.Fatalf("hung assigned route was not cooled down: %+v", saved.ModelCooldowns)
	}
}
