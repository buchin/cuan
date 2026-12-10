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

func goalPlanFixture() inboxApprovalPlan {
	return inboxApprovalPlan{
		Title:       "Tebar MCP goal loop",
		Description: "Deliver cross-room search proof, then verify its evidence and close out.",
		ProjectID:   "default",
		Goal:        "Agent chat finds past conversations without asking the PO for a room ID.",
		CompletionCriteria: []string{
			"Tebar MCP done-room found via inbox search with snippet and related task",
			"Bound task session is denied Owner room access",
		},
		Mandate: &inboxGoalMandate{
			AllowFollowup: true,
			MaxFollowups:  2,
			Followups: []inboxGoalFollowup{
				{Title: "Verify Tebar MCP search evidence", Description: "Re-run inbox search for Tebar MCP (status done) and record the snippet, matching message and related task evidence.", CompletionCriteria: []string{"Search returns the matching room with snippet and related task"}},
				{Title: "Post goal close-out", Description: "Post an evidence-backed close-out against the recorded goal criteria.", CompletionCriteria: []string{"Close-out message cites the criterion evidence"}},
			},
		},
	}
}

// goalLineageSetup mirrors phaseLineageSetupForAgent: an owner-approved plan
// whose origin task is done with a succeeded attempt, carrying the
// server-recorded goal mandate block and completion-criteria checklist.
func goalLineageSetup(t *testing.T, plan inboxApprovalPlan) (*Server, db.InboxRequest, *task.TaskDetailResponse) {
	t.Helper()
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	agentID := "agent_lifecycle"
	room := s.resolveConversationContext(ctx, agentID, "").RoomID
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: "owner", AgentID: agentID, RoomID: room, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	raw, _ := json.Marshal(attachmentMessage{Approval: &approvedInboxPlan{Action: "approve", MessageID: db.GenerateUUID(), Plan: plan}})
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: room, AuthorType: "user", AuthorID: "owner", Content: attachmentEnvelope + string(raw), CreatedAt: now, UpdatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}
	instructions := "Cuan managed delegation v1.\n" + plan.Description + "\n\nApproval message: " + q.MessageID + "\nConversation: " + room + goalMandateBlock(plan)
	parent, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", q.MessageID, task.CreateTaskRequest{ProjectID: "default", SourceRoomID: room, Title: plan.Title, Instructions: instructions, AssignedAgent: q.AgentID, ExecutionCategory: task.ExecutionCategoryCode, DoDChecklist: goalOriginDoD(plan)})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, parent.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: q.AgentID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	saved, _ := s.taskSvc.Store().GetTask(ctx, parent.ID)
	saved.Status = task.TaskStatusDone
	if err = s.taskSvc.Store().UpdateTask(ctx, saved); err != nil {
		t.Fatal(err)
	}
	// Keep the code lane occupied so durable launches stay queued during the
	// test without starting an external provider (same trick as phase tests).
	if err = s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "goal-blocker", ProjectID: "default", Title: "Other approved work", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, q, detail
}

