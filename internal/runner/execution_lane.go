package runner

import (
	"context"

	"github.com/buchin/cuan/internal/task"
)

// launchReader is the subset of a store needed to classify an attempt by the
// saved launch revision that produced it.
type launchReader interface {
	LaunchForAttempt(ctx context.Context, attemptID string) (*task.TaskLaunch, error)
}

func attemptReadOnly(ctx context.Context, store any, attemptID string) bool {
	reader, ok := store.(launchReader)
	if !ok || attemptID == "" {
		return false
	}
	launch, err := reader.LaunchForAttempt(ctx, attemptID)
	if err != nil || launch == nil {
		return false
	}
	return task.ReadOnlyLaunchRevision(launch.Revision)
}

// taskObservationRunning reports whether the task's in-flight attempt only
// observes the repository. Such a task does not hold the project's git
// deployment lane.
func taskObservationRunning(ctx context.Context, store task.Store, taskID string) bool {
	attempts, err := store.ListAttempts(ctx, taskID)
	if err != nil {
		return false
	}
	for _, a := range attempts {
		if a != nil && a.Status == task.AttemptStatusRunning && attemptReadOnly(ctx, store, a.ID) {
			return true
		}
	}
	return false
}
