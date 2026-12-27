package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

// realHome and realPATH are captured before any test isolates them.
var realHome = os.Getenv("HOME")
var realPATH = os.Getenv("PATH")

// The strongest evidence this code base can produce without a production DB: a
// REAL CommandCode CLI, driven through a real reported task, writes its work
// product AND submits the `task report --state done` the runner requires, and the
// real completion service then moves the task to `done`.
//
// Skipped unless CUAN_LIVE_COMMANDCODE=1 and the machine is signed in.
func TestLiveCommandCodeBrainCompletesTaskThroughReport(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live CommandCode E2E test in short mode")
	}
	if os.Getenv("CUAN_LIVE_COMMANDCODE") != "1" {
		t.Skip("set CUAN_LIVE_COMMANDCODE=1 to run the live CommandCode completion test")
	}
	codeBin, lookErr := exec.LookPath("commandcode")
	if lookErr != nil {
		t.Skip("CommandCode CLI is not installed")
	}
	signIn, readErr := os.ReadFile(agent.CommandCodeAuthFilePath(realHome))
	if readErr != nil {
		t.Skipf("no real CommandCode sign-in: %v", readErr)
	}

	// inboxFixture gives a real router + real task service over memory stores, and
	// its TestMain routes `task` back to the real cuan task CLI.
	s, _, _, _ := inboxFixture(t)
	// inboxFixture narrows PATH to a stub dir. Restore the machine PATH so
	// `commandcode` (a node CLI) and its shell tool resolve.
	t.Setenv("PATH", realPATH)
	ctx := context.Background()

	// Seed a brain HOME with the real sign-in so the CLI can run.
	brainHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(brainHome, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent.CommandCodeAuthFilePath(brainHome), signIn, 0600); err != nil {
		t.Fatal(err)
	}

	// A task with no source room can reach `done` (inbox rooms stop at review).
	workDir := t.TempDir()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:        "Live CommandCode completion",
		Instructions: "Create proof.txt containing DONE, then submit the final task report.",
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "commandcode"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}

	// Point the capability at the real router over HTTP so the CLI can report.
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.taskAgentURL = api.URL
	reportEnv, _, _, cleanup, err := s.issueTaskAgent(context.WithValue(ctx, taskAgentWorkspaceKey{}, workDir), created.ID, attempt.ID, "commandcode")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	// Run the REAL CommandCode CLI with the exact runner contract. It does the work
	// AND submits the documented final report through the real endpoint, so the
	// whole chain is driven by the brain itself end to end.
	prompt := "Create a file named proof.txt in the current directory containing exactly the word DONE. " +
		"Then submit the final task report by running this shell command and waiting for it to exit zero: " +
		`"$CUAN_TASK_EXECUTABLE" task report --state done --summary "proof written" --complete-note "proof.txt contains DONE". ` +
		"Use your shell tool to run it. Finish only after the report command succeeds."
	runCtx, cancelRun := context.WithTimeout(ctx, 90*time.Second)
	defer cancelRun()
	cmd := exec.CommandContext(runCtx, codeBin, "-p", prompt, "--output-format", "text", "--no-session", "--trust", "--yolo", "--add-dir", workDir)
	cmd.Dir = workDir
	cmd.Env = append(append(os.Environ(), "HOME="+brainHome, "TERM=xterm-256color", "GIT_PAGER=cat"), reportEnv...)
	// Detach into its own process group so a nested report child cannot keep the
	// test waiting; the context cancels the whole group on timeout.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("CommandCode CLI failed: %v\n%s", runErr, output)
	}
	if proof, err := os.ReadFile(filepath.Join(workDir, "proof.txt")); err != nil || !strings.Contains(string(proof), "DONE") {
		t.Fatalf("the brain did no work (proof.txt): %v\noutput=%s", err, output)
	}

	// The real report endpoint must now hold the `done` report the brain submitted.
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state := detail.FinalAgentReportState(attempt.ID); state != "done" {
		t.Fatalf("CommandCode did not submit a done report through the real endpoint: state=%q\ncli output=%s", state, output)
	}

	// The real completion service transitions the task to done.
	worker := runner.NewService(runner.NewMemoryStore(s.taskSvc.Store()), s.taskSvc.Store())
	eval := runner.NewDoDEvaluator()
	eval.CustomCommandRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "status" {
			return []byte(""), nil
		}
		return []byte("PASS"), nil
	}
	worker.SetDoDEvaluator(eval)
	if _, err := worker.Complete(ctx, attempt.ID, runner.CompleteAttemptRequest{
		RunnerID: "local_terminal", Status: task.AttemptStatusSucceeded, ExitCode: 0, AgentReportConfirmed: true,
	}); err != nil {
		t.Fatalf("completion service failed: %v", err)
	}
	final, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != task.TaskStatusDone {
		t.Fatalf("task did not reach done after a real CommandCode report, got %q", final.Status)
	}
}

