package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestShouldContinueAGYTaskConversationIsScopedToOwnedTaskWorkspace(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	workspace := filepath.Join(workspaces, "task-resume")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	current := &task.Task{ID: "task-resume", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{TaskID: current.ID, AttemptNumber: 2}
	claim := ClaimTaskResponse{OwnerID: "owner"}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile")}

	if !shouldContinueAGYTaskConversation(workspaces, claim, current, attempt, workspace, env) {
		t.Fatal("owned retry in its isolated task workspace did not qualify for AGY continuation")
	}

	cases := []struct {
		name    string
		claim   ClaimTaskResponse
		current *task.Task
		attempt *task.TaskAttempt
		working string
		env     map[string]string
	}{
		{name: "first attempt", claim: claim, current: current, attempt: &task.TaskAttempt{AttemptNumber: 1}, working: workspace, env: env},
		{name: "unowned ambient profile", claim: ClaimTaskResponse{}, current: current, attempt: attempt, working: workspace, env: env},
		{name: "shared project checkout", claim: claim, current: current, attempt: attempt, working: root, env: env},
		{name: "different task workspace", claim: claim, current: current, attempt: attempt, working: filepath.Join(workspaces, "another-task"), env: env},
		{name: "attempt belongs to another task", claim: claim, current: current, attempt: &task.TaskAttempt{TaskID: "another-task", AttemptNumber: 2}, working: workspace, env: env},
		{name: "missing provider profile", claim: claim, current: current, attempt: attempt, working: workspace, env: map[string]string{}},
		{name: "read-only repository", claim: ClaimTaskResponse{OwnerID: "owner", PublicationLimits: executionpolicy.PublicationPolicy{ReadOnlyRepository: true}}, current: current, attempt: attempt, working: workspace, env: env},
		{name: "verification attempt", claim: ClaimTaskResponse{OwnerID: "owner", Verification: &task.VerificationIntent{}}, current: current, attempt: attempt, working: workspace, env: env},
		{name: "live inspection attempt", claim: ClaimTaskResponse{OwnerID: "owner", LiveInspection: &task.LiveInspectionIntent{}}, current: current, attempt: attempt, working: workspace, env: env},
		{name: "ops lane", claim: claim, current: &task.Task{ID: current.ID, ExecutionCategory: task.ExecutionCategoryOps}, attempt: attempt, working: workspace, env: env},
		{name: "path traversal task id", claim: claim, current: &task.Task{ID: "../task-resume", ExecutionCategory: task.ExecutionCategoryCode}, attempt: attempt, working: workspace, env: env},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if shouldContinueAGYTaskConversation(workspaces, tc.claim, tc.current, tc.attempt, tc.working, tc.env) {
				t.Fatal("unsafe or unrelated execution inherited a native provider conversation")
			}
		})
	}
}

func TestExecuteWithPTYAddsContinueForOwnedAGYTaskRetry(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	taskID := "task-resume"
	workspace := filepath.Join(workspaces, taskID)
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(root, "agy-args.txt")
	agy := filepath.Join(bin, "agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CUAN_AGY_TEST_ARGS\"\nprintf 'agy-resume-fixture-ready\\n'\n"
	if err := os.WriteFile(agy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer api.Close()
	r := NewRunner(&config.Config{RunnerID: "agy-resume-fixture", RunnerServerURL: api.URL, WorkspacesDir: workspaces}, nil, api.Client())
	current := &task.Task{ID: taskID, Title: "Resume saved task", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{ID: "attempt-resume", TaskID: taskID, AttemptNumber: 2}
	claim := ClaimTaskResponse{OwnerID: "owner", Task: current, Attempt: attempt}
	env := map[string]string{
		"HOME":               filepath.Join(root, "account-profile"),
		"CUAN_AGY_TEST_ARGS": argsPath,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var streamed int64
	result, err := r.executeWithPTY(ctx, claim, current, attempt, "Continue the approved task", workspace, env, 2*time.Second, &streamed)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.ExitCode != 0 {
		t.Fatalf("fixture AGY run did not finish cleanly: %+v", result)
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Fields(string(argsBytes))
	has := func(want string) bool {
		for _, arg := range args {
			if arg == want {
				return true
			}
		}
		return false
	}
	if !has("--continue") || !has("--prompt-interactive") {
		t.Fatalf("retry did not both resume AGY's native conversation and submit the task prompt: %q", string(argsBytes))
	}
}

func TestExecuteWithPTYDoesNotContinueOnFirstAttempt(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer api.Close()

	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(root, "first-attempt-args.txt")
	agy := filepath.Join(bin, "agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CUAN_AGY_TEST_ARGS\"\nprintf 'agy-first-attempt-fixture-ready\\n'\n"
	if err := os.WriteFile(agy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	workspaces := filepath.Join(root, "workspaces")
	taskID := "task-first"
	workspace := filepath.Join(workspaces, taskID)
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(&config.Config{RunnerID: "agy-first-fixture", RunnerServerURL: api.URL, WorkspacesDir: workspaces}, nil, api.Client())
	current := &task.Task{ID: taskID, Title: "First attempt", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{ID: "attempt-first", TaskID: taskID, AttemptNumber: 1}
	claim := ClaimTaskResponse{OwnerID: "owner", Task: current, Attempt: attempt}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile"), "CUAN_AGY_TEST_ARGS": argsPath}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var streamed int64
	if _, err := r.executeWithPTY(ctx, claim, current, attempt, "Run approved work", workspace, env, 2*time.Second, &streamed); err != nil {
		t.Fatal(err)
	}
	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(argsBytes), "--continue") {
		t.Fatalf("new task execution unexpectedly reused a previous AGY conversation: %q", string(argsBytes))
	}
}
