package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

func TestParseInboxApprovalPlanAutoContinueBounds(t *testing.T) {
	// Default max_auto_steps when auto_continue_until_gate is enabled.
	raw := "```cuan-approval\n" + `{"title":"Migrate VPS","description":"Prepare clean VPS","project_id":"proj_1","execution_category":"ops","auto_continue_until_gate":true}` + "\n```"
	plan := parseInboxApprovalPlan(raw)
	if plan == nil || !plan.autoContinueEnabled() || plan.MaxAutoSteps != defaultMaxAutoContinueSteps {
		t.Fatalf("expected default max_auto_steps=%d, got %+v", defaultMaxAutoContinueSteps, plan)
	}

	// Omitted auto_continue_until_gate defaults to true for non-resolution plans.
	omitted := "```cuan-approval\n" + `{"title":"Fix bug","description":"Fix login bug","project_id":"proj_1","execution_category":"code"}` + "\n```"
	omittedPlan := parseInboxApprovalPlan(omitted)
	if omittedPlan == nil || !omittedPlan.autoContinueEnabled() || omittedPlan.MaxAutoSteps != defaultMaxAutoContinueSteps {
		t.Fatalf("expected omitted auto_continue_until_gate to default true, got %+v", omittedPlan)
	}

	// Explicit false disables auto-continue.
	explicitOff := "```cuan-approval\n" + `{"title":"One-shot check","description":"Check one file and stop","project_id":"proj_1","execution_category":"readonly","auto_continue_until_gate":false}` + "\n```"
	offPlan := parseInboxApprovalPlan(explicitOff)
	if offPlan == nil || offPlan.autoContinueEnabled() {
		t.Fatalf("expected explicit auto_continue_until_gate=false to disable auto-continue, got %+v", offPlan)
	}

	// Out-of-bounds max_auto_steps rejected.
	tooMany := "```cuan-approval\n" + `{"title":"Migrate VPS","description":"Prepare clean VPS","project_id":"proj_1","auto_continue_until_gate":true,"max_auto_steps":101}` + "\n```"
	if parseInboxApprovalPlan(tooMany) != nil {
		t.Fatal("expected max_auto_steps=101 to be rejected")
	}

	// Missing both project_id and project_name still rejected even with auto_continue_until_gate=true.
	noProject := "```cuan-approval\n" + `{"title":"No project","description":"Should fail","auto_continue_until_gate":true}` + "\n```"
	if parseInboxApprovalPlan(noProject) != nil {
		t.Fatal("expected auto_continue_until_gate without project_id/project_name to be rejected")
	}

	// Both project_id and project_name accepted (project_id wins without dropping the plan).
	bothFields := "```cuan-approval\n" + `{"title":"Migrate","description":"Move app","project_id":"proj_1","project_name":"termapi","allowed_project_ids":["proj_1"," proj_1 ","proj_2"]}` + "\n```"
	bothPlan := parseInboxApprovalPlan(bothFields)
	if bothPlan == nil || bothPlan.ProjectID != "proj_1" || len(bothPlan.AllowedProjectIDs) != 2 {
		t.Fatalf("expected both project_id/project_name accepted and duplicates deduped, got %+v", bothPlan)
	}

	// Coordinator resolution plans cannot auto-continue.
	resolve := "```cuan-approval\n" + `{"title":"Resolve","description":"Close rooms","resolve_room_ids":["11111111-1111-4111-8111-111111111111"],"auto_continue_until_gate":true}` + "\n```"
	if parseInboxApprovalPlan(resolve) != nil {
		t.Fatal("expected coordinator resolution with auto_continue_until_gate to be rejected")
	}
}

func TestAutoContinueAllowedCapabilityBoundaries(t *testing.T) {
	roPolicy := executionpolicy.PublicationPolicy{ReadOnlyRepository: true, DenyPush: true, DenyDeploy: true}
	if !autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "proj_1", ExecutionCategory: task.ExecutionCategoryReadOnly}) {
		t.Fatal("expected same-project readonly follow-up to be allowed")
	}
	if !autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "proj_2", ExecutionCategory: task.ExecutionCategoryReadOnly}) {
		t.Fatal("expected cross-project follow-up to be allowed for Owner SM without allowed_project_ids gate")
	}
	if autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "", ExecutionCategory: task.ExecutionCategoryReadOnly}) {
		t.Fatal("missing target project_id must be blocked")
	}
	if autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "proj_1", ExecutionCategory: task.ExecutionCategoryCode}) {
		t.Fatal("escalating readonly root to code execution must be blocked")
	}
	if autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "proj_1", AllowDeploy: boolPtr(true)}) {
		t.Fatal("escalating allow_deploy must be blocked")
	}
	if autoContinueAllowed(roPolicy, inboxApprovalPlan{ProjectID: "proj_1", AllowPush: boolPtr(true)}) {
		t.Fatal("escalating allow_push must be blocked")
	}
	if autoContinueAllowed(roPolicy, inboxApprovalPlan{ResolveRoomIDs: []string{"11111111-1111-4111-8111-111111111111"}}) {
		t.Fatal("coordinator room resolution must never auto-continue")
	}
}

