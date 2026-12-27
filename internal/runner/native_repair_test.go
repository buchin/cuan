package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

type nativeRepairAdapter struct {
	t       *testing.T
	calls   int
	prompts []string
	commit  string
}

func (a *nativeRepairAdapter) Name() string             { return "repair-fixture" }
func (a *nativeRepairAdapter) Version() (string, error) { return "1", nil }
func (a *nativeRepairAdapter) Execute(ctx context.Context, req agent.ExecutionRequest) (*agent.ExecutionResult, error) {
	a.calls++
	a.prompts = append(a.prompts, req.Prompt)
	content := "broken\n"
	if strings.Contains(req.Prompt, "same-attempt native-check repair round") {
		content = "fixed\n"
	}
	if err := os.WriteFile(filepath.Join(req.WorkingDir, "feature.txt"), []byte(content), 0600); err != nil {
		a.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "feature.txt"}, {"-c", "user.name=Fixture Human", "-c", "user.email=human@example.invalid", "commit", "-m", "Fixture checkpoint"}} {
		if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", req.WorkingDir}, args...)...).CombinedOutput(); err != nil && !strings.Contains(string(out), "nothing to commit") {
			a.t.Fatalf("checkpoint: %v %s", err, out)
		}
	}
	out, err := exec.CommandContext(ctx, "git", "-C", req.WorkingDir, "rev-parse", "HEAD").Output()
	if err != nil {
		a.t.Fatal(err)
	}
	a.commit = strings.TrimSpace(string(out))
	return &agent.ExecutionResult{Status: "SUCCEEDED", ExitCode: 0}, nil
}

func nativeRepairFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %v %s", err, out)
		}
	}
	git("init", "-b", "dev")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif grep -q '^fixed$' feature.txt; then echo 'native checks ok'; exit 0; fi\necho 'feature is broken'\nexit 7\n"
	if err := os.WriteFile(filepath.Join(root, "scripts", "test.sh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".agents/\n.gemini/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "baseline")
	git("checkout", "-b", "task")
	return root
}

func TestNativeVerificationFailureRepairsInsideSameAttempt(t *testing.T) {
	root := nativeRepairFixture(t)
	t.Setenv("HOME", t.TempDir())
	var completion CompleteAttemptRequest
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/report" {
			w.Write([]byte(`{"summary":"Fixture work","complete_note":"Checkpoint prepared","activities":[{"attempt_id":"repair-attempt","activity_type":"agent_report","new_status":"done"}]}`))
			return
		}
		if strings.HasSuffix(req.URL.Path, "/complete") {
			if err := json.NewDecoder(req.Body).Decode(&completion); err != nil {
				t.Error(err)
			}
		}
		w.Write([]byte(`{}`))
	}))
	defer api.Close()
	a := &nativeRepairAdapter{t: t}
	r := NewRunner(&config.Config{RunnerID: "fixture", RunnerServerURL: api.URL, WorkspacesDir: filepath.Join(t.TempDir(), "workspaces")}, a, api.Client())
	r.runAttempt(context.Background(), ClaimTaskResponse{Claimed: true, OwnerID: "owner", WorkingDir: root, DefaultBranch: "dev", Task: &task.Task{ID: "repair", ProjectID: "project", BranchName: "repair-checkpoint", Title: "Implement approved feature", Instructions: "Implement the approved source correction", ExecutionCategory: task.ExecutionCategoryCode}, Attempt: &task.TaskAttempt{ID: "repair-attempt", TaskID: "repair", AttemptNumber: 1}, TaskAgent: &TaskAgentCapability{API: api.URL + "/report", Token: "fixture"}})
	if a.calls != 2 {
		t.Fatalf("expected one initial session and one repair round, calls=%d completion=%+v", a.calls, completion)
	}
	if !strings.Contains(a.prompts[0], "Do not duplicate the full registered verification suite") {
		t.Fatal("developer handoff does not name the runner verification contract")
	}
	if !strings.Contains(a.prompts[1], "same-attempt native-check repair round") || !strings.Contains(a.prompts[1], "Native verification failure") || !strings.Contains(a.prompts[1], "feature is broken") {
		t.Fatal("repair round missing exact native failure output")
	}
	if completion.Status != task.AttemptStatusSucceeded || completion.CommitSHA != a.commit || !strings.Contains(completion.TestSummary, "native checks ok") {
		t.Fatalf("repair did not pass the unchanged native gate: %+v commit=%s", completion, a.commit)
	}
}

