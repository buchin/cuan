package runner

import (
	"strings"

	"github.com/buchin/cuan/internal/task"
)

const openCodeTaskSessionCheckpointName = "cuan-opencode-task-session.json"

type openCodeTaskSessionCheckpoint = providerTaskSessionCheckpoint

// openCodeTaskSessionCheckpointPath returns a private checkpoint path only for
// an owned code task's isolated clone. Task workspaces are local clones, so a
// symlinked or non-directory .git path is not a valid checkpoint location.
func openCodeTaskSessionCheckpointPath(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string, accountID string) (string, bool) {
	return providerTaskSessionCheckpointPath(workspacesDir, claim, current, attempt, workingDir, env, accountID, openCodeTaskSessionCheckpointName)
}

func readOpenCodeTaskSessionCheckpoint(path, accountID, workingDir string) (string, bool) {
	return readProviderTaskSessionCheckpoint(path, accountID, workingDir, validOpenCodeSessionID)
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
