package task

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestMemoryStoreTaskNotificationCandidates(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	tasks := []Task{
		{ID: "backlog", Status: TaskStatusBacklog},
		{ID: "doing", Status: TaskStatusDoing},
		{ID: "review", Status: TaskStatusReview},
		{ID: "done", Status: TaskStatusDone},
		{ID: "blocked", Status: TaskStatusBlocked},
		{ID: "cancelled", Status: TaskStatusCancelled},
	}
	for i := range tasks {
		if err := store.CreateTask(ctx, &tasks[i]); err != nil {
			t.Fatalf("create task %q: %v", tasks[i].ID, err)
		}
	}

	refs, err := store.TaskNotificationCandidates(ctx, []string{"doing", "cancelled"})
	if err != nil {
		t.Fatalf("read notification candidates: %v", err)
	}
	got := make(map[string]bool, len(refs))
	for _, ref := range refs {
		got[ref.ID] = true
	}
	for _, id := range []string{"review", "done", "blocked", "doing", "cancelled"} {
		if !got[id] {
			t.Errorf("notification candidate %q was omitted", id)
		}
	}
	for _, id := range []string{"backlog"} {
		if got[id] {
			t.Errorf("non-notifying, unretained task %q was included", id)
		}
	}
}

func TestLimitNotificationCandidatesKeepsNewestAndRetainedTasks(t *testing.T) {
	refs := make([]TaskNotificationReference, 0, 152)
	for i := 0; i < 150; i++ {
		refs = append(refs, TaskNotificationReference{
			ID:        fmt.Sprintf("candidate-%03d", i),
			Status:    "done",
			UpdatedAt: time.Unix(int64(i), 0),
		})
	}
	refs = append(refs,
		TaskNotificationReference{ID: "retained-old", Status: "doing", UpdatedAt: time.Unix(-1, 0)},
		TaskNotificationReference{ID: "terminal", Title: "Terminal · background session", Status: "done", UpdatedAt: time.Unix(1000, 0)},
	)

	got := limitNotificationCandidates(refs, []string{"retained-old"})
	if len(got) != notificationTaskCandidateLimit+1 {
		t.Fatalf("expected %d newest and retained tasks, got %d", notificationTaskCandidateLimit+1, len(got))
	}
	seen := make(map[string]bool, len(got))
	for _, ref := range got {
		seen[ref.ID] = true
	}
	if !seen["candidate-149"] || !seen["candidate-050"] || !seen["retained-old"] {
		t.Fatalf("newest and retained tasks were not preserved: %v", seen)
	}
	if seen["candidate-049"] || seen["terminal"] {
		t.Fatalf("older or terminal tasks should not be candidates: %v", seen)
	}
}