func TestMaybeAutoContinueAfterDone_LaunchesAndRespectsBudget(t *testing.T) {
	ctx := context.Background()
	s, d, q := stalledReviewFixture(t, "completed")
	roomID := q.RoomID
	projectID := d.ProjectID
	d.Status = task.TaskStatusDone
	d.SourceRoomID = roomID
	d.ExecutionCategory = task.ExecutionCategoryOps
	d.Instructions = executionpolicy.UpsertContract("Cuan managed delegation v1.\nPrepare VPS foundation.", false, false, true)
	exitZero := 0
	now := time.Now().UTC()
	d.LatestAttempt.Status = task.AttemptStatusSucceeded
	d.LatestAttempt.ExitCode = &exitZero
	d.LatestAttempt.FinishedAt = &now

	rootMsgID := db.GenerateUUID()
	rootReqID := db.GenerateUUID()
	d.SourceMessageID = rootMsgID
	approved := &approvedInboxPlan{
		Action:    "approve",
		MessageID: "proposal_1",
		Plan: inboxApprovalPlan{
			Title:                 "Migrasi VPS",
			Description:           "Prepare clean VPS foundation",
			ProjectID:             projectID,
			ExecutionCategory:     task.ExecutionCategoryOps,
			AllowPush:             boolPtr(false),
			AllowDeploy:           boolPtr(false),
			ReadOnlyRepository:    boolPtr(true),
			AutoContinueUntilGate: boolPtr(true),
			MaxAutoSteps:          2,
		},
	}
	rootMsg := &db.ProjectMessage{
		ID:         rootMsgID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    inboxPlanDecisionContent(approved, "Setujui & Jalankan"),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	reqStore := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := reqStore.AcceptInboxRequest(ctx, db.InboxRequest{
		OwnerID:     q.OwnerID,
		AgentID:     q.AgentID,
		RoomID:      roomID,
		RequestID:   rootReqID,
		MessageID:   rootMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: rootReqID,
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}, rootMsg); err != nil {
		t.Fatalf("seed root approval request: %v", err)
	}

	approvalOut := "Fondasi selesai.\n\n```cuan-approval\n" + `{"title":"Pasang config dracin","description":"Pasang config Nginx dracin di VPS baru","project_id":"` + projectID + `","execution_category":"ops"}` + "\n```"

	// Verify duplicate/loop guard rejects repeating the already-executed root step.
	duplicateOut := "Fondasi selesai.\n\n```cuan-approval\n" + `{"title":"Migrasi VPS","description":"Prepare clean VPS foundation","project_id":"` + projectID + `","execution_category":"ops"}` + "\n```"
	if gotDup, contDup := s.maybeAutoContinueAfterDone(ctx, q, d, duplicateOut); contDup || !strings.Contains(gotDup, "```cuan-approval") {
		t.Fatalf("expected duplicate step to stop auto-continue, continued=%v got=%q", contDup, gotDup)
	}

	// Verify capability escalation (allow_deploy) is rejected inside maybeAutoContinueAfterDone.
	escalatedOut := "Fondasi selesai.\n\n```cuan-approval\n" + `{"title":"Cutover DNS & deploy","description":"Aktifkan traffic produksi","project_id":"` + projectID + `","execution_category":"ops","allow_deploy":true}` + "\n```"
	if gotEsc, contEsc := s.maybeAutoContinueAfterDone(ctx, q, d, escalatedOut); contEsc || !strings.Contains(gotEsc, "```cuan-approval") {
		t.Fatalf("expected capability escalation to stop auto-continue, continued=%v got=%q", contEsc, gotEsc)
	}

	// Verify cross-project proposal is rejected inside maybeAutoContinueAfterDone.
	crossProjOut := "Fondasi selesai.\n\n```cuan-approval\n" + `{"title":"Sentuh repo lain","description":"Ubah proyek lain","project_id":"proj_other","execution_category":"ops"}` + "\n```"
	if gotCross, contCross := s.maybeAutoContinueAfterDone(ctx, q, d, crossProjOut); contCross || !strings.Contains(gotCross, "```cuan-approval") {
		t.Fatalf("expected cross-project continuation to stop auto-continue, continued=%v got=%q", contCross, gotCross)
	}

	st := s.resolveAutoContinueState(ctx, d)
	if !st.Enabled {
		t.Fatalf("expected auto-continue state enabled, got %+v", st)
	}
	if s.isCustomerRoom(ctx, q.RoomID) {
		t.Fatalf("expected non-customer room, roomID=%s", q.RoomID)
	}
	np := parseInboxApprovalPlan(approvalOut)
	if np == nil || !autoContinueAllowed(st.RootPolicy, *np) {
		t.Fatalf("expected nextPlan allowed: np=%+v rootProject=%s policy=%+v", np, d.ProjectID, st.RootPolicy)
	}

	got, continued := s.maybeAutoContinueAfterDone(ctx, q, d, approvalOut)
	if !continued || !strings.Contains(got, "Langkah 1/2 selesai") || !strings.Contains(got, "Pasang config dracin") {
		t.Fatalf("expected auto-continuation message, continued=%v got=%q", continued, got)
	}
	if strings.Contains(got, "```cuan-approval") {
		t.Fatalf("auto-continued reply must not leave pending approval fence: %s", got)
	}

	// Verify structural no-progress guard rejects identical outcome state even
	// when the proposed follow-up has a brand-new title/description.
	resultFP := autoContinueResultFingerprint(d)
	if resultFP == "" {
		t.Fatal("expected non-empty result fingerprint for fixture task")
	}
	dNoProgress := *d
	dNoProgress.Activities = append(append([]*task.TaskActivity(nil), d.Activities...), &task.TaskActivity{
		ID:           "act_step_1_repeat_result",
		TaskID:       d.ID,
		ActivityType: activityAutoContinueChain,
		Author:       "coordinator",
		Message:      `{"root_approval_message_id":"` + rootMsgID + `","root_task_id":"` + d.ID + `","parent_task_id":"parent","step":1,"max_steps":2,"project_id":"` + projectID + `","seen_result_fingerprints":["` + resultFP + `"],"completed_titles":["` + d.Title + `"]}`,
		CreatedAt:    now,
	})
	freshProposalOut := "Cek ulang selesai.\n\n```cuan-approval\n" + `{"title":"Verifikasi ulang layanan","description":"Coba cek lagi dari awal","project_id":"` + projectID + `","execution_category":"ops"}` + "\n```"
	if gotNP, contNP := s.maybeAutoContinueAfterDone(ctx, q, &dNoProgress, freshProposalOut); contNP || !strings.Contains(gotNP, "```cuan-approval") {
		t.Fatalf("expected structural no-progress guard to stop auto-continue, continued=%v got=%q", contNP, gotNP)
	}

	// Verify step==max_steps stops cleanly and leaves approval card for PO.
	d.Activities = append(d.Activities, &task.TaskActivity{
		ID:           "act_step_2",
		TaskID:       d.ID,
		ActivityType: activityAutoContinueChain,
		Author:       "coordinator",
		Message:      `{"root_approval_message_id":"` + rootMsgID + `","root_task_id":"` + d.ID + `","parent_task_id":"parent","step":2,"max_steps":2,"project_id":"` + projectID + `"}`,
		CreatedAt:    now,
	})
	stoppedOut, continuedAtCap := s.maybeAutoContinueAfterDone(ctx, q, d, approvalOut)
	if continuedAtCap || !strings.Contains(stoppedOut, "```cuan-approval") {
		t.Fatalf("expected budget cap to stop auto-continue and keep approval card, continued=%v got=%q", continuedAtCap, stoppedOut)
	}

	// Verify Owner stop control disables subsequent auto-continuation immediately.
	if err := s.stopAutoContinueForTask(ctx, d.ID, "owner"); err != nil {
		t.Fatalf("stopAutoContinueForTask: %v", err)
	}
	stoppedByOwner, contAfterStop := s.maybeAutoContinueAfterDone(ctx, q, d, approvalOut)
	if contAfterStop || !strings.Contains(stoppedByOwner, "```cuan-approval") {
		t.Fatalf("expected Owner stop to disable auto-continue and keep approval card, continued=%v got=%q", contAfterStop, stoppedByOwner)
	}
}

func TestResolveAutoContinueState_DirectDelegationEnabled(t *testing.T) {
	ctx := context.Background()
	s, d, q := stalledReviewFixture(t, "completed")
	now := time.Now().UTC()
	directMsgID := db.GenerateUUID()
	directReqID := db.GenerateUUID()
	msg := &db.ProjectMessage{
		ID:         directMsgID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Perbaiki tab Project Activity yang nyangkut di branch lama",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	reqStore := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := reqStore.AcceptInboxRequest(ctx, db.InboxRequest{
		OwnerID:     q.OwnerID,
		AgentID:     q.AgentID,
		RoomID:      q.RoomID,
		RequestID:   directReqID,
		MessageID:   directMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: directReqID,
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}, msg); err != nil {
		t.Fatalf("seed direct owner message: %v", err)
	}
	d.SourceMessageID = directMsgID
	d.Title = "Perbaiki tab Project Activity"
	state := s.resolveAutoContinueState(ctx, d)
	if !state.Enabled || state.RootPlan.Title != msg.Content || state.MaxSteps != defaultMaxAutoContinueSteps || state.RootApprovalRequestID != directReqID {
		t.Fatalf("expected direct delegation auto-continue enabled with owner message root_goal, got %+v", state)
	}
}

