package task

import (
	"context"
	"time"
)

// WorkspaceRetentionReader selects only tasks that may have a releasable
// workspace, and pages them before loading task context.
type WorkspaceRetentionReader interface {
	WorkspaceRetentionCandidates(context.Context, int, int) ([]*Task, int, error)
}

// IdleWorkspaceTaskReader selects terminal project tasks old enough for the
// dependency cleanup pass without loading active or recent task history.
type IdleWorkspaceTaskReader interface {
	IdleWorkspaceTasks(context.Context, time.Time, int, int) ([]*Task, int, error)
}
