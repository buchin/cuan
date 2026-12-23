package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestOpenCodeTaskSessionCheckpointIsBoundToOwnedTaskAccountAndWorkspace(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	workspace := filepath.Join(workspaces, "task-opencode")
	gitDir := filepath.Join(workspace, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	current := &task.Task{ID: "task-opencode", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{TaskID: current.ID, AttemptNumber: 2}
	claim := ClaimTaskResponse{OwnerID: "owner"}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile")}

	path, ok := openCodeTaskSessionCheckpointPath(workspaces, claim, current, attempt, workspace, env, "brain_opencode")
	if !ok || path != filepath.Join(gitDir, openCodeTaskSessionCheckpointName) {
		t.Fatalf("owned task checkpoint path = %q, %v", path, ok)
	}
	checkpoint := openCodeTaskSessionCheckpoint{AccountID: "brain_opencode", Directory: workspace, SessionID: "ses_01J7exampleSession_123"}
	contents, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if sessionID, found := readOpenCodeTaskSessionCheckpoint(path, checkpoint.AccountID, workspace); !found || sessionID != checkpoint.SessionID {
		t.Fatalf("valid checkpoint was rejected: %q, %v", sessionID, found)
	}
	if _, found := readOpenCodeTaskSessionCheckpoint(path, "another_brain", workspace); found {
		t.Fatal("checkpoint from a different account was accepted")
	}
	if _, found := readOpenCodeTaskSessionCheckpoint(path, checkpoint.AccountID, filepath.Join(root, "other-workspace")); found {
		t.Fatal("checkpoint from a different workspace was accepted")
	}

	checkpoint.SessionID = "ses_"
	contents, _ = json.Marshal(checkpoint)
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if _, found := readOpenCodeTaskSessionCheckpoint(path, checkpoint.AccountID, workspace); found {
		t.Fatal("malformed session ID was accepted")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside"), path); err != nil {
		t.Fatal(err)
	}
	if _, found := readOpenCodeTaskSessionCheckpoint(path, checkpoint.AccountID, workspace); found {
		t.Fatal("symlinked checkpoint was accepted")
	}
}

func TestOpenCodeTaskSessionCheckpointRequiresEligibleTaskClone(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	workspace := filepath.Join(workspaces, "task-opencode")
	if err := os.MkdirAll(filepath.Join(workspace, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	current := &task.Task{ID: "task-opencode", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{TaskID: current.ID, AttemptNumber: 1}
	claim := ClaimTaskResponse{OwnerID: "owner"}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile")}
	if _, ok := openCodeTaskSessionCheckpointPath(workspaces, claim, current, attempt, workspace, env, "brain_opencode"); !ok {
		t.Fatal("first attempt could not record an OpenCode session")
	}

	cases := []struct {
		name      string
		claim     ClaimTaskResponse
		current   *task.Task
		attempt   *task.TaskAttempt
		working   string
		env       map[string]string
		accountID string
	}{
		{name: "unowned", claim: ClaimTaskResponse{}, current: current, attempt: attempt, working: workspace, env: env, accountID: "brain_opencode"},
		{name: "wrong attempt task", claim: claim, current: current, attempt: &task.TaskAttempt{TaskID: "other", AttemptNumber: 1}, working: workspace, env: env, accountID: "brain_opencode"},
		{name: "wrong workspace", claim: claim, current: current, attempt: attempt, working: root, env: env, accountID: "brain_opencode"},
		{name: "no home", claim: claim, current: current, attempt: attempt, working: workspace, env: map[string]string{}, accountID: "brain_opencode"},
		{name: "ops lane", claim: claim, current: &task.Task{ID: current.ID, ExecutionCategory: task.ExecutionCategoryOps}, attempt: attempt, working: workspace, env: env, accountID: "brain_opencode"},
		{name: "read only", claim: ClaimTaskResponse{OwnerID: "owner", PublicationLimits: executionpolicy.PublicationPolicy{ReadOnlyRepository: true}}, current: current, attempt: attempt, working: workspace, env: env, accountID: "brain_opencode"},
		{name: "empty account", claim: claim, current: current, attempt: attempt, working: workspace, env: env, accountID: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := openCodeTaskSessionCheckpointPath(workspaces, tc.claim, tc.current, tc.attempt, tc.working, tc.env, tc.accountID); ok {
				t.Fatal("ineligible execution got a native session checkpoint path")
			}
		})
	}
}

func TestValidOpenCodeSessionID(t *testing.T) {
	for _, id := range []string{"ses_abc123", "ses_01J7exampleSession_123"} {
		if !validOpenCodeSessionID(id) {
			t.Errorf("valid session ID %q was rejected", id)
		}
	}
	for _, id := range []string{"", "ses", "ses_", "ses_bad/id", "ses_über"} {
		if validOpenCodeSessionID(id) {
			t.Errorf("invalid session ID %q was accepted", id)
		}
	}
}
