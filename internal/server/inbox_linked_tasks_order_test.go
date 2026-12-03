package server

import (
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestSortInboxLinkedTasksOrdersByLatestActivity(t *testing.T) {
	base := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	items := []*task.TaskItemResponse{
		{
			Task: task.Task{
				ID:        "newer-done",
				Status:    task.TaskStatusDone,
				CreatedAt: base.Add(2 * time.Hour),
				UpdatedAt: base.Add(3 * time.Hour),
			},
		},
		{
			Task: task.Task{
				ID:        "older-requeued",
				Status:    task.TaskStatusBacklog,
				CreatedAt: base,
				UpdatedAt: base.Add(7 * time.Hour),
			},
		},
		{
			Task: task.Task{
				ID:        "retried-by-attempt",
				Status:    task.TaskStatusDoing,
				CreatedAt: base.Add(-2 * time.Hour),
				UpdatedAt: base.Add(4 * time.Hour),
			},
			LatestAttempt: &task.TaskAttempt{
				ID:        "att-2",
				CreatedAt: base.Add(8 * time.Hour),
			},
		},
	}

	sortInboxLinkedTasks(items)

	got := []string{items[0].ID, items[1].ID, items[2].ID}
	want := []string{"retried-by-attempt", "older-requeued", "newer-done"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sorted order = %v, want %v", got, want)
		}
	}
}