func TestNativeVerificationRepairRemainingSkipsVerifierReadOnlyAndExpired(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	developer := ClaimTaskResponse{}
	if remaining, ok := nativeVerificationRepairRemaining(ctx, ctx, developer, executionpolicy.PublicationPolicy{}, "/workspace"); !ok || remaining <= 0 {
		t.Fatalf("writable developer session should qualify: %v %v", remaining, ok)
	}
	if _, ok := nativeVerificationRepairRemaining(ctx, ctx, ClaimTaskResponse{Verification: &task.VerificationIntent{}}, executionpolicy.PublicationPolicy{}, "/workspace"); ok {
		t.Fatal("verifier attempt must never repair in place")
	}
	if _, ok := nativeVerificationRepairRemaining(ctx, ctx, ClaimTaskResponse{LiveInspection: &task.LiveInspectionIntent{}}, executionpolicy.PublicationPolicy{}, "/workspace"); ok {
		t.Fatal("live inspection attempt must never repair in place")
	}
	if _, ok := nativeVerificationRepairRemaining(ctx, ctx, developer, executionpolicy.PublicationPolicy{ReadOnlyRepository: true}, "/workspace"); ok {
		t.Fatal("read-only session must never repair in place")
	}
	expired, cancelExpired := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancelExpired()
	if _, ok := nativeVerificationRepairRemaining(expired, expired, developer, executionpolicy.PublicationPolicy{}, "/workspace"); ok {
		t.Fatal("expired session must never repair in place")
	}
}

type dirtyAutoDeployAdapter struct {
	t *testing.T
}

func (a *dirtyAutoDeployAdapter) Name() string             { return "dirty-fixture" }
func (a *dirtyAutoDeployAdapter) Version() (string, error) { return "1", nil }
func (a *dirtyAutoDeployAdapter) Execute(ctx context.Context, req agent.ExecutionRequest) (*agent.ExecutionResult, error) {
	if err := os.WriteFile(filepath.Join(req.WorkingDir, "feature.txt"), []byte("uncommitted\n"), 0600); err != nil {
		a.t.Fatal(err)
	}
	return &agent.ExecutionResult{Status: "SUCCEEDED", ExitCode: 0}, nil
}