func goalRoomTaskCount(t *testing.T, s *Server, room string) int {
	t.Helper()
	rows, err := s.taskSvc.ListTasks(context.Background(), task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func markGoalTaskDone(t *testing.T, s *Server, taskID string) *task.TaskDetailResponse {
	t.Helper()
	ctx := context.Background()
	attempt := &task.TaskAttempt{ID: "attempt-for-" + taskID, TaskID: taskID, RunnerID: "local_terminal", Status: task.AttemptStatusSucceeded, CreatedAt: time.Now().UTC()}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	row, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil || row == nil {
		t.Fatalf("markGoalTaskDone: task %s not found: %v", taskID, err)
	}
	row.Status = task.TaskStatusDone
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	s.taskSvc.FinishTaskLaunches(ctx, taskID, "stopped")
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestGoalFollowupCreatedWithinMandateAfterAcceptedEvidence(t *testing.T) {
	plan := goalPlanFixture()
	s, q, parent := goalLineageSetup(t, plan)
	ctx := context.Background()

	text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
	if !strings.Contains(text, "Next follow-up: Verify Tebar MCP search evidence") {
		t.Fatalf("follow-up not announced: %s", text)
	}
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
		t.Fatalf("room tasks = %d, want origin + 1 follow-up", got)
	}

	childID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":1:input")
	child, err := s.taskSvc.GetTaskDetail(ctx, childID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Title != "Verify Tebar MCP search evidence" {
		t.Fatalf("child title = %q", child.Title)
	}
	if !doDTextsMatch(child.DoDChecklist, goalFollowupDoD(plan.Mandate.Followups[0])) {
		t.Fatalf("child DoD = %+v", child.DoDChecklist)
	}
	for _, want := range []string{
		"Approved goal mandate: " + goalMandateDigest(plan),
		plan.Goal,
		parent.ID,
		"stop and escalate to the PO",
		"at most 2 follow-up task(s)",
	} {
		if !strings.Contains(child.Instructions, want) {
			t.Fatalf("child instructions missing %q:\n%s", want, child.Instructions)
		}
	}
	// Origin itself carries the readable goal/criteria/mandate record.
	for _, want := range []string{"Approved goal mandate: " + goalMandateDigest(plan), "Completion criteria:", "Verify Tebar MCP search evidence"} {
		if !strings.Contains(parent.Instructions, want) {
			t.Fatalf("origin instructions missing %q", want)
		}
	}

	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(child.ID, delegationMessageID("auto-goal-followup:"+parent.ID+":1")))
	if err != nil {
		t.Fatal(err)
	}
	if launch.State != "queued" || launch.SourceRequestID != q.RequestID {
		t.Fatalf("follow-up launch lost original approval: %+v", launch)
	}
	restarted := &Server{taskSvc: s.taskSvc, projectStudioRepo: s.projectStudioRepo, projectSvc: s.projectSvc}
	if _, ok, err := restarted.authorizeSavedTaskLaunch(ctx, *launch, child); err != nil || !ok {
		t.Fatalf("durable goal follow-up authorization rejected: ok=%v err=%v", ok, err)
	}

	// The evidence-based mandate decision is recorded on the origin task.
	freshParent, err := s.taskSvc.GetTaskDetail(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range freshParent.Activities {
		if a != nil && a.ActivityType == goalEvaluationActivity && a.Author == "cuan-plan" && strings.Contains(a.Message, `"followup_created"`) && strings.Contains(a.Message, child.ID) {
			found = true
		}
	}
	if !found {
		t.Fatal("goal follow-up evaluation not recorded on origin")
	}

	// Replay must not duplicate the stored follow-up task.
	_ = s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
		t.Fatalf("replay duplicated follow-up: room tasks = %d", got)
	}
}

func TestGoalFollowupChainStopsAtMandateExhaustion(t *testing.T) {
	s, q, parent := goalLineageSetup(t, goalPlanFixture())
	ctx := context.Background()

	_ = s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
	firstID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":1:input")
	first := markGoalTaskDone(t, s, firstID)

	text := s.enqueueInboxAutoDelegation(ctx, q, first, "Follow-up 1 accepted")
	if !strings.Contains(text, "Next follow-up: Post goal close-out") {
		t.Fatalf("second follow-up not announced: %s", text)
	}
	secondID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":2:input")
	second, err := s.taskSvc.GetTaskDetail(ctx, secondID)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(second.ID, delegationMessageID("auto-goal-followup:"+parent.ID+":2")))
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Server{taskSvc: s.taskSvc, projectStudioRepo: s.projectStudioRepo, projectSvc: s.projectSvc}
	if _, ok, err := restarted.authorizeSavedTaskLaunch(ctx, *launch, second); err != nil || !ok {
		t.Fatalf("second follow-up authorization rejected: ok=%v err=%v", ok, err)
	}

	second = markGoalTaskDone(t, s, secondID)
	text = s.enqueueInboxAutoDelegation(ctx, q, second, "Follow-up 2 accepted")
	if !strings.Contains(text, "no further follow-up") {
		t.Fatalf("exhausted mandate did not stop explicitly: %s", text)
	}
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 3 {
		t.Fatalf("exhausted mandate created a task: room tasks = %d, want 3", got)
	}
	freshSecond, err := s.taskSvc.GetTaskDetail(ctx, secondID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range freshSecond.Activities {
		if a != nil && a.ActivityType == goalEvaluationActivity && strings.Contains(a.Message, `"mandate_exhausted_stop"`) {
			found = true
		}
	}
	if !found {
		t.Fatal("mandate exhaustion stop not recorded on last follow-up")
	}
}

