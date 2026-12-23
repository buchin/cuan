package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

type providerTaskSessionCheckpoint struct {
	AccountID string `json:"account_id"`
	Directory string `json:"directory"`
	SessionID string `json:"session_id"`
}

// providerTaskSessionCheckpointPath keeps native session state inside the
// isolated clone for a claimed code task, never in a shared project checkout.
func providerTaskSessionCheckpointPath(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string, accountID, fileName string) (string, bool) {
	if strings.TrimSpace(fileName) == "" || attempt == nil || attempt.AttemptNumber <= 0 || current == nil || attempt.TaskID != current.ID || strings.TrimSpace(accountID) == "" {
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
	return filepath.Join(gitDir, fileName), true
}

func readProviderTaskSessionCheckpoint(path, accountID, workingDir string, validSessionID func(string) bool) (string, bool) {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(accountID) == "" || strings.TrimSpace(workingDir) == "" || validSessionID == nil {
		return "", false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 || info.Size() <= 0 || info.Size() > 4096 {
		return "", false
	}
	contents, err := os.ReadFile(path)
	if err != nil || len(contents) > 4096 {
		return "", false
	}
	var checkpoint providerTaskSessionCheckpoint
	if json.Unmarshal(contents, &checkpoint) != nil || checkpoint.AccountID != accountID || !validSessionID(checkpoint.SessionID) {
		return "", false
	}
	expectedDirectory, err := filepath.Abs(workingDir)
	if err != nil || filepath.Clean(checkpoint.Directory) != filepath.Clean(expectedDirectory) {
		return "", false
	}
	return checkpoint.SessionID, true
}

func validCommandCodeSessionID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '_' && char != '-' {
			return false
		}
	}
	return true
}
