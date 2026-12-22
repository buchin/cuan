package task

import (
	"context"
	"errors"
	"time"
)

var (
	ErrAttemptFinal     = errors.New("Attempt has already ended")
	ErrRequestConflict  = errors.New("The task or request has changed. Reload the saved task before trying again")
	ErrTaskActive       = errors.New("Task already has an active execution")
	ErrTaskDuplicate    = errors.New("Task already exists")
	ErrTaskNotFound     = errors.New("Task not found")
	ErrAttemptNotFound  = errors.New("Attempt not found")
	ErrInvalidTaskInput = errors.New("Invalid task input")
)

type Store interface {
	// Task CRUD
	CreateTask(ctx context.Context, t *Task) error
	GetTask(ctx context.Context, id string) (*Task, error)
	ListTasks(ctx context.Context, filter TaskFilter) ([]*Task, error)
	UpdateTask(ctx context.Context, t *Task) error
	DeleteTask(ctx context.Context, id string) error

	// Attempt operations
	CreateAttempt(ctx context.Context, a *TaskAttempt) error
	GetAttempt(ctx context.Context, id string) (*TaskAttempt, error)
	GetLatestAttempt(ctx context.Context, taskID string) (*TaskAttempt, error)
	ListAttempts(ctx context.Context, taskID string) ([]*TaskAttempt, error)
	UpdateAttempt(ctx context.Context, a *TaskAttempt) error

	// Activity log & comments
	CreateActivity(ctx context.Context, act *TaskActivity) error
	ListActivities(ctx context.Context, taskID string) ([]*TaskActivity, error)

	// Log operations
	AppendLogs(ctx context.Context, attemptID string, logs []LogRecord, maxLines int) error
	GetLogs(ctx context.Context, attemptID string, afterID int64, limit int) ([]*LogRecord, error)

	// Concurrency & project status
	IsProjectActive(ctx context.Context, projectID string, excludeTaskID string) (bool, error)
	IsProjectLaneActive(ctx context.Context, projectID string, lane string, excludeTaskID string) (bool, error)
}

// TaskCounter returns the number of tasks matching a filter without loading
// their full records. It lets paginated task lists report totals cheaply.
type TaskCounter interface {
	CountTasks(ctx context.Context, filter TaskFilter) (int, error)
}

// WorkerTaskCounter returns queue and running task counts without loading full
// task records. Stores that do not implement it can keep using ListTasks.
type WorkerTaskCounter interface {
	CountWorkerTasks(ctx context.Context) (queued, running int, err error)
}

// TaskStatusReader exposes cheap status-only reads for periodic watchdog work.
type TaskStatusReader interface {
	HasTasksByStatus(ctx context.Context, status string) (bool, error)
	RecentTaskIDsByStatus(ctx context.Context, status string, limit int) ([]string, error)
	TaskStatusReferences(ctx context.Context, status, instructionsPrefix string) ([]TaskStatusReference, error)
}

// TaskStatusReference is the minimal task context used by periodic watchdogs.
type TaskStatusReference struct {
	ID                string
	Status            string
	SourceRoomID      string
	ManagedDelegation bool
	CreatedAt         time.Time
}

// TaskNotificationReference contains only fields needed to refresh task-backed
// owner notifications. It deliberately excludes instructions and execution
// history, which can be large and are not used by notification polling.
type TaskNotificationReference struct {
	ID              string
	ProjectID       string
	ProjectName     string
	Title           string
	Summary         string
	Status          string
	SourceRoomID    string
	LatestAttemptID string
	UpdatedAt       time.Time
}

type TaskNotificationReferenceReader interface {
	TaskNotificationReferences(ctx context.Context) ([]TaskNotificationReference, error)
}

// TaskNotificationCandidateReader reads only tasks that can create a current
// notification or are still referenced by the owner's retained notifications.
type TaskNotificationCandidateReader interface {
	TaskNotificationCandidates(ctx context.Context, retainedTaskIDs []string) ([]TaskNotificationReference, error)
}

// TaskRefreshState is the compact change token used by clients polling a full
// task detail view. It avoids rereading and retransmitting all attempts and
// activity messages when nothing changed.
type TaskRefreshState struct {
	TaskID                 string    `json:"task_id"`
	UpdatedAt              time.Time `json:"updated_at"`
	Status                 string    `json:"status"`
	LatestAttemptID        string    `json:"latest_attempt_id,omitempty"`
	LatestAttemptStatus    string    `json:"latest_attempt_status,omitempty"`
	ActivityCount          int       `json:"activity_count"`
	latestAttemptCreatedAt time.Time
}

type TaskRefreshStateReader interface {
	TaskRefreshState(ctx context.Context, taskID string) (*TaskRefreshState, error)
}