func TestGoalFollowupRequiresAcceptedParentAndIntactMandate(t *testing.T) {
	t.Run("parent not accepted", func(t *testing.T) {
		s, q, parent := goalLineageSetup(t, goalPlanFixture())
		ctx := context.Background()
		row, _ := s.taskSvc.Store().GetTask(ctx, parent.ID)
		row.Status = task.TaskStatusDoing
		if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
			t.Fatal(err)
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.attemptInboxAutoDelegation(ctx, q, detail, "Not accepted"); err == nil {
			t.Fatal("unaccepted parent produced a follow-up")
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 1 {
			t.Fatalf("unaccepted parent created tasks: %d", got)
		}
	})

	t.Run("mandate digest tampered", func(t *testing.T) {
		s, q, parent := goalLineageSetup(t, goalPlanFixture())
		ctx := context.Background()
		row, _ := s.taskSvc.Store().GetTask(ctx, parent.ID)
		row.Instructions = strings.Replace(row.Instructions, "Approved goal mandate: ", "Approved goal mandate: deadbeef", 1)
		// Replace the real digest token too, so only the tampered value remains.
		row.Instructions = strings.Replace(row.Instructions, goalMandateDigest(goalPlanFixture()), "0000000000000000000000000000000000000000", 1)
		if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
			t.Fatal(err)
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.attemptInboxAutoDelegation(ctx, q, detail, "Origin accepted"); err == nil {
			t.Fatal("tampered mandate produced a follow-up")
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 1 {
			t.Fatalf("tampered mandate created tasks: %d", got)
		}
	})
}

func TestGoalFollowupAbsentWithoutMandate(t *testing.T) {
	plan := inboxApprovalPlan{Title: "Plain delivery", Description: "Deliver the requested report.", ProjectID: "default"}
	s, q, parent := goalLineageSetup(t, plan)
	text := s.enqueueInboxAutoDelegation(context.Background(), q, parent, "Done and verified")
	if text != "Done and verified" {
		t.Fatalf("legacy plan changed behavior: %q", text)
	}
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 1 {
		t.Fatalf("legacy plan created a follow-up: %d tasks", got)
	}
}

func TestGoalMandateBlockAndOriginDoD(t *testing.T) {
	plan := goalPlanFixture()
	block := goalMandateBlock(plan)
	for _, want := range []string{
		"Approved goal mandate: " + goalMandateDigest(plan),
		"Goal: " + plan.Goal,
		"- " + plan.CompletionCriteria[0],
		"up to 2 ordered follow-up task(s)",
		"1. Verify Tebar MCP search evidence",
		"2. Post goal close-out",
		"must stop and escalate to the PO",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("mandate block missing %q:\n%s", want, block)
		}
	}
	if dod := goalOriginDoD(plan); len(dod) != 2 || dod[0].Text != plan.CompletionCriteria[0] {
		t.Fatalf("origin DoD = %+v", dod)
	}
	if empty := goalMandateBlock(inboxApprovalPlan{Title: "x"}); empty != "" {
		t.Fatalf("plan without goal data rendered a block: %q", empty)
	}
	// Follow-up without criteria falls back to its title as the checklist.
	if dod := goalFollowupDoD(inboxGoalFollowup{Title: "Only title"}); len(dod) != 1 || dod[0].Text != "Only title" {
		t.Fatalf("title fallback DoD = %+v", dod)
	}
}

func TestGoalFollowupRecoveredFromDurableHandoffIntent(t *testing.T) {
	s, q, parent := goalLineageSetup(t, goalPlanFixture())
	ctx := context.Background()
	decision := inboxReviewEvaluation{Decision: "pass", Explanation: "Origin accepted"}
	if err := s.savePhaseHandoffIntent(ctx, q, parent, parent, decision); err != nil {
		t.Fatal(err)
	}
	// A fresh coordinator recovers the saved intent and creates the mandate
	// follow-up exactly once, without new approval.
	restarted := &Server{taskSvc: s.taskSvc, projectStudioRepo: s.projectStudioRepo, projectSvc: s.projectSvc}
	restarted.recoverPhaseHandoffs(ctx)
	childID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":1:input")
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(childID, delegationMessageID("auto-goal-followup:"+parent.ID+":1")))
	if err != nil || launch.State != "queued" || launch.SourceRequestID != q.RequestID {
		t.Fatalf("goal recovery did not preserve approved launch: %v %+v", err, launch)
	}
	restarted.recoverPhaseHandoffs(ctx)
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
		t.Fatalf("goal recovery duplicated follow-up: room tasks = %d", got)
	}
}