func TestDirtyAutoDeployWorktreeSkipsExpensiveProjectVerification(t *testing.T) {
	root := nativeRepairFixture(t)
	// Replace scripts/test.sh with a verifier that leaves a marker if invoked.
	ranMarker := filepath.Join(t.TempDir(), "verifier-ran")
	script := "#!/bin/sh\ntouch " + ranMarker + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(root, "scripts", "test.sh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "scripts/test.sh"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Add marker script"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Setenv("HOME", t.TempDir())
	var completion CompleteAttemptRequest
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/report" {
			w.Write([]byte(`{"summary":"Fixture work","complete_note":"Edited locally","activities":[{"attempt_id":"dirty-attempt","activity_type":"agent_report","new_status":"review"}]}`))
			return
		}
		if strings.HasSuffix(req.URL.Path, "/complete") {
			if err := json.NewDecoder(req.Body).Decode(&completion); err != nil {
				t.Error(err)
			}
		}
		w.Write([]byte(`{}`))
	}))
	defer api.Close()
	r := NewRunner(&config.Config{RunnerID: "fixture", RunnerServerURL: api.URL, WorkspacesDir: filepath.Join(t.TempDir(), "workspaces")}, &dirtyAutoDeployAdapter{t: t}, api.Client())
	r.runAttempt(context.Background(), ClaimTaskResponse{Claimed: true, OwnerID: "owner", WorkingDir: root, DefaultBranch: "dev", AutoDeploy: true, Task: &task.Task{ID: "dirty", ProjectID: "project", BranchName: "dirty-branch", Title: "Implement approved feature", Instructions: "Implement the approved source correction", ExecutionCategory: task.ExecutionCategoryCode}, Attempt: &task.TaskAttempt{ID: "dirty-attempt", TaskID: "dirty", AttemptNumber: 1}, TaskAgent: &TaskAgentCapability{API: api.URL + "/report", Token: "fixture"}})
	if _, err := os.Stat(ranMarker); err == nil {
		t.Fatal("dirty auto_deploy worktree must fail fast without running expensive project verification")
	}
	if completion.Status != task.AttemptStatusFailed || !strings.Contains(completion.ErrorMessage, "Kepatuhan auto_deploy:") {
		t.Fatalf("expected clean auto_deploy compliance failure, got %+v", completion)
	}
}

type noopRepairAdapter struct {
	t     *testing.T
	calls int
}

func (a *noopRepairAdapter) Name() string             { return "noop-repair-fixture" }
func (a *noopRepairAdapter) Version() (string, error) { return "1", nil }
func (a *noopRepairAdapter) Execute(ctx context.Context, req agent.ExecutionRequest) (*agent.ExecutionResult, error) {
	a.calls++
	if a.calls == 1 {
		if err := os.WriteFile(filepath.Join(req.WorkingDir, "feature.txt"), []byte("broken\n"), 0600); err != nil {
			a.t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "feature.txt"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Initial broken commit"}} {
			if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", req.WorkingDir}, args...)...).CombinedOutput(); err != nil {
				a.t.Fatalf("commit: %v %s", err, out)
			}
		}
	}
	return &agent.ExecutionResult{Status: "SUCCEEDED", ExitCode: 0}, nil
}

func TestNoOpRepairRoundSkipsRedundantProjectVerification(t *testing.T) {
	root := nativeRepairFixture(t)
	counterFile := filepath.Join(t.TempDir(), "verify-count")
	script := "#!/bin/sh\necho x >> " + counterFile + "\necho 'feature is broken'\nexit 7\n"
	for _, args := range [][]string{{"checkout", "dev"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "scripts", "test.sh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "scripts/test.sh"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Count verifier invocations on base"}, {"checkout", "task"}, {"rebase", "dev"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Setenv("HOME", t.TempDir())
	var completion CompleteAttemptRequest
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/report" {
			w.Write([]byte(`{"summary":"Initial attempt","complete_note":"Unchanged checkpoint","activities":[{"id":"act_1","attempt_id":"noop-attempt","activity_type":"agent_report","new_status":"review","created_at":"2026-12-15T03:56:37Z"}]}`))
			return
		}
		if strings.HasSuffix(req.URL.Path, "/complete") {
			if err := json.NewDecoder(req.Body).Decode(&completion); err != nil {
				t.Error(err)
			}
		}
		w.Write([]byte(`{}`))
	}))
	defer api.Close()
	adapter := &noopRepairAdapter{t: t}
	r := NewRunner(&config.Config{RunnerID: "fixture", RunnerServerURL: api.URL, WorkspacesDir: filepath.Join(t.TempDir(), "workspaces")}, adapter, api.Client())
	r.runAttempt(context.Background(), ClaimTaskResponse{Claimed: true, OwnerID: "owner", WorkingDir: root, DefaultBranch: "dev", Task: &task.Task{ID: "noop", ProjectID: "project", BranchName: "noop-branch", Title: "Implement approved feature", Instructions: "Implement the approved source correction", ExecutionCategory: task.ExecutionCategoryCode}, Attempt: &task.TaskAttempt{ID: "noop-attempt", TaskID: "noop", AttemptNumber: 1}, TaskAgent: &TaskAgentCapability{API: api.URL + "/report", Token: "fixture"}})
	if adapter.calls != 2 {
		t.Fatalf("expected initial run + repair round, got calls=%d (err=%q)", adapter.calls, completion.ErrorMessage)
	}
	rawCount, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatalf("read verifier count: %v (status=%s err=%q)", err, completion.Status, completion.ErrorMessage)
	}
	invocations := strings.Count(string(rawCount), "x")
	if invocations != 1 {
		t.Fatalf("expected project verification to run once when no-op repair changed neither repo nor report, got %d", invocations)
	}
	if completion.Status != task.AttemptStatusFailed {
		t.Fatalf("expected failed completion when verification remained failing, got %+v", completion)
	}
}

