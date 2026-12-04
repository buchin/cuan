package server

import (
	"context"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/task"
)

func TestServer_ExecuteScheduledTask(t *testing.T) {
	s, _ := setupTestChatServer(t)

	p, err := s.projectSvc.EnsureDefault(context.Background())
	if err != nil {
		t.Fatalf("EnsureDefault failed: %v", err)
	}

	schedTask := &scheduler.ScheduledTask{
		ID:        "sch_test_1",
		Title:     "🛠️ Routine Health Check",
		Prompt:    "Run system check and verify code health",
		ProjectID: p.ID,
	}

	ctx := context.Background()
	err = s.executeScheduledTask(ctx, schedTask)
	if err != nil {
		t.Fatalf("executeScheduledTask failed: %v", err)
	}

	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks failed: %v", err)
	}

	found := false
	for _, tItem := range tasks {
		if tItem.Title == schedTask.Title && strings.HasPrefix(tItem.Instructions, schedTask.Prompt) {
			found = true
			if tItem.Status != task.TaskStatusQueued {
				t.Errorf("expected task status %q, got %q", task.TaskStatusQueued, tItem.Status)
			}
			if tItem.ProjectID != p.ID {
				t.Errorf("expected task project %q, got %q", p.ID, tItem.ProjectID)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected created task for routine not found in task service")
	}
}

// A recurring routine that fires again while its previous instance is still
// unresolved (queued, doing, review or blocked) must not stack a second task:
// that pile-up is what kept the single code lane permanently behind.
func TestServer_ExecuteScheduledTaskSkipsWhilePriorInstanceUnresolved(t *testing.T) {
	for _, status := range []string{
		task.TaskStatusQueued,
		task.TaskStatusDoing,
		task.TaskStatusReview,
		task.TaskStatusBlocked,
	} {
		t.Run(status, func(t *testing.T) {
			s, _ := setupTestChatServer(t)
			ctx := context.Background()
			p, err := s.projectSvc.EnsureDefault(ctx)
			if err != nil {
				t.Fatal(err)
			}
			title := "📢 Routine " + status
			schedTask := &scheduler.ScheduledTask{ID: "sch_" + status, Title: title, Prompt: "do the routine", ProjectID: p.ID}

			prior, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
				ProjectID:    p.ID,
				Title:        title,
				Instructions: "prior run",
				Status:       task.TaskStatusQueued,
			})
			if err != nil {
				t.Fatal(err)
			}
			if status != task.TaskStatusQueued {
				want := status
				if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{Status: &want}); err != nil {
					t.Fatalf("move prior to %s: %v", status, err)
				}
			}

			if err := s.executeScheduledTask(ctx, schedTask); err != nil {
				t.Fatalf("executeScheduledTask should be a no-op success: %v", err)
			}

			tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, item := range tasks {
				if item.Title == title {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("expected only the prior %s instance, got %d tasks titled %q (prior %s)", status, count, title, prior.ID)
			}
		})
	}
}

// Once the prior instance is terminal (cancelled), the routine must be free to run again.
func TestServer_ExecuteScheduledTaskRunsAfterPriorInstanceTerminal(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	p, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	title := "📢 Routine daily"
	schedTask := &scheduler.ScheduledTask{ID: "sch_done", Title: title, Prompt: "do the routine", ProjectID: p.ID}

	cancelled := task.TaskStatusCancelled
	prior, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    p.ID,
		Title:        title,
		Instructions: "already finished",
		Status:       task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{Status: &cancelled}); err != nil {
		t.Fatalf("cancel prior: %v", err)
	}

	if err := s.executeScheduledTask(ctx, schedTask); err != nil {
		t.Fatalf("executeScheduledTask failed: %v", err)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, item := range tasks {
		if item.Title == title {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected a new instance alongside the done one, got %d", count)
	}
}