func TestParseInboxApprovalPlanGoalMandateValidation(t *testing.T) {
	build := func(m map[string]any) string {
		raw, _ := json.Marshal(m)
		return "Plan:\n```cuan-approval\n" + string(raw) + "\n```"
	}
	base := func() map[string]any {
		return map[string]any{"title": "Goal loop", "description": "Deliver and verify.", "project_id": "default"}
	}
	followup := func(title string) map[string]any {
		return map[string]any{"title": title, "description": "Do the step.", "completion_criteria": []string{"Evidence recorded"}}
	}

	t.Run("valid mandate defaults max to followup count", func(t *testing.T) {
		m := base()
		m["goal"] = "Outcome"
		m["completion_criteria"] = []string{"Proof A"}
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{followup("Step one"), followup("Step two")}}
		p := parseInboxApprovalPlan(build(m))
		if p == nil || p.Mandate == nil || p.Mandate.MaxFollowups != 2 || len(p.Mandate.Followups) != 2 {
			t.Fatalf("valid mandate rejected or misnormalized: %+v", p)
		}
	})
	t.Run("followups beyond max rejected", func(t *testing.T) {
		m := base()
		m["mandate"] = map[string]any{"allow_followup": true, "max_followups": 1, "followups": []any{followup("One"), followup("Two")}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("unbounded mandate accepted")
		}
	})
	t.Run("duplicate titles rejected", func(t *testing.T) {
		m := base()
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{followup("Same"), followup("same")}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("duplicate mandate titles accepted")
		}
	})
	t.Run("followups without allow rejected", func(t *testing.T) {
		m := base()
		m["mandate"] = map[string]any{"allow_followup": false, "followups": []any{followup("One")}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("follow-ups under a denying mandate accepted")
		}
	})
	t.Run("multiphase plan with mandate rejected", func(t *testing.T) {
		m := base()
		m["description"] = "Phase 1: Data | Phase 2: API"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{followup("One")}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("plan with two advancement mechanisms accepted")
		}
	})
	t.Run("too many criteria rejected", func(t *testing.T) {
		m := base()
		criteria := make([]any, 9)
		for i := range criteria {
			criteria[i] = "Criterion"
		}
		m["completion_criteria"] = criteria
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("oversized criteria accepted")
		}
	})
	t.Run("goal without mandate still records criteria", func(t *testing.T) {
		m := base()
		m["goal"] = "Outcome"
		m["completion_criteria"] = []string{"Proof A", "Proof A", "Proof B"}
		p := parseInboxApprovalPlan(build(m))
		if p == nil || p.Mandate != nil || len(p.CompletionCriteria) != 2 {
			t.Fatalf("goal-only plan rejected or not deduped: %+v", p)
		}
	})
}