// The AI-brain settings page's "Uji coba Terminal" launches a `Terminal · <brain>`
// dedicated task through POST /tasks/{id}/run-agent with the brain's account. This
// drives that exact real server path for a CommandCode brain and asserts the real
// CommandCode TUI actually launches in the spawned terminal with the brain's HOME.
func TestLiveCommandCodeBrainTerminalLaunches(t *testing.T) {
	if os.Getenv("CUAN_LIVE_COMMANDCODE") != "1" {
		t.Skip("set CUAN_LIVE_COMMANDCODE=1 to run the live CommandCode brain-terminal test")
	}
	if !agent.DefaultBinaryManager().DetectHarness(agent.HarnessCommandCode).Installed {
		t.Skip("CommandCode CLI is not installed")
	}
	signIn, readErr := os.ReadFile(agent.CommandCodeAuthFilePath(realHome))
	if readErr != nil {
		t.Skipf("no real CommandCode sign-in: %v", readErr)
	}

	s, token := setupTestChatServer(t)
	t.Setenv("PATH", realPATH)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}

	// A signed-in CommandCode brain bound to a commandcode agent, mirroring what
	// connect-cli produces.
	brain, err := agent.EnsureCommandCodeAccount(owner.ID, "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	brainHome, err := agent.ProviderAccountHome(owner.ID, brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(brainHome, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent.CommandCodeAuthFilePath(brainHome), signIn, 0600); err != nil {
		t.Fatal(err)
	}
	connID := "conn_profile_livecc"
	if err := s.agentRepo.CreateConnection(ctx, &db.AgentConnection{ID: connID, UserID: owner.ID, Provider: "commandcode", Status: db.ConnectionStatusActive}); err != nil {
		t.Fatal(err)
	}
	agentID := "agent_livecc"
	if err := s.agentRepo.CreateAgent(ctx, &db.Agent{ID: agentID, Name: "CommandCode", Harness: "commandcode", Provider: "commandcode", ConnectionID: connID, ModelID: brain.ExecutionModelID(), Enabled: true, Status: db.AgentStatusActive}); err != nil {
		t.Fatal(err)
	}
	if err := agent.BindProviderAccount(owner.ID, brain.ID, agentID, connID); err != nil {
		t.Fatal(err)
	}

	// The `Terminal · <brain>` task the settings page creates for "Uji coba Terminal".
	taskID := "task-cc-brain-terminal"
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: taskID, Title: "Terminal · CommandCode"}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(s.Router())
	defer ts.Close()
	payload := fmt.Sprintf(`{"agent_id":%q,"binary":"commandcode","account_id":%q,"runner_id":"local_terminal"}`, agentID, brain.ID)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/tasks/"+taskID+"/run-agent", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /run-agent failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("brain terminal launch failed: %d %s", resp.StatusCode, body)
	}
	defer s.TerminalManager().CloseSession(taskID)

	// The spawned PTY must actually run the CommandCode TUI under the brain's HOME.
	sess, ok := s.TerminalManager().GetSession(taskID)
	if !ok || sess == nil {
		t.Fatalf("brain terminal produced no live session; run-agent=%s", body)
	}
	deadline := time.Now().Add(45 * time.Second)
	var out, seen string
	for time.Now().Before(deadline) {
		out = string(sess.Scrollback())
		if len(out) > len(seen) {
			seen = out
		}
		if strings.Contains(out, "Command Code") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(out, "Command Code") {
		hist := s.TerminalManager().GetTaskHistory(taskID)
		t.Fatalf("CommandCode TUI did not launch in the brain terminal; closed=%v scroll=%d history=%+v output=%q",
			sess.IsClosed(), len(sess.Scrollback()), hist, seen)
	}
	if strings.Contains(out, "not installed") || strings.Contains(out, "command not found") {
		t.Fatalf("brain terminal did not run the real CommandCode binary; output:\n%s", out)
	}
	t.Logf("brain terminal output (first 400 bytes): %.400s", out)
}
