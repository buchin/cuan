package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// parkPhaseLane occupies the default project's code lane with a started
// launch on the lineage fixture's doing blocker ("phase-blocker"), the
// durable signal IsProjectLaneActive reads (project_tasks_handlers_test.go
// pattern). A bare doing task parks nothing: without a started launch or
// running attempt, lane checks pass and startAuthorizedLaunch would claim
// the next phase and fire a real attempt through the terminal handlers.
// The blocker launch is claimed while it is the only launch present, then
// finished to "started", which also blocks every other candidate in the
// lane — including any second park attempt, so this runs exactly once.
func parkPhaseLane(t *testing.T, s *Server, projectID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	blocker, err := s.taskSvc.Store().GetTask(ctx, "phase-blocker")
	if err != nil || blocker == nil {
		t.Fatalf("phase-blocker missing from lineage fixture: %v", err)
	}
	launch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           blocker.ID,
		ProjectID:        projectID,
		RequestID:        db.GenerateUUID(),
		SourceRequestID:  db.GenerateUUID(),
		OwnerID:          "owner",
		RoomID:           "room-phase-loop",
		AgentID:          "agent_lifecycle",
		InstructionsHash: task.LaunchInstructionsHash(blocker.Instructions),
		CreatedAt:        now.Add(-time.Hour),
		AvailableAt:      now.Add(-time.Hour),
		ExpiresAt:        now.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "phase-loop-worker", launch.ID)
	if err != nil || claimed == nil {
		saved, gerr := s.taskSvc.GetLaunch(ctx, launch.ID)
		t.Fatalf("blocker launch not claimed: claimed=%v err=%v saved=%+v gerr=%v", claimed, err, saved, gerr)
	}
	if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", now, ""); err != nil {
		t.Fatal(err)
	}
	if !s.isProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "") {
		t.Fatal("phase lane not parked by started blocker launch")
	}
}

// passPhaseReview drives one independent review pass through the real
// applyInboxReviewEvaluation gate: a system review message links the task,
// and the verdict is applied exactly as production applies it (accepted
// snapshot, handoff intent, phase auto-delegation). It never bypasses the
// verifier; it invokes it.
func passPhaseReview(t *testing.T, s *Server, roomID, taskID, attemptID, explanation string) string {
	t.Helper()
	ctx := context.Background()
	key := "task-review:" + attemptID
	inputMsgID := delegationMessageID(key + ":input")
	reviewMsg := &db.ProjectMessage{
		ID:         inputMsgID,
		RoomID:     roomID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    "Review result for [/tasks/" + taskID + "]",
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, reviewMsg); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    roomID,
		RequestID: delegationMessageID(key),
		MessageID: inputMsgID,
		ReplyID:   delegationMessageID(key + ":reply"),
		CreatedAt: now,
		Deadline:  now.Add(10 * time.Minute),
	}
	evalJSON, _ := json.Marshal(map[string]string{"decision": "pass", "explanation": explanation, "revision": ""})
	return s.applyInboxReviewEvaluation(ctx, q, string(evalJSON))
}

