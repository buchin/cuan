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

// A CommandCode brain is a real harness with workspace tools, so the runner
// must run the CLI itself. The non-interactive contract is `-p <prompt>` with
// `--yolo` (verified against commandcode 1.93.6: print mode without --yolo blocks
// every write, so a task would finish having changed nothing), and the chosen
// model is passed with `-m`.
func TestExecuteBrainTaskRunsCommandCodeHarness(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	recordedArgs := filepath.Join(home, "commandcode-args.txt")
	fakeCLI := filepath.Join(binDir, "commandcode")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + recordedArgs + "\"\necho \"done via commandcode harness\"\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	brain := &agent.ProviderAccount{
		ID:       "acct_commandcode",
		Label:    "CommandCode",
		Provider: agent.ProviderCommandCode,
		ModelID:  "deepseek/deepseek-v4.1-flash",
	}
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)

	workDir := t.TempDir()
	tk := &task.Task{ID: "task_commandcode", Title: "CommandCode smoke", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_commandcode"}

	var count int64
	res, err := r.executeBrainTask(context.Background(), brain,
		ClaimTaskResponse{OwnerID: "owner"}, tk, att,
		"Do the work", workDir, map[string]string{"HOME": home}, 2*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeBrainTask failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Stdout, "done via commandcode harness") {
		t.Fatalf("runner did not return the harness output: %q", res.Stdout)
	}

	recorded, err := os.ReadFile(recordedArgs)
	if err != nil {
		t.Fatalf("the runner did not execute the commandcode harness: %v", err)
	}
	args := strings.Fields(strings.TrimSpace(string(recorded)))
	joined := " " + strings.Join(args, " ") + " "
	// "json" is CommandCode's NDJSON event stream. "text" prints one blob when
	// the run ends, so a long attempt showed nothing in the task terminal until
	// it finished; the stream is what lets the terminal stay live.
	for _, required := range []string{" -p ", " --yolo ", " --max-turns 1000 ", " --output-format json ", " --no-session "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("commandcode brain lost required flag %q: %v", required, args)
		}
	}
	if !strings.Contains(joined, "Do the work") {
		t.Fatalf("prompt was not passed to the harness: %v", args)
	}
	if !strings.Contains(joined, " -m deepseek/deepseek-v4.1-flash ") {
		t.Fatalf("chosen model was not passed with -m: %v", args)
	}
	if !strings.Contains(joined, " --add-dir "+workDir+" ") {
		t.Fatalf("workspace was not added as a directory: %v", args)
	}
}

// A CommandCode brain whose CLI is missing must fail with a clear message instead
// of reporting a fast empty success that wrote nothing.
func TestExecuteBrainTaskFailsClosedWhenCommandCodeHarnessMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	previous := detectHarnessBinary
	detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
		return agent.HarnessBinaryStatus{Name: harness, Installed: false, Source: "missing"}
	}
	t.Cleanup(func() { detectHarnessBinary = previous })

	brain := &agent.ProviderAccount{
		ID:       "acct_commandcode",
		Label:    "CommandCode",
		Provider: agent.ProviderCommandCode,
		ModelID:  "deepseek/deepseek-v4.1-flash",
	}
	r := NewRunner(&config.Config{RunnerID: "fixture-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	tk := &task.Task{ID: "task_cc_missing", Title: "CommandCode without CLI", Instructions: "say hi"}
	att := &task.TaskAttempt{ID: "attempt_cc_missing"}

	var count int64
	res, err := r.executeBrainTask(context.Background(), brain,
		ClaimTaskResponse{OwnerID: "owner"}, tk, att,
		"Do the work", t.TempDir(), map[string]string{}, time.Minute, &count)
	if err == nil {
		t.Fatalf("expected a clear failure, got result %+v", res)
	}
	if !strings.Contains(err.Error(), "CommandCode CLI") {
		t.Fatalf("failure must name the missing harness, got %q", err)
	}
	if res != nil {
		t.Fatalf("a missing harness must not produce a fake completion result: %+v", res)
	}
}
