package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

const openCodeTaskSessionCheckpointName = "cuan-opencode-task-session.json"

type openCodeTaskSessionCheckpoint struct {
	AccountID string `json:"account_id"`
	Directory string `json:"directory"`
	SessionID string `json:"session_id"`
}

// openCodeTaskSessionCheckpointPath returns a private checkpoint path only for
// an owned code task's isolated clone. Task workspaces are local clones, so a
// symlinked or non-directory .git path is not a valid checkpoint location.
func openCodeTaskSessionCheckpointPath(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string, accountID string) (string, bool) {
	if attempt == nil || attempt.AttemptNumber <= 0 || current == nil || attempt.TaskID != current.ID || strings.TrimSpace(accountID) == "" {
		return "", false
	}
	if !isOwnedTaskWorkspace(workspacesDir, claim, current, workingDir, env) {
		return "", false
	}
	gitDir := filepath.Join(workingDir, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}
	return filepath.Join(gitDir, openCodeTaskSessionCheckpointName), true
}

func readOpenCodeTaskSessionCheckpoint(path, accountID, workingDir string) (string, bool) {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(accountID) == "" || strings.TrimSpace(workingDir) == "" {
		return "", false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > 4096 {
		return "", false
	}
	contents, err := os.ReadFile(path)
	if err != nil || len(contents) > 4096 {
		return "", false
	}
	var checkpoint openCodeTaskSessionCheckpoint
	if json.Unmarshal(contents, &checkpoint) != nil || checkpoint.AccountID != accountID || !validOpenCodeSessionID(checkpoint.SessionID) {
		return "", false
	}
	expectedDirectory, err := filepath.Abs(workingDir)
	if err != nil || filepath.Clean(checkpoint.Directory) != filepath.Clean(expectedDirectory) {
		return "", false
	}
	return checkpoint.SessionID, true
}

func validOpenCodeSessionID(id string) bool {
	if !strings.HasPrefix(id, "ses_") || len(id) < 5 || len(id) > 255 {
		return false
	}
	for _, char := range id[4:] {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '_' && char != '-' {
			return false
		}
	}
	return true
}
