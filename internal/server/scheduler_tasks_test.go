package server

import (
	"context"
	"encoding/json"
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

func TestServer_ExecuteScheduledDevNullShipLogUsesOpsLane(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	p, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	schedTask := &scheduler.ScheduledTask{
		ID:        "sch_devnull_shiplog",
		Title:     "📢 DevNull Daily Ship Log & Story Drafter",
		Prompt:    "Draft the Daily Ship Log for dev-null.sh and submit an Inbox approval proposal. Wait for Owner approval before posting.",
		ProjectID: p.ID,
	}
	if err := s.executeScheduledTask(ctx, schedTask); err != nil {
		t.Fatalf("executeScheduledTask failed: %v", err)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range tasks {
		if item.Title != schedTask.Title {
			continue
		}
		if item.ExecutionCategory != task.ExecutionCategoryOps {
			t.Fatalf("Daily Ship Log approval work entered %q lane, want ops", item.ExecutionCategory)
		}
		if !strings.Contains(item.Instructions, "Setuju & Posting") || !strings.Contains(item.Instructions, "Wait for Owner approval before posting") || !strings.Contains(item.Instructions, devNullShipLogPreflight) || !strings.Contains(item.Instructions, "paling banyak tiga gambar") {
			t.Fatal("ops classification must preflight DevNull signing, enforce the image limit, and retain Inbox approval and human-confirmation requirements")
		}
		return
	}
	t.Fatal("scheduled Daily Ship Log task was not created")
}

func TestServer_ExecuteScheduledDevNullShipLogRepairsLegacyVerifierLane(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	p, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	title := "📢 DevNull Daily Ship Log & Story Drafter"
	instructions := "Buat ringkasan cerita Daily Ship Log dan siapkan proposal persetujuan Inbox untuk dev-null.sh. Jangan posting sebelum Owner menyetujui."
	if inferred := task.InferExecutionCategoryWithStages(title, instructions, nil); inferred != task.ExecutionCategoryCode {
		t.Fatalf("fixture must reproduce generic inference misclassifying the Indonesian draft instruction: got %q", inferred)
	}
	prior, err := s.taskSvc.CreateTask(ctx, "scheduler", task.CreateTaskRequest{
		ProjectID: p.ID, SourceRoomID: "legacy-shiplog-room", Title: title, Instructions: instructions,
		ExecutionCategory: task.ExecutionCategoryCode, Status: task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, prior.ID, "scheduler", task.CreateAttemptRequest{RunnerID: "cuan-runner", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	attempt.Kind = "verification"
	attempt.Status = task.AttemptStatusFailed
	attempt.ErrorMessage = "verification source or target commit is unavailable in the project cache"
	if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, prior.ID)
	if err != nil {
		t.Fatal(err)
	}
	assessment := reviewAssessmentRecord{
		RequestID:        "legacy-shiplog-review",
		InstructionsHash: task.LaunchInstructionsHash(detail.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(detail),
		Assessment: inboxReviewEvaluation{
			RequestedOutcome: "unfinished", VisualInspection: "not_checked", SourceReview: "not_checked",
			Decision: "revise", Finding: "The approval proposal still needs verification.",
			RemainingWork: "publication", Explanation: "The task still needs an Inbox proposal.",
			Revision:      "Submit the existing approved proposal requirements in Inbox.",
			ManagerAction: "replan", ManagerReason: "The code verifier cannot verify an Inbox proposal.",
		},
	}
	assessmentJSON, err := json.Marshal(assessment)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID: "legacy-shiplog-review", TaskID: prior.ID, AttemptID: &attempt.ID,
		ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(assessmentJSON),
	}); err != nil {
		t.Fatal(err)
	}
	detail, err = s.taskSvc.GetTaskDetail(ctx, prior.ID)
	if err != nil {
		t.Fatal(err)
	}
	if action := currentTaskReviewAction(detail); action != "replan" {
		t.Fatalf("fixture review action = %q, want replan; finding=%q", action, currentTaskReviewFinding(detail))
	}

	schedTask := &scheduler.ScheduledTask{
		ID: "sch_devnull_shiplog", Title: title,
		Prompt:    "Draft the Daily Ship Log for dev-null.sh and submit an Inbox approval proposal. Wait for Owner approval before posting.",
		ProjectID: p.ID,
	}
	if err := s.executeScheduledTask(ctx, schedTask); err != nil {
		t.Fatalf("executeScheduledTask recovery failed: %v", err)
	}
	updated, err := s.taskSvc.GetTaskDetail(ctx, prior.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ExecutionCategory != task.ExecutionCategoryOps {
		t.Fatalf("legacy approval-only routine remained in %q lane, want ops", updated.ExecutionCategory)
	}
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("recovery must preserve the blocked state until Cuan resumes the task, got %q", updated.Status)
	}
}

// A recurring routine that fires again while its previous instance is still
// unresolved (queued, doing, review or blocked) must not stack a second task:
// that pile-up is what kept the single code lane permanently behind. A blocked
// instance is only genuine unfinished work when a room can still ask the owner
// about it; the roomless dead end is covered separately below.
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
			room := "1a1a1a1a-1a1a-4a1a-8a1a-1a1a1a1a1a1a"
			if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{SourceRoomID: &room}); err != nil {
				t.Fatalf("bind prior room: %v", err)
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

// A routine instance that is blocked and bound to no room is a dead end and
// must not hold the routine forever.
//
// Every recovery path in the watchdog is scoped to an inbox room
// (orchestrateBlockedInboxTasks, inbox_interruption_recovery, the inspection
// planner all skip SourceRoomID == ""), so a roomless blocked task is never
// re-examined by anything. Meanwhile unresolvedRoutineInstance counted blocked
// as unfinished work, so executeScheduledTask skipped the routine on every
// tick. Production routine sch_43b4a3eccc3e8d30 died exactly this way on
// 2026-12-07: the attempt was interrupted by a lease expiry before a room was
// ever attached, and the daily maintenance run was skipped from then on.
func TestServer_ExecuteScheduledTaskDoesNotDeadlockOnRoomlessBlockedInstance(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	p, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	title := "🛠️ Routine roomless"
	schedTask := &scheduler.ScheduledTask{ID: "sch_roomless", Title: title, Prompt: "do the routine", ProjectID: p.ID}

	prior, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    p.ID,
		Title:        title,
		Instructions: "interrupted before a room was attached",
		Status:       task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block prior: %v", err)
	}
	stored, err := s.taskSvc.GetTaskDetail(ctx, prior.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.SourceRoomID != "" {
		t.Fatalf("fixture must be roomless, got room %q", stored.SourceRoomID)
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
		t.Fatalf("a roomless blocked instance must not stop the routine forever; got %d instance(s) titled %q", count, title)
	}
}

// A routine instance blocked with a room is genuinely waiting for the owner:
// the watchdog can surface it and the owner can decide. That one must still
// suppress a duplicate instance.
func TestServer_ExecuteScheduledTaskSkipsRoomBoundBlockedInstance(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	p, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	title := "🛠️ Routine room-bound"
	schedTask := &scheduler.ScheduledTask{ID: "sch_roombound", Title: title, Prompt: "do the routine", ProjectID: p.ID}

	prior, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    p.ID,
		Title:        title,
		Instructions: "parked awaiting the owner",
		Status:       task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	room := "0f0f0f0f-0f0f-4f0f-8f0f-0f0f0f0f0f0f"
	if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{SourceRoomID: &room}); err != nil {
		t.Fatalf("bind room: %v", err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, prior.ID, "owner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block prior: %v", err)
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
	if count != 1 {
		t.Fatalf("a room-bound blocked instance is real unfinished work; got %d instances", count)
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