func TestResolveAutoContinueState_InheritsRoomRootGoalAcrossProjects(t *testing.T) {
	ctx := context.Background()
	s, rootTask, q := stalledReviewFixture(t, "completed")
	now := time.Now().UTC()
	rootMsgID := db.GenerateUUID()
	rootReqID := db.GenerateUUID()
	approved := &approvedInboxPlan{
		Action:    "approve",
		MessageID: "proposal_root",
		Plan: inboxApprovalPlan{
			Title:                 "Migrasi 3 app ke server baru",
			Description:           "Pindahkan dracin-api, dracin, dan termapi",
			ProjectID:             "proj_dracin_api",
			ExecutionCategory:     task.ExecutionCategoryOps,
			AutoContinueUntilGate: boolPtr(true),
			MaxAutoSteps:          20,
			AllowedProjectIDs:     []string{"proj_dracin_api", "proj_dracin", "proj_termapi"},
		},
	}
	reqStore := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := reqStore.AcceptInboxRequest(ctx, db.InboxRequest{
		OwnerID:     q.OwnerID,
		AgentID:     q.AgentID,
		RoomID:      q.RoomID,
		RequestID:   rootReqID,
		MessageID:   rootMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: rootReqID,
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}, &db.ProjectMessage{
		ID:         rootMsgID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    inboxPlanDecisionContent(approved, "Approved: Migrasi 3 app ke server baru"),
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed root approval: %v", err)
	}
	rootTask.SourceRoomID = q.RoomID
	rootTask.SourceMessageID = rootMsgID
	rootTask.Status = task.TaskStatusDone
	rootTask.ProjectID = "proj_dracin_api"
	rootTask.CreatedAt = now
	if err := s.taskSvc.Store().UpdateTask(ctx, &rootTask.Task); err != nil {
		t.Fatalf("update root task: %v", err)
	}

	childMsgID := db.GenerateUUID()
	childReqID := db.GenerateUUID()
	if _, _, err := reqStore.AcceptInboxRequest(ctx, db.InboxRequest{
		OwnerID:     q.OwnerID,
		AgentID:     q.AgentID,
		RoomID:      q.RoomID,
		RequestID:   childReqID,
		MessageID:   childMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: childReqID,
		State:       "completed",
		CreatedAt:   now.Add(time.Minute),
		Deadline:    now.Add(time.Hour),
	}, &db.ProjectMessage{
		ID:         childMsgID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Install dracin dari repo",
		CreatedAt:  now.Add(time.Minute),
		UpdatedAt:  now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("seed child msg: %v", err)
	}
	childTask, err := s.taskSvc.CreateTaskFromMessage(ctx, q.OwnerID, childMsgID, task.CreateTaskRequest{
		SourceRoomID:      q.RoomID,
		ProjectID:         "default",
		Title:             "Install dracin dari repo",
		Instructions:      "Cuan managed delegation v1.",
		AssignedAgent:     q.AgentID,
		ExecutionCategory: task.ExecutionCategoryOps,
	})
	if err != nil {
		t.Fatalf("create child task: %v", err)
	}
	childTask.ProjectID = "proj_dracin"
	if err := s.taskSvc.Store().UpdateTask(ctx, childTask); err != nil {
		t.Fatalf("set child task project: %v", err)
	}
	childDetail, err := s.taskSvc.GetTaskDetail(ctx, childTask.ID)
	if err != nil {
		t.Fatalf("get child detail: %v", err)
	}
	state := s.resolveAutoContinueState(ctx, childDetail)
	if !state.Enabled || state.RootTaskID != rootTask.ID || state.RootPlan.Title != "Migrasi 3 app ke server baru" || state.MaxSteps != 20 {
		t.Fatalf("expected room root goal inherited across projects, got %+v", state)
	}
	rem := remainingProjectIDs(state.AllowedProjectIDs, state.CompletedProjectIDs)
	if len(rem) != 1 || rem[0] != "proj_termapi" {
		t.Fatalf("expected only proj_termapi remaining, got %+v (allowed=%v completed=%v)", rem, state.AllowedProjectIDs, state.CompletedProjectIDs)
	}
}

func TestRunnerRecoveryContextRetainsRevisionCommentsAndRoomPointer(t *testing.T) {
	ctx := context.Background()
	s, d, q := stalledReviewFixture(t, "doing")
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     q.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Nerd berada di server yang sama dengan Dojo.",
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.AddComment(ctx, d.ID, "owner", "Revision requested:\nDojo and Nerd share the same production server."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.AddComment(ctx, d.ID, "owner", "Revision requested:\nScope: read-only repository. Do not push. Do not deploy. Verify only the existing result."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.AddComment(ctx, d.ID, "owner", "Revision requested:\nStore NERD_API_SECRET in Secrets (/settings/secrets), never in chat."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.AddComment(ctx, d.ID, "owner", "Ordinary note without prefix should not bloat revisions."); err != nil {
		t.Fatal(err)
	}
	got := s.runnerRecoveryContext(ctx, d.ID, "att_next")
	if !strings.Contains(got, "Nerd berada di server yang sama dengan Dojo.") {
		t.Fatalf("expected latest PO chat message injected directly, got:\n%s", got)
	}
	if !strings.Contains(got, "cuan chat messages "+q.RoomID+" --limit 50 [--before <msg-id>]") {
		t.Fatalf("expected working CLI chat pointer with --before cursor alongside direct PO messages, got:\n%s", got)
	}
	if !strings.Contains(got, "Dojo and Nerd share the same production server.") {
		t.Fatalf("expected earlier Revision requested comment retained, got:\n%s", got)
	}
	if !strings.Contains(got, "Store NERD_API_SECRET in Secrets") {
		t.Fatalf("expected latest Revision requested comment retained, got:\n%s", got)
	}
	if strings.Contains(got, "Scope: read-only repository") {
		t.Fatalf("ephemeral verifier read-only comment must not leak into retained revisions:\n%s", got)
	}
	if strings.Contains(got, "Ordinary note without prefix") {
		t.Fatalf("unexpected non-revision comment included:\n%s", got)
	}
	first := strings.Index(got, "Dojo and Nerd share")
	second := strings.Index(got, "Store NERD_API_SECRET")
	if first > second {
		t.Fatalf("expected chronological revision order, got:\n%s", got)
	}
}

func TestHandleStopInboxAutoContinueCancelsActiveRoomTask(t *testing.T) {
	ctx := context.Background()
	s, ownerToken, _, _ := inboxFixture(t)
	owner, _ := s.authSvc.ValidateToken(ctx, ownerToken)
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	created, err := s.taskSvc.CreateTask(ctx, owner.ID, task.CreateTaskRequest{
		SourceRoomID:  room.RoomID,
		AssignedAgent: "agent_lifecycle",
		Title:         "Long looping task",
		Instructions:  "Keep checking.",
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, owner.ID, task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, owner.ID, task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner-01", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/"+room.RoomID+"/auto-continue/stop", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stopped          bool     `json:"stopped"`
		CancelledTaskIDs []string `json:"cancelled_task_ids"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Stopped || len(body.CancelledTaskIDs) != 1 || body.CancelledTaskIDs[0] != created.ID {
		t.Fatalf("expected active task cancelled, got %+v", body)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusCancelled || after.LatestAttempt == nil || after.LatestAttempt.Status != task.AttemptStatusCanceled {
		t.Fatalf("expected cancelled task & attempt, got status=%s attempt=%+v", after.Status, after.LatestAttempt)
	}
}
