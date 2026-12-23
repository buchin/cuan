package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestCommandCodeTaskSessionCheckpointIsBoundToOwnedTaskAccountAndWorkspace(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	workspace := filepath.Join(workspaces, "task-commandcode")
	gitDir := filepath.Join(workspace, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	current := &task.Task{ID: "task-commandcode", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{TaskID: current.ID, AttemptNumber: 2}
	claim := ClaimTaskResponse{OwnerID: "owner"}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile")}
	const accountID = "acct_commandcode_123"

	path, ok := commandCodeTaskSessionCheckpointPath(workspaces, claim, current, attempt, workspace, env, accountID)
	if !ok || path != filepath.Join(gitDir, commandCodeTaskSessionCheckpointName) {
		t.Fatalf("CommandCode task checkpoint path = %q, %v", path, ok)
	}
	checkpoint := providerTaskSessionCheckpoint{AccountID: accountID, Directory: workspace, SessionID: "9f4e1c0a-1234-4abc-9def-0123456789ab"}
	contents, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if sessionID, found := readCommandCodeTaskSessionCheckpoint(path, accountID, workspace); !found || sessionID != checkpoint.SessionID {
		t.Fatalf("valid CommandCode checkpoint was rejected: %q, %v", sessionID, found)
	}
	if _, found := readCommandCodeTaskSessionCheckpoint(path, "acct_other", workspace); found {
		t.Fatal("checkpoint from another CommandCode account was accepted")
	}
	if _, found := readCommandCodeTaskSessionCheckpoint(path, accountID, filepath.Join(root, "another-workspace")); found {
		t.Fatal("checkpoint from another task workspace was accepted")
	}

	checkpoint.SessionID = "../../other-task"
	contents, _ = json.Marshal(checkpoint)
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if _, found := readCommandCodeTaskSessionCheckpoint(path, accountID, workspace); found {
		t.Fatal("path-shaped CommandCode session ID was accepted")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside"), path); err != nil {
		t.Fatal(err)
	}
	if _, found := readCommandCodeTaskSessionCheckpoint(path, accountID, workspace); found {
		t.Fatal("symlinked CommandCode checkpoint was accepted")
	}
}

func TestCommandCodeTaskSessionCheckpointRequiresEligibleTaskClone(t *testing.T) {
	root := t.TempDir()
	workspaces := filepath.Join(root, "workspaces")
	workspace := filepath.Join(workspaces, "task-commandcode")
	if err := os.MkdirAll(filepath.Join(workspace, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	current := &task.Task{ID: "task-commandcode", ExecutionCategory: task.ExecutionCategoryCode}
	attempt := &task.TaskAttempt{TaskID: current.ID, AttemptNumber: 1}
	claim := ClaimTaskResponse{OwnerID: "owner"}
	env := map[string]string{"HOME": filepath.Join(root, "account-profile")}
	if _, ok := commandCodeTaskSessionCheckpointPath(workspaces, claim, current, attempt, workspace, env, "acct_commandcode"); !ok {
		t.Fatal("first attempt could not record its CommandCode session")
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
		{name: "unowned", claim: ClaimTaskResponse{}, current: current, attempt: attempt, working: workspace, env: env, accountID: "acct_commandcode"},
		{name: "wrong task attempt", claim: claim, current: current, attempt: &task.TaskAttempt{TaskID: "other", AttemptNumber: 1}, working: workspace, env: env, accountID: "acct_commandcode"},
		{name: "shared checkout", claim: claim, current: current, attempt: attempt, working: root, env: env, accountID: "acct_commandcode"},
		{name: "missing profile", claim: claim, current: current, attempt: attempt, working: workspace, env: map[string]string{}, accountID: "acct_commandcode"},
		{name: "ops task", claim: claim, current: &task.Task{ID: current.ID, ExecutionCategory: task.ExecutionCategoryOps}, attempt: attempt, working: workspace, env: env, accountID: "acct_commandcode"},
		{name: "read-only task", claim: ClaimTaskResponse{OwnerID: "owner", PublicationLimits: executionpolicy.PublicationPolicy{ReadOnlyRepository: true}}, current: current, attempt: attempt, working: workspace, env: env, accountID: "acct_commandcode"},
		{name: "empty account", claim: claim, current: current, attempt: attempt, working: workspace, env: env, accountID: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := commandCodeTaskSessionCheckpointPath(workspaces, tc.claim, tc.current, tc.attempt, tc.working, tc.env, tc.accountID); ok {
				t.Fatal("ineligible task got a CommandCode session checkpoint path")
			}
		})
	}
}

func TestValidCommandCodeSessionID(t *testing.T) {
	for _, id := range []string{"9f4e1c0a-1234-4abc-9def-0123456789ab", "session_0123"} {
		if !validCommandCodeSessionID(id) {
			t.Errorf("valid CommandCode session ID %q was rejected", id)
		}
	}
	for _, id := range []string{"", "../outside", "ses/123", "session with spaces", "bad?query", strings.Repeat("a", 129)} {
		if validCommandCodeSessionID(id) {
			t.Errorf("invalid CommandCode session ID %q was accepted", id)
		}
	}
}
