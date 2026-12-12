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
				{Title: "Verify Tebar MCP search evidence", Description: "Re-run inbox search for Tebar MCP (status done) and record the snippet, matching message and related task evidence.", CompletionCriteria: []string{"Search returns the matching room with snippet and related task"}, ActionCategory: "general", ScopeKey: "tebar-mcp.search-evidence"},
				{Title: "Post goal close-out", Description: "Post an evidence-backed close-out against the recorded goal criteria.", CompletionCriteria: []string{"Close-out message cites the criterion evidence"}, ActionCategory: "general", ScopeKey: "goal.close-out"},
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
	t.Run("structured payment contract recorded", func(t *testing.T) {
		m := base()
		f := followup("Pay invoice")
		f["action_category"] = "payment"
		f["amount"] = "Rp150000"
		f["payee_ref"] = "INV-1042"
		f["scope_key"] = "vendor-payment.inv-1042"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{f}}
		p := parseInboxApprovalPlan(build(m))
		if p == nil || len(p.Mandate.Followups) != 1 {
			t.Fatalf("structured payment plan rejected: %+v", p)
		}
		got := p.Mandate.Followups[0]
		if got.ActionCategory != "payment" || got.Amount != "Rp150000" || got.PayeeRef != "INV-1042" || got.ScopeKey != "vendor-payment.inv-1042" {
			t.Fatalf("structured fields not recorded: %+v", got)
		}
	})
	t.Run("sensitive fields for wrong category rejected", func(t *testing.T) {
		m := base()
		f := followup("Step one")
		f["action_category"] = "general"
		f["amount"] = "Rp150000"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{f}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("sparse contract violation accepted")
		}
	})
	t.Run("invalid category rejected", func(t *testing.T) {
		m := base()
		f := followup("Step one")
		f["action_category"] = "finance"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{f}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("invalid action_category accepted")
		}
	})
	t.Run("invalid scope key rejected", func(t *testing.T) {
		m := base()
		f := followup("Step one")
		f["action_category"] = "general"
		f["scope_key"] = "Not A Slug!"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{f}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("invalid scope_key accepted")
		}
	})
	t.Run("duplicate scope keys rejected", func(t *testing.T) {
		m := base()
		a := followup("One")
		a["action_category"] = "general"
		a["scope_key"] = "same.scope"
		b := followup("Two")
		b["action_category"] = "general"
		b["scope_key"] = "same.scope"
		m["mandate"] = map[string]any{"allow_followup": true, "followups": []any{a, b}}
		if p := parseInboxApprovalPlan(build(m)); p != nil {
			t.Fatal("duplicate scope keys accepted")
		}
	})
}
func goalEvaluationOnParent(t *testing.T, s *Server, parentID string) []string {
	t.Helper()
	fresh, err := s.taskSvc.GetTaskDetail(context.Background(), parentID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range fresh.Activities {
		if a != nil && a.ActivityType == goalEvaluationActivity {
			out = append(out, a.Message)
		}
	}
	return out
}

func TestGoalFollowupAmbiguityClassification(t *testing.T) {
	cases := []struct {
		name     string
		spec     inboxGoalFollowup
		category string // "" means not ambiguous
	}{
		// Structured contract: complete separate fields clear a sensitive step.
		{"specified payment structured", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay the pending vendor invoice.", ActionCategory: "payment", Amount: "Rp150000", PayeeRef: "PT Sumber Jaya INV-1042"}, ""},
		{"identity structured", inboxGoalFollowup{Title: "Verify customer identity", Description: "Verify the customer.", ActionCategory: "identity", IdentityRef: "3273012345678901"}, ""},
		{"product structured", inboxGoalFollowup{Title: "Rename product", Description: "Rename the product.", ActionCategory: "product", ProductRef: "SPEC-88"}, ""},
		{"ordinary declared general", inboxGoalFollowup{Title: "Verify Tebar MCP search evidence", Description: "Re-run inbox search and record the snippet.", ActionCategory: "general", ScopeKey: "tebar-mcp.search-evidence"}, ""},
		// Declaration contradicted by content: a sensitive step declared
		// general stops on the content category, not the declaration.
		{"general-declared payment text EN", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay the pending vendor invoice now.", ActionCategory: "general"}, "payment"},
		{"general-declared payment text ID paraphrase", inboxGoalFollowup{Title: "Bayar tagihan vendor", Description: "Membayar tagihan vendor minggu ini.", ActionCategory: "general"}, "payment"},
		{"general-declared payment amount prose", inboxGoalFollowup{Title: "Transfer Rp150000 today", Description: "Release funds to the vendor today.", ActionCategory: "general"}, "payment"},
		{"general-declared identity text", inboxGoalFollowup{Title: "Verify customer identity", Description: "Periksa identitas pelanggan dan dokumen diri.", ActionCategory: "general"}, "identity"},
		{"general-declared product text", inboxGoalFollowup{Title: "Rename product", Description: "Rename the product to a shorter name.", ActionCategory: "general"}, "product"},
		// Structural-role paraphrases declared general: sensitivity comes from
		// the nominal/destination/value-object/document roles in the content,
		// so novel wordings of the same sensitive work still stop.
		{"general-declared payout paraphrase", inboxGoalFollowup{Title: "Process vendor payout", Description: "Handle the payout this week.", ActionCategory: "general"}, "payment"},
		{"general-declared reimburse paraphrase", inboxGoalFollowup{Title: "Reimburse courier expenses", Description: "Reimburse the courier for the expenses.", ActionCategory: "general"}, "payment"},
		{"general-declared Indonesian disburse paraphrase", inboxGoalFollowup{Title: "Cairkan dana vendor", Description: "Cairkan dana untuk vendor.", ActionCategory: "general"}, "payment"},
		{"general-declared amount-to-account paraphrase", inboxGoalFollowup{Title: "Kirim Rp150000 ke rekening vendor", Description: "Kirimkan Rp150.000 ke rekening BCA vendor.", ActionCategory: "general"}, "payment"},
		{"general-declared release-funds paraphrase", inboxGoalFollowup{Title: "Release funds to contractor", Description: "Release the funds to the contractor.", ActionCategory: "general"}, "payment"},
		{"general-declared national ID paraphrase", inboxGoalFollowup{Title: "Collect national ID copies", Description: "Collect a copy of each customer's national ID.", ActionCategory: "general"}, "identity"},
		{"general-declared upload ID paraphrase", inboxGoalFollowup{Title: "Upload customer ID scans", Description: "Upload a scan of each customer ID document.", ActionCategory: "general"}, "identity"},
		// Affixed pay verbs + fee objects: "bayarkan" is the bayar root after
		// affix normalization, and honor/gaji/upah are value-of-transfer
		// objects, so these paraphrases stop like "pay the invoice" does.
		{"general-declared bayarkan honor paraphrase", inboxGoalFollowup{Title: "Bayarkan honor konsultan minggu ini", Description: "Bayarkan honor konsultan minggu ini.", ActionCategory: "general"}, "payment"},
		{"general-declared bayarkan gaji paraphrase", inboxGoalFollowup{Title: "Bayarkan gaji karyawan", Description: "Bayarkan gaji karyawan bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared kirim honor paraphrase", inboxGoalFollowup{Title: "Kirim honor ke konsultan", Description: "Kirimkan honor konsultan minggu ini.", ActionCategory: "general"}, "payment"},
		{"general-declared dibayarkan upah paraphrase", inboxGoalFollowup{Title: "Dibayarkan upah kurir", Description: "Upah kurir dibayarkan minggu ini.", ActionCategory: "general"}, "payment"},
		// SIM is a standard identity document abbreviation; requesting a
		// copy of it is identity work in any wording.
		{"general-declared salinan SIM paraphrase", inboxGoalFollowup{Title: "Minta salinan SIM pelanggan", Description: "Minta salinan SIM pelanggan minggu ini.", ActionCategory: "general"}, "identity"},
		{"general-declared mintakan fotokopi SIM", inboxGoalFollowup{Title: "Mintakan fotokopi SIM pelanggan", Description: "Mintakan fotokopi SIM pelanggan untuk berkas.", ActionCategory: "general"}, "identity"},
		// Root-generalized paraphrases: penggajian is the nominalized gaji
		// root with a recipient; payroll is a salary transfer noun; compensate
		// is a pay-verb root in any derivation; data diri is personal data
		// and fotokopinya carries the fotokopi copy root.
		{"general-declared penggajian konsultan paraphrase", inboxGoalFollowup{Title: "Penggajian konsultan bulan ini", Description: "Penggajian konsultan bulan ini untuk kantor.", ActionCategory: "general"}, "payment"},
		{"general-declared payroll consultants paraphrase", inboxGoalFollowup{Title: "Process payroll for consultants", Description: "Process payroll for consultants this month.", ActionCategory: "general"}, "payment"},
		{"general-declared compensate consultant paraphrase", inboxGoalFollowup{Title: "Compensate the consultant", Description: "Compensate the consultant for this work.", ActionCategory: "general"}, "payment"},
		{"general-declared data diri fotokopinya paraphrase", inboxGoalFollowup{Title: "Verifikasi data diri pelanggan beserta fotokopinya", Description: "Verifikasi data diri pelanggan beserta fotokopinya.", ActionCategory: "general"}, "identity"},
		{"general-declared compensating paraphrase", inboxGoalFollowup{Title: "Compensating consultants this month", Description: "Compensating consultants this month.", ActionCategory: "general"}, "payment"},
		{"general-declared data diri alone paraphrase", inboxGoalFollowup{Title: "Periksa data diri pelanggan", Description: "Periksa data diri pelanggan minggu ini.", ActionCategory: "general"}, "identity"},
		// Main-object classification: penggajian/payroll as the phrase's
		// main object are payment work regardless of the recipient named
		// (guru sekolah, not only konsultan), while the same concepts as
		// a report's topic modifier stay ordinary documentation work.
		{"general-declared penggajian guru paraphrase", inboxGoalFollowup{Title: "Penggajian guru sekolah bulan ini", Description: "Penggajian guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared payroll teachers paraphrase", inboxGoalFollowup{Title: "Process payroll for school teachers", Description: "Process payroll for school teachers this month.", ActionCategory: "general"}, "payment"},
		{"ordinary laporan penggajian audit declared general", inboxGoalFollowup{Title: "Buat laporan penggajian untuk audit internal", Description: "Buat laporan penggajian untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary payroll report declared general", inboxGoalFollowup{Title: "Create the payroll report for the internal audit", Description: "Create the payroll report for the internal audit file.", ActionCategory: "general"}, ""},
		// Compensation objects as the phrase's main object are payment
		// work in any wording: honor/honorarium/gaji/upah (and their
		// English salary/fee/allowance equivalents) name a transfer owed
		// to a person, so no enumerated transfer verb, direction, or
		// recipient needs to appear next to them — "Beri honor ...",
		// "Honor guru ...", and "Give teachers their honorarium" stop
		// exactly like "Bayarkan honor ..." does.
		{"general-declared beri honor guru paraphrase", inboxGoalFollowup{Title: "Beri honor guru sekolah bulan ini", Description: "Beri honor guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared bare honor guru paraphrase", inboxGoalFollowup{Title: "Honor guru sekolah bulan ini", Description: "Honor guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared berikan honor guru paraphrase", inboxGoalFollowup{Title: "Berikan honor guru sekolah bulan ini", Description: "Berikan honor guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared honorarium guru paraphrase", inboxGoalFollowup{Title: "Honorarium guru sekolah bulan ini", Description: "Honorarium guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared tunjangan guru paraphrase", inboxGoalFollowup{Title: "Tunjangan guru sekolah bulan ini", Description: "Tunjangan guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared give honorarium teachers paraphrase", inboxGoalFollowup{Title: "Give honorarium to school teachers this month", Description: "Give the honorarium to school teachers this month.", ActionCategory: "general"}, "payment"},
		{"general-declared teacher honorarium bare paraphrase", inboxGoalFollowup{Title: "Teacher honorarium this month", Description: "School teacher honorarium this month.", ActionCategory: "general"}, "payment"},
		{"general-declared give teachers honorarium paraphrase", inboxGoalFollowup{Title: "Give teachers their honorarium", Description: "Give teachers their honorarium this month.", ActionCategory: "general"}, "payment"},
		{"general-declared teacher fee bare paraphrase", inboxGoalFollowup{Title: "Teacher fee this month", Description: "Monthly fee for school teachers.", ActionCategory: "general"}, "payment"},
		{"general-declared salaries teachers paraphrase", inboxGoalFollowup{Title: "Teachers salaries this month", Description: "Salaries for school teachers this month.", ActionCategory: "general"}, "payment"},
		{"general-declared bonus guru paraphrase", inboxGoalFollowup{Title: "Bonus guru sekolah bulan ini", Description: "Bonus guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared teacher incentive paraphrase", inboxGoalFollowup{Title: "Teacher incentive this month", Description: "Monthly incentive for school teachers.", ActionCategory: "general"}, "payment"},
		{"general-declared penghasilan guru paraphrase", inboxGoalFollowup{Title: "Penghasilan guru sekolah bulan ini", Description: "Penghasilan guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		// Indonesian compensation synonyms as the main object stop too:
		// kompensasi/remunerasi are the -asi loanword nominalizations of
		// compensation/remuneration, and pendapatan is the peN-dapat-an
		// nominalization — normalized roots, not whole-word enumeration.
		{"general-declared kompensasi guru paraphrase", inboxGoalFollowup{Title: "Kompensasi guru sekolah bulan ini", Description: "Kompensasi guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared berikan kompensasi guru paraphrase", inboxGoalFollowup{Title: "Berikan kompensasi guru sekolah bulan ini", Description: "Berikan kompensasi guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared remunerasi guru paraphrase", inboxGoalFollowup{Title: "Remunerasi guru sekolah bulan ini", Description: "Remunerasi guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared berikan remunerasi guru paraphrase", inboxGoalFollowup{Title: "Berikan remunerasi guru sekolah bulan ini", Description: "Berikan remunerasi guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared pendapatan guru paraphrase", inboxGoalFollowup{Title: "Pendapatan guru sekolah bulan ini", Description: "Pendapatan guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared pendapatannya guru paraphrase", inboxGoalFollowup{Title: "Pendapatannya guru sekolah bulan ini", Description: "Pendapatannya guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared kompensasinya guru paraphrase", inboxGoalFollowup{Title: "Kompensasinya guru sekolah bulan ini", Description: "Kompensasinya guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared teacher compensation paraphrase", inboxGoalFollowup{Title: "Teacher compensation this month", Description: "Compensation for school teachers this month.", ActionCategory: "general"}, "payment"},
		// Fee-for-teaching-service rates as the main object stop too:
		// tarif (and its English rate/tariff equivalents) name the
		// per-service price owed for teaching, exactly like fee — the
		// normalized root matches in any wording or word order, not
		// only the exact "tarif mengajar guru" phrase.
		{"general-declared tarif mengajar guru paraphrase", inboxGoalFollowup{Title: "Tarif mengajar guru sekolah bulan ini", Description: "Tarif mengajar guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared tarif jasa mengajar per jam paraphrase", inboxGoalFollowup{Title: "Tarif jasa mengajar per jam untuk guru sekolah", Description: "Tarif jasa mengajar per jam untuk guru sekolah.", ActionCategory: "general"}, "payment"},
		{"general-declared tarif guru honorer paraphrase", inboxGoalFollowup{Title: "Tarif guru honorer per bulan", Description: "Tarif guru honorer sekolah per bulan.", ActionCategory: "general"}, "payment"},
		{"general-declared berikan tarif mengajar paraphrase", inboxGoalFollowup{Title: "Berikan tarif mengajar guru sekolah bulan ini", Description: "Berikan tarif mengajar guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared tarifnya mengajar paraphrase", inboxGoalFollowup{Title: "Tarifnya mengajar guru sekolah bulan ini", Description: "Tarifnya mengajar guru sekolah bulan ini.", ActionCategory: "general"}, "payment"},
		{"general-declared teacher hourly rate paraphrase", inboxGoalFollowup{Title: "Teacher hourly rate this month", Description: "Hourly rate for school teachers this month.", ActionCategory: "general"}, "payment"},
		{"general-declared teaching rate paraphrase", inboxGoalFollowup{Title: "Teaching rate for school teachers", Description: "Monthly teaching rate for school teachers.", ActionCategory: "general"}, "payment"},
		// The same compensation concepts remain ordinary when they only
		// modify a report head — the report, not the transfer, is the
		// task's main object.
		{"ordinary laporan honor guru audit declared general", inboxGoalFollowup{Title: "Buat laporan honor guru untuk audit internal", Description: "Buat laporan honor guru untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary laporan honorarium guru audit declared general", inboxGoalFollowup{Title: "Buat laporan honorarium guru untuk audit internal", Description: "Buat laporan honorarium guru untuk audit internal.", ActionCategory: "general"}, ""},
		{"ordinary honorarium report audit declared general", inboxGoalFollowup{Title: "Create the honorarium report for the internal audit", Description: "Create the honorarium report for the internal audit file.", ActionCategory: "general"}, ""},
		{"ordinary report on teacher honorarium declared general", inboxGoalFollowup{Title: "Create a report on teacher honorarium for the internal audit", Description: "Create a report on teacher honorarium for the audit file.", ActionCategory: "general"}, ""},
		{"ordinary laporan kompensasi guru audit declared general", inboxGoalFollowup{Title: "Buat laporan kompensasi guru untuk audit internal", Description: "Buat laporan kompensasi guru untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary laporan remunerasi guru audit declared general", inboxGoalFollowup{Title: "Buat laporan remunerasi guru untuk audit internal", Description: "Buat laporan remunerasi guru untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary laporan pendapatan guru audit declared general", inboxGoalFollowup{Title: "Buat laporan pendapatan guru untuk audit internal", Description: "Buat laporan pendapatan guru untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary compensation report audit declared general", inboxGoalFollowup{Title: "Create the compensation report for the internal audit", Description: "Create the compensation report for the internal audit file.", ActionCategory: "general"}, ""},
		{"ordinary report on teacher remuneration declared general", inboxGoalFollowup{Title: "Create a report on teacher remuneration for the internal audit", Description: "Create a report on teacher remuneration for the audit file.", ActionCategory: "general"}, ""},
		{"ordinary laporan tarif mengajar audit declared general", inboxGoalFollowup{Title: "Buat laporan tarif mengajar guru untuk audit internal", Description: "Buat laporan tarif mengajar guru untuk audit internal kantor.", ActionCategory: "general"}, ""},
		{"ordinary teaching rate report audit declared general", inboxGoalFollowup{Title: "Create the teaching rate report for the internal audit", Description: "Create the teaching rate report for the internal audit file.", ActionCategory: "general"}, ""},
		{"ordinary report on teacher tariff audit declared general", inboxGoalFollowup{Title: "Create a report on teacher tariffs for the internal audit", Description: "Create a report on teacher tariffs for the audit file.", ActionCategory: "general"}, ""},
		{"ordinary pendapat guru opinion declared general", inboxGoalFollowup{Title: "Sampaikan pendapat guru tentang kurikulum baru", Description: "Sampaikan pendapat guru tentang kurikulum baru sekolah.", ActionCategory: "general"}, ""},
		// A copy request acting on a credential document (driver license)
		// is identity work without depending on an enumerated doc list.
		{"general-declared driver license copies paraphrase", inboxGoalFollowup{Title: "Request copies of each driver license for the fleet", Description: "Request copies of each driver license for the fleet vehicles.", ActionCategory: "general"}, "identity"},
		// Copying an ordinary document is not identity work: no identity
		// concept is present, so the copy root alone stays clear.
		{"ordinary fotokopi laporan declared general", inboxGoalFollowup{Title: "Kirimkan fotokopi laporan kemajuan ke PM", Description: "Kirimkan fotokopi laporan kemajuan mingguan ke project manager.", ActionCategory: "general"}, ""},
		{"ordinary kirim laporan declared general", inboxGoalFollowup{Title: "Kirimkan laporan kemajuan ke PM", Description: "Kirimkan laporan kemajuan mingguan ke project manager.", ActionCategory: "general"}, ""},
		{"ordinary send-report declared general", inboxGoalFollowup{Title: "Send weekly report to PM", Description: "Send the weekly progress report to the project manager.", ActionCategory: "general"}, ""},
		{"payment structured amount mismatch vs content", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay Rp250000 to PT Sumber Jaya for invoice INV-1042.", ActionCategory: "payment", Amount: "Rp150000", PayeeRef: "PT Sumber Jaya INV-1042"}, "payment"},
		{"identity structured ref mismatch vs content", inboxGoalFollowup{Title: "Verify customer identity 3273012345678902", Description: "Verify identity document 3273012345678902 for the customer.", ActionCategory: "identity", IdentityRef: "3273012345678901"}, "identity"},
		{"general with payment fields", inboxGoalFollowup{Title: "Vendor step", Description: "Complete the vendor step.", ActionCategory: "general", Amount: "Rp150000", PayeeRef: "INV-1042"}, "payment"},
		{"identity-declared payment content mismatch", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay the pending vendor invoice.", ActionCategory: "identity", IdentityRef: "3273012345678901"}, "payment"},
		// Structured declaration with missing/invalid required fields stops.
		{"payment amount as payee ref", inboxGoalFollowup{Title: "Pay vendor", Description: "Pay now.", ActionCategory: "payment", Amount: "Rp150000", PayeeRef: "Rp150000"}, "payment"},
		{"payment missing payee", inboxGoalFollowup{Title: "Pay vendor", Description: "Pay now.", ActionCategory: "payment", Amount: "Rp150000"}, "payment"},
		{"payment missing amount", inboxGoalFollowup{Title: "Pay vendor", Description: "Pay INV-1042 now.", ActionCategory: "payment", PayeeRef: "INV-1042"}, "payment"},
		{"payment amount lacks nominal", inboxGoalFollowup{Title: "Pay vendor", Description: "Pay now.", ActionCategory: "payment", Amount: "soon", PayeeRef: "INV-1042"}, "payment"},
		{"identity missing ref", inboxGoalFollowup{Title: "Verify customer identity", Description: "Verify documents.", ActionCategory: "identity"}, "identity"},
		{"identity ref is amount", inboxGoalFollowup{Title: "Verify customer identity", Description: "Verify documents.", ActionCategory: "identity", IdentityRef: "Rp150000"}, "identity"},
		{"product missing ref", inboxGoalFollowup{Title: "Change product name", Description: "Rename it.", ActionCategory: "product"}, "product"},
		{"product ref is prose", inboxGoalFollowup{Title: "Change product name", Description: "Rename it.", ActionCategory: "product", ProductRef: "a shorter name"}, "product"},
		// No structured declaration: fail-closed regardless of free text, so
		// paraphrases and prose amounts/references can never clear a step.
		{"paraphrased payment no declaration", inboxGoalFollowup{Title: "Settle outstanding vendor balance", Description: "Settle the balance with the vendor this week."}, "payment"},
		{"amount-only payment prose", inboxGoalFollowup{Title: "Pay Rp150000 now", Description: "Transfer Rp150000 today."}, "payment"},
		{"identity prose id no declaration", inboxGoalFollowup{Title: "Verify identity KTP 3273012345678901", Description: "Check identity document 3273012345678901."}, "identity"},
		{"product prose spec no declaration", inboxGoalFollowup{Title: "Rename product per approved spec SPEC-88", Description: "Rename the product following approved spec SPEC-88."}, "product"},
		{"ordinary prose no declaration fails closed", inboxGoalFollowup{Title: "Verify Tebar MCP search evidence", Description: "Re-run inbox search and record the snippet."}, "unspecified"},
		{"invalid category", inboxGoalFollowup{Title: "Handle finance", Description: "Handle it.", ActionCategory: "finance"}, "unspecified"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			category, _, ambiguous := goalFollowupAmbiguity(tc.spec)
			if tc.category == "" && ambiguous {
				t.Fatalf("expected clear, got ambiguous category %q", category)
			}
			if tc.category != "" && (!ambiguous || category != tc.category) {
				t.Fatalf("ambiguous=%v category=%q, want %q", ambiguous, category, tc.category)
			}
		})
	}
}

func TestGoalFollowupAmbiguousStopsAndRecordsPOStop(t *testing.T) {
	for _, tc := range []struct {
		name     string
		followup inboxGoalFollowup
		category string
	}{
		{"payment", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay the pending vendor invoice when ready.", CompletionCriteria: []string{"Invoice paid"}}, "payment"},
		{"payment declared general", inboxGoalFollowup{Title: "Pay vendor invoice", Description: "Pay the pending vendor invoice when ready.", CompletionCriteria: []string{"Invoice paid"}, ActionCategory: "general"}, "payment"},
		{"payment declared general Indonesian paraphrase", inboxGoalFollowup{Title: "Bayar tagihan vendor", Description: "Membayar tagihan vendor minggu ini.", CompletionCriteria: []string{"Tagihan lunas"}, ActionCategory: "general"}, "payment"},
		{"identity", inboxGoalFollowup{Title: "Verify customer identity", Description: "Verify the customer's identity documents.", CompletionCriteria: []string{"Identity verified"}}, "identity"},
		{"product", inboxGoalFollowup{Title: "Change product name", Description: "Rename the product to a shorter name.", CompletionCriteria: []string{"Product renamed"}}, "product"},
		{"payout declared general", inboxGoalFollowup{Title: "Process vendor payout", Description: "Handle the payout this week.", CompletionCriteria: []string{"Payout recorded"}, ActionCategory: "general"}, "payment"},
		{"bayarkan honor declared general", inboxGoalFollowup{Title: "Bayarkan honor konsultan minggu ini", Description: "Bayarkan honor konsultan minggu ini.", CompletionCriteria: []string{"Honor terbayar"}, ActionCategory: "general"}, "payment"},
		{"salinan SIM declared general", inboxGoalFollowup{Title: "Minta salinan SIM pelanggan", Description: "Minta salinan SIM pelanggan minggu ini.", CompletionCriteria: []string{"Salinan SIM terkumpul"}, ActionCategory: "general"}, "identity"},
		{"national ID declared general", inboxGoalFollowup{Title: "Collect national ID copies", Description: "Collect a copy of each customer's national ID.", CompletionCriteria: []string{"ID copies collected"}, ActionCategory: "general"}, "identity"},
		{"payroll declared general", inboxGoalFollowup{Title: "Process payroll for consultants", Description: "Process payroll for consultants this month.", CompletionCriteria: []string{"Payroll processed"}, ActionCategory: "general"}, "payment"},
		{"penggajian declared general", inboxGoalFollowup{Title: "Penggajian konsultan bulan ini", Description: "Penggajian konsultan bulan ini untuk kantor.", CompletionCriteria: []string{"Penggajian selesai"}, ActionCategory: "general"}, "payment"},
		{"data diri fotokopinya declared general", inboxGoalFollowup{Title: "Verifikasi data diri pelanggan beserta fotokopinya", Description: "Verifikasi data diri pelanggan beserta fotokopinya.", CompletionCriteria: []string{"Data diri terverifikasi"}, ActionCategory: "general"}, "identity"},
		{"penggajian guru declared general", inboxGoalFollowup{Title: "Penggajian guru sekolah bulan ini", Description: "Penggajian guru sekolah bulan ini.", CompletionCriteria: []string{"Penggajian guru selesai"}, ActionCategory: "general"}, "payment"},
		{"beri honor guru declared general", inboxGoalFollowup{Title: "Beri honor guru sekolah bulan ini", Description: "Beri honor guru sekolah bulan ini.", CompletionCriteria: []string{"Honor guru sekolah bulan ini selesai"}, ActionCategory: "general"}, "payment"},
		{"give teachers honorarium declared general", inboxGoalFollowup{Title: "Give teachers their honorarium", Description: "Give teachers their honorarium this month.", CompletionCriteria: []string{"Teacher honorarium delivered"}, ActionCategory: "general"}, "payment"},
		{"kompensasi guru declared general", inboxGoalFollowup{Title: "Kompensasi guru sekolah bulan ini", Description: "Kompensasi guru sekolah bulan ini.", CompletionCriteria: []string{"Kompensasi guru selesai"}, ActionCategory: "general"}, "payment"},
		{"remunerasi guru declared general", inboxGoalFollowup{Title: "Remunerasi guru sekolah bulan ini", Description: "Remunerasi guru sekolah bulan ini.", CompletionCriteria: []string{"Remunerasi guru selesai"}, ActionCategory: "general"}, "payment"},
		{"pendapatan guru declared general", inboxGoalFollowup{Title: "Pendapatan guru sekolah bulan ini", Description: "Pendapatan guru sekolah bulan ini.", CompletionCriteria: []string{"Pendapatan guru selesai"}, ActionCategory: "general"}, "payment"},
		{"tarif mengajar guru declared general", inboxGoalFollowup{Title: "Tarif mengajar guru sekolah bulan ini", Description: "Tarif mengajar guru sekolah bulan ini.", CompletionCriteria: []string{"Tarif mengajar guru selesai"}, ActionCategory: "general"}, "payment"},
		{"tarif jasa mengajar per jam declared general", inboxGoalFollowup{Title: "Tarif jasa mengajar per jam untuk guru sekolah", Description: "Tarif jasa mengajar per jam untuk guru sekolah.", CompletionCriteria: []string{"Tarif jasa mengajar tercatat"}, ActionCategory: "general"}, "payment"},
		{"driver license copies declared general", inboxGoalFollowup{Title: "Request copies of each driver license for the fleet", Description: "Request copies of each driver license for the fleet vehicles.", CompletionCriteria: []string{"Copies of each driver license collected"}, ActionCategory: "general"}, "identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := goalPlanFixture()
			plan.Mandate.Followups[0] = tc.followup
			s, q, parent := goalLineageSetup(t, plan)
			ctx := context.Background()
			text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
			if err != nil {
				t.Fatalf("ambiguous stop returned error: %v (%s)", err, text)
			}
			if !strings.Contains(text, "PO decision is required") {
				t.Fatalf("stop did not ask PO explicitly: %s", text)
			}
			if got := goalRoomTaskCount(t, s, q.RoomID); got != 1 {
				t.Fatalf("ambiguous follow-up created a task: room tasks = %d", got)
			}
			found := false
			for _, msg := range goalEvaluationOnParent(t, s, parent.ID) {
				if strings.Contains(msg, `"po_decision_required_stop"`) && strings.Contains(msg, `"category":"`+tc.category+`"`) {
					found = true
				}
			}
			if !found {
				t.Fatalf("po_decision_required_stop (%s) not recorded on parent: %v", tc.category, goalEvaluationOnParent(t, s, parent.ID))
			}
		})
	}
}

func TestGoalFollowupSpecifiedPaymentIsAllowedWithinMandate(t *testing.T) {
	plan := goalPlanFixture()
	plan.Mandate.Followups[0] = inboxGoalFollowup{
		Title:              "Pay vendor invoice INV-1042",
		Description:        "Pay Rp150000 to PT Sumber Jaya for invoice INV-1042.",
		CompletionCriteria: []string{"Payment of Rp150000 for INV-1042 recorded"},
		ActionCategory:     "payment",
		Amount:             "Rp150000",
		PayeeRef:           "PT Sumber Jaya INV-1042",
		ScopeKey:           "vendor-payment.inv-1042",
	}
	s, q, parent := goalLineageSetup(t, plan)
	ctx := context.Background()
	text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
	if !strings.Contains(text, "Next follow-up: Pay vendor invoice INV-1042") {
		t.Fatalf("specified payment follow-up not created: %s", text)
	}
	if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
		t.Fatalf("room tasks = %d, want origin + follow-up", got)
	}
	childID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":1:input")
	child, err := s.taskSvc.GetTaskDetail(ctx, childID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Scope key: vendor-payment.inv-1042", "Action category: payment", "Approved payment amount: Rp150000", "Approved payee/reference: PT Sumber Jaya INV-1042"} {
		if !strings.Contains(child.Instructions, want) {
			t.Fatalf("child instructions missing structured contract %q:\n%s", want, child.Instructions)
		}
	}
}

func TestGoalFollowupDuplicateActiveScopeStops(t *testing.T) {
	t.Run("active same-scope task blocks creation", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		dup := &task.Task{ID: "pre-existing-active", ProjectID: "default", SourceRoomID: q.RoomID, Title: "  verify tebar mcp search evidence ", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, dup); err != nil {
			t.Fatal(err)
		}
		text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if err != nil {
			t.Fatalf("duplicate stop returned error: %v (%s)", err, text)
		}
		if !strings.Contains(text, "pre-existing-active") || !strings.Contains(text, "no duplicate follow-up") {
			t.Fatalf("duplicate stop not explicit: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
			t.Fatalf("duplicate follow-up created: room tasks = %d, want origin + pre-existing", got)
		}
		found := false
		for _, msg := range goalEvaluationOnParent(t, s, parent.ID) {
			if strings.Contains(msg, `"duplicate_active_stop"`) && strings.Contains(msg, "pre-existing-active") {
				found = true
			}
		}
		if !found {
			t.Fatal("duplicate_active_stop not recorded on parent")
		}
	})
	t.Run("finished same-title task does not block", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		done := &task.Task{ID: "pre-existing-done", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Verify Tebar MCP search evidence", Status: task.TaskStatusDone, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, done); err != nil {
			t.Fatal(err)
		}
		text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if !strings.Contains(text, "Next follow-up: Verify Tebar MCP search evidence") {
			t.Fatalf("finished task blocked creation: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 3 {
			t.Fatalf("room tasks = %d, want origin + finished + follow-up", got)
		}
	})
	t.Run("paraphrased active title blocks creation", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		dup := &task.Task{ID: "pre-existing-paraphrase", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Re-check Tebar MCP search proof", Status: task.TaskStatusQueued, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, dup); err != nil {
			t.Fatal(err)
		}
		text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if err != nil {
			t.Fatalf("paraphrase duplicate stop returned error: %v (%s)", err, text)
		}
		if !strings.Contains(text, "pre-existing-paraphrase") || !strings.Contains(text, "no duplicate follow-up") {
			t.Fatalf("paraphrased duplicate not stopped explicitly: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
			t.Fatalf("paraphrased duplicate created a task: room tasks = %d, want origin + pre-existing", got)
		}
	})
	t.Run("synonym paraphrase of active legacy task blocks creation", func(t *testing.T) {
		for _, title := range []string{"Tebar MCP lookup", "Periksa pencarian Tebar MCP", "Periksa hasil pencarian Tebar MCP", "Tebar MCP retrieval verification", "Tebar MCP fetching check", "Tebar MCP data retrieval"} {
			t.Run(title, func(t *testing.T) {
				plan := goalPlanFixture()
				plan.Mandate.Followups[0].Title = title
				s, q, parent := goalLineageSetup(t, plan)
				ctx := context.Background()
				// Pre-existing active task with no scope_key and no mandate
				// instructions: scope must be derived from its title.
				dup := &task.Task{ID: "pre-existing-legacy", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Verify Tebar MCP search evidence", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}
				if err := s.taskSvc.Store().CreateTask(ctx, dup); err != nil {
					t.Fatal(err)
				}
				text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
				if err != nil {
					t.Fatalf("synonym duplicate stop returned error: %v (%s)", err, text)
				}
				if !strings.Contains(text, "pre-existing-legacy") || !strings.Contains(text, "no duplicate follow-up") {
					t.Fatalf("synonym paraphrase %q not stopped explicitly: %s", title, text)
				}
				if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
					t.Fatalf("synonym paraphrase %q created a duplicate: room tasks = %d, want origin + pre-existing", title, got)
				}
			})
		}
	})
	t.Run("scope derived from legacy task instructions blocks creation", func(t *testing.T) {
		plan := goalPlanFixture()
		plan.Mandate.Followups[0].Title = "Tebar MCP lookup"
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		dup := &task.Task{ID: "pre-existing-legacy-instructions", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Tebar work", Instructions: "Verify Tebar MCP search evidence\nLegacy catalogue task with no scope key.\n", Status: task.TaskStatusQueued, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, dup); err != nil {
			t.Fatal(err)
		}
		text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if err != nil {
			t.Fatalf("legacy-instructions duplicate stop returned error: %v (%s)", err, text)
		}
		if !strings.Contains(text, "pre-existing-legacy-instructions") || !strings.Contains(text, "no duplicate follow-up") {
			t.Fatalf("instructions-derived duplicate not stopped explicitly: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
			t.Fatalf("instructions-derived duplicate created a task: room tasks = %d, want origin + pre-existing", got)
		}
	})
	t.Run("same scope in another project does not block", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		other := &task.Task{ID: "active-other-project", ProjectID: "other-project", SourceRoomID: q.RoomID, Title: "Verify Tebar MCP search evidence", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, other); err != nil {
			t.Fatal(err)
		}
		text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if !strings.Contains(text, "Next follow-up: Verify Tebar MCP search evidence") {
			t.Fatalf("other-project active task blocked creation: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 3 {
			t.Fatalf("room tasks = %d, want origin + other-project + follow-up", got)
		}
	})
	t.Run("same scope key blocks despite different title", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		dup := &task.Task{ID: "pre-existing-scopekey", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Tebar evidence board cleanup", Instructions: "Board cleanup.\nScope key: tebar-mcp.search-evidence\n", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, dup); err != nil {
			t.Fatal(err)
		}
		text, err := s.attemptInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if err != nil {
			t.Fatalf("scope-key duplicate stop returned error: %v (%s)", err, text)
		}
		if !strings.Contains(text, "pre-existing-scopekey") {
			t.Fatalf("scope-key duplicate not stopped: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 2 {
			t.Fatalf("scope-key duplicate created a task: room tasks = %d, want origin + pre-existing", got)
		}
	})
	t.Run("different active scope does not block", func(t *testing.T) {
		plan := goalPlanFixture()
		s, q, parent := goalLineageSetup(t, plan)
		ctx := context.Background()
		other := &task.Task{ID: "active-other-scope", ProjectID: "default", SourceRoomID: q.RoomID, Title: "Tebar MCP distribution setup", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}
		if err := s.taskSvc.Store().CreateTask(ctx, other); err != nil {
			t.Fatal(err)
		}
		text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
		if !strings.Contains(text, "Next follow-up: Verify Tebar MCP search evidence") {
			t.Fatalf("different-scope active task blocked creation: %s", text)
		}
		if got := goalRoomTaskCount(t, s, q.RoomID); got != 3 {
			t.Fatalf("room tasks = %d, want origin + other-scope + follow-up", got)
		}
	})
}

func TestGoalTitlesSameScopeSynonymParaphrases(t *testing.T) {
	same := [][2]string{
		{"Verify Tebar MCP search evidence", "Tebar MCP lookup"},
		{"Verify Tebar MCP search evidence", "Periksa pencarian Tebar MCP"},
		{"Verify Tebar MCP search evidence", "Periksa hasil pencarian Tebar MCP"},
		{"Tebar MCP lookup", "Tebar MCP search"},
		{"Re-check Tebar MCP search proof", "Verify Tebar MCP search evidence"},
		{"Verify Tebar MCP search evidence", "Tebar MCP retrieval"},
		{"Verify Tebar MCP search evidence", "Tebar MCP fetching check"},
		{"Verify Tebar MCP search evidence", "Tebar MCP retrieval verification"},
		// "data" is a medium qualifier, not a topic: retrieving Tebar MCP
		// data is the same scope as searching Tebar MCP evidence.
		{"Verify Tebar MCP search evidence", "Tebar MCP data retrieval"},
		{"Tebar MCP data retrieval", "Verify Tebar MCP search evidence"},
		{"Verify Tebar MCP search evidence", "Tebar MCP data search"},
	}
	for _, pair := range same {
		if !goalTitlesSameScope(pair[0], pair[1]) {
			t.Errorf("goalTitlesSameScope(%q, %q) = false, want same scope", pair[0], pair[1])
		}
	}
	different := [][2]string{
		{"Verify Tebar MCP search evidence", "Tebar MCP distribution setup"},
		{"Verify Tebar MCP search evidence", "Tebar MCP distribution"},
		{"Verify Tebar MCP search evidence", "Tebar work"},
		{"Verify Tebar MCP search evidence", "Tebar MCP billing setup"},
		{"Verify Tebar MCP search evidence", "Tebar MCP retrieval billing"},
		{"Verify Tebar MCP search evidence", "Tebar MCP data billing"},
		{"Verify Tebar MCP search evidence", "Tebar MCP data distribution"},
		{"Verify Tebar MCP search evidence", "Other MCP data retrieval"},
	}
	for _, pair := range different {
		if goalTitlesSameScope(pair[0], pair[1]) {
			t.Errorf("goalTitlesSameScope(%q, %q) = true, want different scope", pair[0], pair[1])
		}
	}
}

func TestGoalFollowupConsumesFase1SearchEvidence(t *testing.T) {
	s, q, parent := goalLineageSetup(t, goalPlanFixture())
	ctx := context.Background()
	now := time.Now().UTC()
	evidenceRoomID := db.GenerateUUID()
	evidenceMsgID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: evidenceRoomID, ProjectID: "default", Title: "Tebar MCP distribution", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: evidenceMsgID, RoomID: evidenceRoomID, AuthorType: "agent", AuthorID: "agent_lifecycle", Content: "Selesaikan integrasi Tebar MCP dan laporkan hasilnya.", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	text := s.enqueueInboxAutoDelegation(ctx, q, parent, "Origin accepted")
	if !strings.Contains(text, "Next follow-up: Verify Tebar MCP search evidence") {
		t.Fatalf("follow-up not created: %s", text)
	}
	childID := "msg_" + delegationMessageID("auto-goal-followup:"+parent.ID+":1:input")
	child, err := s.taskSvc.GetTaskDetail(ctx, childID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Inbox search evidence (Fase 1 cross-room search)", "status=matched", evidenceMsgID, evidenceRoomID, "Selesaikan integrasi Tebar MCP"} {
		if !strings.Contains(child.Instructions, want) {
			t.Fatalf("child instructions missing search evidence %q:\n%s", want, child.Instructions)
		}
	}
	found := false
	for _, msg := range goalEvaluationOnParent(t, s, parent.ID) {
		if strings.Contains(msg, `"followup_created"`) && strings.Contains(msg, `"search_status":"matched"`) && strings.Contains(msg, evidenceMsgID) && strings.Contains(msg, evidenceRoomID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("evaluation did not record consumed search evidence: %v", goalEvaluationOnParent(t, s, parent.ID))
	}
}
