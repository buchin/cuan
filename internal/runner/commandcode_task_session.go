package runner

import "github.com/buchin/cuan/internal/task"

const commandCodeTaskSessionCheckpointName = "cuan-commandcode-task-session.json"

func commandCodeTaskSessionCheckpointPath(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string, accountID string) (string, bool) {
	return providerTaskSessionCheckpointPath(workspacesDir, claim, current, attempt, workingDir, env, accountID, commandCodeTaskSessionCheckpointName)
}

func readCommandCodeTaskSessionCheckpoint(path, accountID, workingDir string) (string, bool) {
	return readProviderTaskSessionCheckpoint(path, accountID, workingDir, validCommandCodeSessionID)
}
