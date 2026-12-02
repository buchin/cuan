package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// "Through to done" requires the brain to both do the work and submit the task
// report that moves the task forward. This drives the REAL CommandCode CLI with a
// stand-in CUAN_TASK_EXECUTABLE that records the report argv, so it proves the
// brain actually calls `task report --state done`, not just that it edits files.
func TestLiveCommandCodeBrainSubmitsTaskReport(t *testing.T) {
	owner := "live-cc-report"
	_, home := seedCommandCodeBrain(t, owner)

	// A stand-in for the real cuan executable that records the report command the
	// brain invokes.
	reportLog := filepath.Join(t.TempDir(), "report.log")
	executable := filepath.Join(t.TempDir(), "cuan-stub")
	stub := "#!/bin/sh\necho \"$@\" >> \"" + reportLog + "\"\nexit 0\n"
	if err := os.WriteFile(executable, []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}

	workDir := t.TempDir()
	r := NewRunner(&config.Config{RunnerID: "live-runner", RunnerServerURL: "http://127.0.0.1:1"}, nil)
	tk := &task.Task{ID: "live-report-task", Title: "Live CommandCode report", Instructions: "write and report"}
	att := &task.TaskAttempt{ID: "live-report-attempt"}

	prompt := "Create a file named proof.txt in the current directory containing exactly the word DONE. " +
		"Then submit the final task report by running exactly this command: " +
		`"` + executable + `" task report --state done --summary "proof written" --complete-note "proof.txt contains DONE" ` +
		"Run that report command through your shell tool. Do not stop before the report command succeeds."

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var count int64
	res, err := r.executeWithBrains(ctx, ClaimTaskResponse{OwnerID: owner}, tk, att,
		prompt, workDir, map[string]string{"CUAN_TASK_EXECUTABLE": executable}, 3*time.Minute, &count)
	if err != nil {
		t.Fatalf("executeWithBrains failed: %v", err)
	}
	if res == nil || res.Status != "SUCCESS" {
		t.Fatalf("CommandCode brain did not finish: %+v", res)
	}
	if _, proofErr := os.Stat(filepath.Join(workDir, "proof.txt")); proofErr != nil {
		t.Fatalf("the brain did no work (proof.txt missing): %v\noutput=%s", proofErr, res.Stdout)
	}

	logged, _ := os.ReadFile(reportLog)
	if !strings.Contains(string(logged), "task report") || !strings.Contains(string(logged), "--state done") {
		t.Fatalf("CommandCode brain did not submit a done report to CUAN_TASK_EXECUTABLE; log=%q\nhome=%s\noutput=%s", logged, home, res.Stdout)
	}
}
