package runner

import (
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// shouldContinueAGYTaskConversation opts into AGY's native workspace-keyed
// continuation only for a later attempt of the same owned developer task.
// The provider profile HOME scopes the cache to one authorized account, and
// WorkspacesDir/<task ID> scopes it to one task. If AGY has no saved session for
// that profile/workspace pair, its documented behavior is to start a fresh
// conversation; the runner still sends the complete saved task prompt.
func shouldContinueAGYTaskConversation(workspacesDir string, claim ClaimTaskResponse, current *task.Task, attempt *task.TaskAttempt, workingDir string, env map[string]string) bool {
	if claim.OwnerID == "" || current == nil || attempt == nil || attempt.AttemptNumber <= 1 {
		return false
	}
	if current.ID == "" || attempt.TaskID != current.ID || filepath.Base(current.ID) != current.ID || current.ID == "." || current.ID == ".." {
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
