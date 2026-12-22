package task

import (
	"context"
	"testing"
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