// succeedPhaseAttempt completes one phase the way a real worker would: a
// succeeded attempt, task in Review with summary and completion evidence.
// The phase must have no attempt yet; inventing a second execution for a
// phase the lane already started would fake the loop.
func succeedPhaseAttempt(t *testing.T, s *Server, taskID, summary, note string) *task.TaskAttempt {
	t.Helper()
	ctx := context.Background()
	d, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Attempts) > 0 {
		t.Fatalf("phase %s already has %d attempt(s); refusing to invent a second execution", taskID, len(d.Attempts))
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, taskID, "agent_lifecycle", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, taskID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	// The terminal handler records this receipt after a read-only run whose
	// repository observation matches its baseline (terminal_handlers.go);
	// inboxReviewRepositoryScope requires exactly this activity, authored
	// by the attempt's own runner, before a pass verdict can be accepted.
	scopeAct := &task.TaskActivity{ID: "repository-scope:" + att.ID, TaskID: taskID, AttemptID: &att.ID, Author: att.RunnerID, ActivityType: "repository_scope_verified", NewStatus: "read_only", Message: "Runner verified unchanged repository state", CreatedAt: time.Now().UTC()}
	if err := s.taskSvc.Store().CreateActivity(ctx, scopeAct); err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := s.taskSvc.UpdateTask(ctx, taskID, "agent_lifecycle", task.UpdateTaskRequest{Status: &review}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateTask(ctx, taskID, "agent_lifecycle", task.UpdateTaskRequest{Summary: &summary, CompleteNote: &note}); err != nil {
		t.Fatal(err)
	}
	// A real worker closes its own checklist through the structured report:
	// AcceptanceGapsFor rejects any incomplete or evidence-free criterion,
	// so mirror that closing here with the actual verification note.
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.DoDChecklist) == 0 {
		t.Fatalf("phase %s has no checklist to close", taskID)
	}
	closed := make([]task.DoDItem, len(detail.DoDChecklist))
	for i, item := range detail.DoDChecklist {
		closed[i] = task.DoDItem{ID: item.ID, Text: item.Text, Completed: true, Evidence: note}
	}
	if _, err := s.taskSvc.UpdateTask(ctx, taskID, "agent_lifecycle", task.UpdateTaskRequest{DoDChecklist: &closed}); err != nil {
		t.Fatal(err)
	}
	return att
}

