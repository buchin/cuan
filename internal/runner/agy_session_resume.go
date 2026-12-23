package runner

import (
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// isOwnedTaskWorkspace identifies the isolated workspace of an owned code
// task. Provider conversation state may only be reused within that boundary.
func isOwnedTaskWorkspace(workspacesDir string, claim ClaimTaskResponse, current *task.Task, workingDir string, env map[string]string) bool {
	if claim.OwnerID == "" || current == nil {
		return false
	}
	if current.ID == "" || filepath.Base(current.ID) != current.ID || current.ID == "." || current.ID == ".." {
		return false
	}
	lane := task.NormalizeExecutionCategory(current.ExecutionCategory)
	if lane == "" {
		lane = task.ExecutionCategoryCode
	}
	if lane != task.ExecutionCategoryCode || claim.Verification != nil || claim.LiveInspection != nil || claim.PublicationLimits.ReadOnlyRepository {
		return false
	}
	if strings.TrimSpace(env["HOME"]) == "" || strings.TrimSpace(workspacesDir) == "" || strings.TrimSpace(workingDir) == "" {
		return false
	}

	root, err := filepath.Abs(workspacesDir)
	if err != nil {
		return false
	}
	expected := filepath.Join(root, current.ID)
	actual, err := filepath.Abs(workingDir)
	return err == nil && filepath.Clean(actual) == filepath.Clean(expected)
}

// shouldContinueTaskConversation opts into a provider's native session only on
// a later attempt of the same owned developer task. Providers must still bind
// the native session to this exact task workspace and account profile.
func shouldContinueTaskConversation(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string) bool {
	return attempt != nil && attempt.AttemptNumber > 1 && current != nil && attempt.TaskID == current.ID &&
		isOwnedTaskWorkspace(workspacesDir, claim, current, workingDir, env)
}