func TestPTYRepairSessionIgnoresStaleFinalReportUntilFreshReportFiled(t *testing.T) {
	root := t.TempDir()
	scriptPath := filepath.Join(root, "fake-agent.sh")
	script := "#!/bin/sh\nsleep 2.6\necho FRESH_WORK_DONE\ntouch " + filepath.Join(root, "fresh-report.flag") + "\nsleep 15\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := os.Stat(filepath.Join(root, "fresh-report.flag")); err == nil {
			w.Write([]byte(`{"summary":"Repaired","complete_note":"Fresh review report","activities":[{"id":"act_1","attempt_id":"pty-repair","activity_type":"agent_report","new_status":"review","created_at":"2026-12-15T03:56:37Z"},{"id":"act_2","attempt_id":"pty-repair","activity_type":"agent_report","new_status":"review","created_at":"2026-12-15T03:58:20Z"}]}`))
			return
		}
		w.Write([]byte(`{"summary":"Initial","complete_note":"Stale review report","activities":[{"id":"act_1","attempt_id":"pty-repair","activity_type":"agent_report","new_status":"review","created_at":"2026-12-15T03:56:37Z"}]}`))
	}))
	defer api.Close()

	r := NewRunner(&config.Config{RunnerID: "fixture", RunnerServerURL: api.URL}, nil, api.Client())
	var liveLogs int64
	claim := ClaimTaskResponse{
		Task:      &task.Task{ID: "task-pty-repair", Title: "Fix terminal status bug"},
		Attempt:   &task.TaskAttempt{ID: "pty-repair", RunnerID: "fixture"},
		TaskAgent: &TaskAgentCapability{API: api.URL + "/report", Token: "fixture"},
	}
	harness := ptyHarness{Binary: scriptPath, Args: []string{"--noop"}}
	res, err := r.executeHarnessInPTY(context.Background(), claim, claim.Task, claim.Attempt, "repair", root, map[string]string{"HOME": root}, 12*time.Second, &liveLogs, harness)
	if err != nil {
		t.Fatalf("executeHarnessInPTY error: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS after fresh report, got %+v", res)
	}
	if !strings.Contains(res.Stdout, "FRESH_WORK_DONE") {
		t.Fatalf("PTY session terminated prematurely on stale baseline report before fresh work ran; stdout=%q", res.Stdout)
	}
}

func TestNativeVerificationRepairPromptPrefersTargetedShortChecks(t *testing.T) {
	prompt := nativeVerificationRepairPrompt("orig", verificationResult{Error: "boom", Summary: "FAIL TestX"})
	if strings.Contains(prompt, "Re-run the same registered verification") {
		t.Fatalf("repair prompt must not ask agent to duplicate full registered verification: %q", prompt)
	}
	if !strings.Contains(prompt, "go test -short ./pkg -run") || !strings.Contains(prompt, "do not re-run the full registered verification suite") {
		t.Fatalf("repair prompt should steer agent to targeted -short checks: %q", prompt)
	}
}