// TestGoalDrivenPhaseLoopEndToEnd drives the canonical multi-phase loop in
// the existing inboxFixture harness with the lane durably parked:
//
//   - Hop 1: independent review passes Phase 1 -> Phase 1 done, Phase 2
//     created queued with its original approval (never bypassing review,
//     never executed behind the parked lane).
//   - Hop 2: Phase 2 runs to its own succeeded attempt and passing review
//     -> done, and because it is the final phase no successor is created
//     and the active scope is never duplicated.
//
// This proves the loop the coordinator's earlier evidence only exercised
// one hop of.
func TestGoalDrivenPhaseLoopEndToEnd(t *testing.T) {
	s, q1, parent := phaseLineageSetupWithPlan(t, inboxApprovalPlan{Title: "Phase 1: Database Setup", Description: "Phase 1: Database Setup | Phase 2: API Endpoints", ProjectID: "default"})
	ctx := context.Background()
	room := q1.RoomID
	parkPhaseLane(t, s, "default")

	// Hop 1: Phase 1 goes to Review with evidence, then the independent
	// reviewer passes it.
	summary1, note1 := "Database tables created.", "Migration verified."
	reviewStatus := task.TaskStatusReview
	if _, err := s.taskSvc.UpdateTask(ctx, parent.ID, "agent_lifecycle", task.UpdateTaskRequest{Status: &reviewStatus}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateTask(ctx, parent.ID, "agent_lifecycle", task.UpdateTaskRequest{Summary: &summary1, CompleteNote: &note1}); err != nil {
		t.Fatal(err)
	}
	result1 := passPhaseReview(t, s, room, parent.ID, parent.LatestAttempt.ID, "Phase 1 verification passed completely.")
	if !strings.Contains(result1, "Phase 1") {
		t.Fatalf("phase 1 review result missing completion text: %s", result1)
	}
	d1, err := s.taskSvc.GetTaskDetail(ctx, parent.ID)
	if err != nil || d1.Status != task.TaskStatusDone {
		t.Fatalf("phase 1 not done after passing review: err=%v detail=%+v", err, d1)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	var phase2 *task.TaskItemResponse
	for _, item := range tasks {
		if strings.Contains(item.Title, "Phase 2: API Endpoints") {
			phase2 = item
		}
	}
	if phase2 == nil {
		t.Fatalf("phase 2 task was not created by passing phase 1 review; tasks=%v", tasks)
	}
	if phase2.Status == task.TaskStatusDone || phase2.Status == task.TaskStatusBlocked {
		t.Fatalf("phase 2 already terminal before its own review: status=%s", phase2.Status)
	}
	d2pre, err := s.taskSvc.GetTaskDetail(ctx, phase2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d2pre.Attempts) != 0 {
		t.Fatalf("phase 2 executed during handoff (attempts=%d); it must stay queued behind the parked lane", len(d2pre.Attempts))
	}
	t.Logf("hop1 ok: phase1 done, phase2 queued id=%s status=%s", phase2.ID, phase2.Status)

	// Hop 2: Phase 2 runs to its own passing review -> done. It is the
	// final phase in the approved plan, so acceptance must not create a
	// successor or duplicate the active scope.
	att2 := succeedPhaseAttempt(t, s, phase2.ID, "API endpoints implemented.", "Endpoint checks verified.")
	result2 := passPhaseReview(t, s, room, phase2.ID, att2.ID, "Phase 2 verification passed completely.")
	if !strings.Contains(result2, "Phase 2") {
		t.Fatalf("phase 2 review result missing completion text: %s", result2)
	}
	d2, err := s.taskSvc.GetTaskDetail(ctx, phase2.ID)
	if err != nil || d2.Status != task.TaskStatusDone {
		t.Fatalf("final phase not done after passing review: status=%v err=%v", d2.Status, err)
	}
	tasks, err = s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	phase2Count := 0
	for _, item := range tasks {
		if strings.Contains(item.Title, "Phase 2: API Endpoints") {
			phase2Count++
		}
		if strings.Contains(item.Title, "Phase 3") {
			t.Fatalf("unexpected successor phase created after final phase: %s", item.Title)
		}
	}
	if phase2Count != 1 {
		t.Fatalf("final phase duplicated (active scope duplicated): %d copies", phase2Count)
	}
	t.Logf("hop2 ok: phase2 done, exactly one copy, no successor")
}

// TestQueuedDuplicateTwinCloseWithoutExecution proves the twin-close path in
// executeQueuedTaskLaunch actually closes a queued duplicate (same title,
// room, project; twin completed after it queued) as done without creating
// an attempt or running the worker. The duplicate's launch is claimed
// explicitly by ID with a lease token, then executed through the real
// dispatcher entry.
func TestQueuedDuplicateTwinCloseWithoutExecution(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	store := s.taskSvc.Store()

	twin := &task.Task{ID: "twin-done", ProjectID: "default", SourceRoomID: "room-dedup", Title: "Same Work", Status: task.TaskStatusDone, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-90 * time.Minute)}
	if err := store.CreateTask(ctx, twin); err != nil {
		t.Fatal(err)
	}
	dup := &task.Task{ID: "queued-dup", ProjectID: "default", SourceRoomID: "room-dedup", Title: "same work", Instructions: "Do the same work.", Status: task.TaskStatusQueued, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-3 * time.Hour)}
	if err := store.CreateTask(ctx, dup); err != nil {
		t.Fatal(err)
	}
	job, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           dup.ID,
		ProjectID:        dup.ProjectID,
		RequestID:        db.GenerateUUID(),
		SourceRequestID:  db.GenerateUUID(),
		OwnerID:          "owner",
		RoomID:           "room-dedup",
		AgentID:          "agent_lifecycle",
		InstructionsHash: task.LaunchInstructionsHash(dup.Instructions),
		CreatedAt:        now.Add(-3 * time.Hour),
		AvailableAt:      now.Add(-3 * time.Hour),
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "twin-close-worker", job.ID)
	if err != nil || claimed == nil {
		t.Fatalf("launch not claimed: claimed=%v err=%v", claimed, err)
	}
	out := s.executeQueuedTaskLaunch(ctx, *claimed, false)
	t.Logf("twin-close outcome: %s", out)
	if !strings.Contains(out, "not rerun") {
		t.Fatalf("duplicate launch not twin-closed: %s", out)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, dup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone {
		t.Fatalf("queued duplicate not closed: status=%s", after.Status)
	}
	if len(after.Attempts) != 0 {
		t.Fatalf("queued duplicate was executed (attempts=%d), twin-close must not run it", len(after.Attempts))
	}
	saved, err := s.taskSvc.GetLaunch(ctx, job.ID)
	if err != nil || saved.State != "stopped" {
		t.Fatalf("duplicate launch not stopped: %+v %v", saved, err)
	}
	t.Logf("twin-close ok: duplicate done, zero attempts, launch stopped")
}
