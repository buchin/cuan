package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxSavedApprovalRecoversTaskStorageWithoutAnotherTurn(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	store := s.projectStudioRepo.(db.InboxLifecycleRepository)
	underlying := s.taskSvc.Store()
	s.taskSvc = task.NewService(failingCreateTaskStore{Store: underlying}, s.projectSvc)
	s.agentRepo = nil // Dispatching a saved plan does not require a chat model profile.

	plan := inboxApprovalPlan{
		Title: "Verify navigation", ProjectID: "p1", ExecutionCategory: task.ExecutionCategoryReadOnly,
		Description: "Check the navigation against the literal fence ``` as approved.",
	}
	proposalID := db.GenerateUUID()
	raw, err := json.Marshal(attachmentMessage{Text: "Approved", Approval: &approvedInboxPlan{MessageID: proposalID, Plan: plan}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	source := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", AuthorID: "operator_user", Content: attachmentEnvelope + string(raw), CreatedAt: now}
	q := db.InboxRequest{RoomID: room, OwnerID: ownerID, AgentID: "agent_lifecycle", MessageID: source.ID,
		RequestID: delegationMessageID("approve-plan:" + room + ":" + proposalID), ReplyID: db.GenerateUUID(),
		PayloadHash: fmt.Sprintf("%x", sha256.Sum256([]byte(source.Content))), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err := store.AcceptInboxRequest(ctx, q, source); err != nil {
		t.Fatal(err)
	}
	claimAndRun := func() {
		t.Helper()
		claimed, ok, err := store.ClaimInboxRequest(ctx, room, q.RequestID)
		if err != nil || !ok {
			t.Fatalf("claim approval: %t %v", ok, err)
		}
		s.runInboxRequest(store, claimed)
	}
	claimAndRun()
	pending, err := store.ListInboxRequests(ctx, room)
	if err != nil || len(pending) != 1 || pending[0].SafeError != inboxHandoffPersistenceWaiting || pending[0].State != "queued" {
		t.Fatalf("approval was not retained for retry: %+v %v", pending, err)
	}
	if saved, err := s.projectStudioRepo.GetMessageByID(ctx, q.ReplyID); err == nil && saved != nil {
		t.Fatalf("storage failure published a reply: %+v", saved)
	}

	s.taskSvc = task.NewService(underlying, s.projectSvc)
	if err := underlying.CreateTask(ctx, &task.Task{ID: "busy-lane", ProjectID: "p1", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryReadOnly}); err != nil {
		t.Fatal(err)
	}
	claimAndRun()
	waitInboxState(t, s, room, q.RequestID, "completed")
	found, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil || len(found) != 1 || found[0].ID != "msg_"+source.ID || !strings.Contains(found[0].Instructions, plan.Description) {
		t.Fatalf("approval scope was lost or duplicated: %+v %v", found, err)
	}
	launchID := delegationMessageID("task-run:" + room + ":" + source.ID)
	if launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(found[0].ID, launchID)); err != nil || launch.SourceRequestID != q.RequestID {
		t.Fatalf("launch missing durable approval binding: %+v %v", launch, err)
	}
}

func TestApprovedPlanCarriesOnlyExplicitConversationAttachmentsIntoTask(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	store := s.projectStudioRepo.(db.InboxRequestRepository)
	writeAttachment := func(name, body string) conversationAttachment {
		t.Helper()
		attachment := conversationAttachment{ID: db.GenerateUUID(), Name: name, Type: "text/plain", Size: int64(len(body))}
		dir, err := attachmentDirectory(ownerID, attachment.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		if err := os.WriteFile(filepath.Join(dir, "content.txt"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(attachment)
		if err := os.WriteFile(filepath.Join(dir, "metadata.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		return attachment
	}
	shared := writeAttachment("approved-reference.txt", "approved image notes")
	direct := writeAttachment("attached-to-proposal.txt", "visible in the approval card")
	legacyDirect := writeAttachment("legacy-proposal-file.txt", "visible in the older approval card")
	unlisted := writeAttachment("unlisted.txt", "must not reach the approved task")
	now := time.Now().UTC()
	filesMessage := &db.ProjectMessage{
		ID: db.GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle",
		Content:   encodeAttachmentMessage("Files from the previous work session", []string{shared.ID}),
		CreatedAt: now,
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, filesMessage); err != nil {
		t.Fatal(err)
	}

	createProposal := func(title string, ids []string, directIDs ...string) db.InboxRequest {
		t.Helper()
		proposalID := db.GenerateUUID()
		plan := inboxApprovalPlan{
			Title: title, Description: "Use only the selected conversation file and complete the approved work.",
			ProjectID: "p1", ExecutionCategory: task.ExecutionCategoryOps, AttachmentIDs: ids,
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		q := db.InboxRequest{
			OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room,
			RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: proposalID,
			State: "queued", CreatedAt: now.Add(time.Second), Deadline: now.Add(time.Hour),
		}
		if _, _, err := store.AcceptInboxRequest(ctx, q, &db.ProjectMessage{
			ID: q.MessageID, RoomID: room, AuthorType: "user", AuthorID: "operator_user", Content: "Prepare the approved work.", CreatedAt: q.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		q.State = "completed"
		content := encodeAttachmentMessage("Here is the plan.\n```cuan-approval\n"+string(raw)+"\n```", directIDs)
		if err := store.FinishInboxRequest(ctx, q, &db.ProjectMessage{
			ID: q.ReplyID, RoomID: room, AuthorType: "agent", AuthorID: q.AgentID, Content: content, CreatedAt: q.CreatedAt.Add(time.Second),
		}); err != nil {
			t.Fatal(err)
		}
		return q
	}

	invalid := createProposal("Invalid attachment reference", []string{unlisted.ID})
	if _, err := s.persistedInboxPlan(ctx, room, ownerID, invalid.AgentID, invalid.ReplyID); err == nil {
		t.Fatal("plan approved a file that was not referenced in the conversation")
	}

	proposal := createProposal("Use the selected attachment", []string{shared.ID}, direct.ID)
	approved, err := s.persistedInboxPlan(ctx, room, ownerID, proposal.AgentID, proposal.ReplyID)
	if err != nil || approved == nil || len(approved.Plan.AttachmentIDs) != 2 || approved.Plan.AttachmentIDs[0] != shared.ID || approved.Plan.AttachmentIDs[1] != direct.ID {
		t.Fatalf("valid same-conversation attachment was not retained: plan=%+v err=%v", approved, err)
	}

	decision := inboxPlanDecisionContent(approved, "Approved: "+approved.Plan.Title)
	_, decisionIDs := decodeAttachmentMessage(decision)
	if len(decisionIDs) != 2 || decisionIDs[0] != shared.ID || decisionIDs[1] != direct.ID {
		t.Fatalf("Owner decision did not bind the selected attachment: %v", decisionIDs)
	}
	decisionRequest := db.InboxRequest{
		OwnerID: ownerID, AgentID: proposal.AgentID, RoomID: room,
		RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		State: "queued", CreatedAt: now.Add(3 * time.Second), Deadline: now.Add(2 * time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, decisionRequest, &db.ProjectMessage{
		ID: decisionRequest.MessageID, RoomID: room, AuthorType: "user", AuthorID: "operator_user", Content: decision, CreatedAt: decisionRequest.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	paths := s.inboxAttachmentPaths(ctx, decisionRequest)
	if len(paths) != 2 || !strings.HasSuffix(paths[0], filepath.Join(shared.ID, "content.txt")) || !strings.HasSuffix(paths[1], filepath.Join(direct.ID, "content.txt")) {
		t.Fatalf("approved task prompt did not receive only the selected files: %v", paths)
	}
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, decisionRequest.MessageID, task.CreateTaskRequest{
		Title: approved.Plan.Title, Instructions: approved.Plan.Description, ProjectID: "p1", SourceRoomID: room,
	})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	source := s.taskAgentSourceAttachments(ctx, detail)
	if len(source) != 2 || source[0].ID != shared.ID || source[1].ID != direct.ID {
		t.Fatalf("bound task did not receive the approved source attachment: %#v", source)
	}

	legacyProposal := createProposal("Older approval with a direct file", nil, legacyDirect.ID)
	legacyPlan := inboxApprovalPlan{Title: "Older approval with a direct file", Description: "Use the file attached to this exact proposal.", ProjectID: "p1", ExecutionCategory: task.ExecutionCategoryOps}
	legacyDecision, err := json.Marshal(attachmentMessage{Text: "Approved", Approval: &approvedInboxPlan{MessageID: legacyProposal.ReplyID, Plan: legacyPlan}})
	if err != nil {
		t.Fatal(err)
	}
	legacyRequest := db.InboxRequest{
		OwnerID: ownerID, AgentID: legacyProposal.AgentID, RoomID: room,
		RequestID: delegationMessageID("approve-plan:" + room + ":" + legacyProposal.ReplyID),
		MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued",
		CreatedAt: now.Add(5 * time.Second), Deadline: now.Add(2 * time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, legacyRequest, &db.ProjectMessage{
		ID: legacyRequest.MessageID, RoomID: room, AuthorType: "user", AuthorID: "operator_user", Content: attachmentEnvelope + string(legacyDecision), CreatedAt: legacyRequest.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	legacyPaths := s.inboxAttachmentPaths(ctx, legacyRequest)
	if len(legacyPaths) != 1 || !strings.HasSuffix(legacyPaths[0], filepath.Join(legacyDirect.ID, "content.txt")) {
		t.Fatalf("older approval did not recover only its proposal file: %v", legacyPaths)
	}
}

func TestInboxPlanApprovalStartsPersistedScopeOnceWithoutRewriting(t *testing.T) {
	runInboxPlanApproval(t, false)
}
func TestInboxPlanDeferralNeverAuthorizesWorkAndCanBeApprovedLater(t *testing.T) {
	runInboxPlanApproval(t, true)
}
func TestDeniedToolRecoveryProposalRequiresSeparatePersistedApproval(t *testing.T) {
	runInboxPlanApproval(t, false, true)
}
func runInboxPlanApproval(t *testing.T, deferFirst bool, deniedFirst ...bool) {
	if testing.Short() {
		t.Skip("skipping slow plan approval test in short mode")
	}
	s, token, call, home := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "plan-project", Name: "Plan project"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.taskAgentURL = api.URL
	plan := inboxApprovalPlan{Title: "Verify navigation", Description: "Read-only navigation audit. Report evidence. Do not modify or deploy.", ProjectID: "plan-project"}
	encoded, _ := json.Marshal(plan)
	content := "Here is the proposed audit.\n```cuan-approval\n" + string(encoded) + "\n```"
	response, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": coordinatorFixtureResponse(content)}})
	script := `#!/bin/sh
if [ "$1" = "--dangerously-skip-permissions" ]; then
guide=""; for _a in "$@"; do case "$_a" in *"Read the session guidance at "*) guide="${_a##*Read the session guidance at }"; guide="${guide%% before proceeding*}"; break;; esac; done
 { printf '%s\n' "$@"; [ -n "$guide" ] && [ -f "$guide" ] && cat "$guide"; } | grep -q 'Read-only navigation audit. Report evidence. Do not modify or deploy.' || exit 21
 "$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Audit complete' --complete-note 'Read-only fixture verified; no deployment' >/dev/null || exit 22
 while :;do sleep 1;done
fi
echo provider >> "$HOME/plan-provider-calls"
printf '%s' '` + string(response) + `'
`
	if len(deniedFirst) > 0 && deniedFirst[0] {
		script = strings.Replace(script, "echo provider >>", `if [ ! -f "$HOME/plan-denied-once" ]; then
 touch "$HOME/plan-denied-once"
 printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"blocked-command"}]}}'
 exit 0
fi
echo provider >>`, 1)
	}
	os.WriteFile(filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy"), []byte(script), 0700)
	startTestCuanRunner(t, s, token, api.URL)
	post := func(payload map[string]string) db.InboxRequest {
		t.Helper()
		raw, _ := json.Marshal(payload)
		w := call("POST", "/api/v1/chat/conversations/agent_lifecycle/messages", string(raw))
		if w.Code != 200 && w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
		var got struct{ Request db.InboxRequest }
		json.Unmarshal(w.Body.Bytes(), &got)
		return got.Request
	}
	first := post(map[string]string{"request_id": db.GenerateUUID(), "message": "Propose a navigation audit and ask before starting."})
	waitInboxState(t, s, first.RoomID, first.RequestID, "completed")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(tasks) != 0 {
		t.Fatal("proposal launched work")
	}
	dto, err := s.getFormattedMessagesResult(ctx, first.RoomID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range dto {
		if m.UUID == first.ReplyID && (m.ApprovalPlan == nil || m.ApprovalPlan.Description != plan.Description) {
			t.Fatal("displayed plan differs")
		}
	}
	// Ordinary user text cannot impersonate a completed agent proposal.
	bad, _ := json.Marshal(map[string]string{"request_id": db.GenerateUUID(), "message": "Approve", "approve_message_id": first.MessageID})
	if w := call("POST", "/api/v1/chat/conversations/agent_lifecycle/messages", string(bad)); w.Code != 409 {
		t.Fatal("forged plan approved", w.Code)
	}
	if got := s.conversationalApprovalID(ctx, first.RoomID, "Gas"); got != first.ReplyID {
		t.Fatal("natural approval not bound", got)
	}
	if got := s.conversationalApprovalID(ctx, first.RoomID, "What does this change?"); got != "" {
		t.Fatal("question treated as consent")
	}
	if got := s.conversationalApprovalID(ctx, first.RoomID, "Gas?"); got != "" {
		t.Fatal("question about proceeding treated as consent")
	}
	approvalPayload := map[string]string{"request_id": db.GenerateUUID(), "message": "Gas"}
	if deferFirst {
		deferred := post(map[string]string{"request_id": db.GenerateUUID(), "message": "Not now", "approve_message_id": first.ReplyID, "plan_action": "defer"})
		waitInboxState(t, s, deferred.RoomID, deferred.RequestID, "completed")
		repeated := post(map[string]string{"request_id": db.GenerateUUID(), "message": "Not now", "approve_message_id": first.ReplyID, "plan_action": "defer"})
		if repeated.RequestID != deferred.RequestID || repeated.MessageID != deferred.MessageID {
			t.Fatal("deferral duplicated")
		}
		tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
		if len(tasks) != 0 {
			t.Fatal("deferral started work")
		}
		if got := s.conversationalApprovalID(ctx, first.RoomID, "Gas"); got != "" {
			t.Fatal("consent attached across intervening messages")
		}
		stored, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, deferred.RoomID)
		for _, q := range stored {
			if q.RequestID == deferred.RequestID {
				deferred = q
			}
		}
		action := inboxDelegation{Title: plan.Title, Description: plan.Description, ProjectID: plan.ProjectID, AuthorizationID: deferred.MessageID}
		raw, _ := json.Marshal(action)
		if out := s.applyInboxDelegation(ctx, deferred, "```cuan-delegate\n"+string(raw)+"\n```"); !strings.Contains(out, "does not authorize") {
			t.Fatal(out)
		}
		messages, _ := s.getFormattedMessagesResult(ctx, first.RoomID, "")
		found := false
		for _, m := range messages {
			if m.UUID == first.ReplyID {
				found = m.PlanDeferred && !m.ApprovalAccepted
			}
		}
		if !found {
			t.Fatal("deferral state lost")
		}
		approvalPayload["message"] = "Approve this plan"
		approvalPayload["approve_message_id"] = first.ReplyID
	}
	approved := post(approvalPayload)
	waitInboxState(t, s, approved.RoomID, approved.RequestID, "completed")
	tasks, _ = s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatal("expected one task", len(tasks))
	}
	result := waitWorkspaceTask(t, s, tasks[0].ID, "succeeded")
	if !strings.Contains(result.Instructions, plan.Description) {
		t.Fatal("approved scope lost")
	}
	calls, _ := os.ReadFile(filepath.Join(home, "plan-provider-calls"))
	if string(calls) != "provider\n" {
		t.Fatal("approval unnecessarily invoked model", string(calls))
	}
	replay := post(map[string]string{"request_id": db.GenerateUUID(), "message": "Approve this plan", "approve_message_id": first.ReplyID})
	if replay.RequestID != approved.RequestID || replay.MessageID != approved.MessageID {
		t.Fatal("repeated approval not idempotent")
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, result.ID)
	if len(detail.Attempts) != 1 {
		t.Fatal("duplicate execution")
	}
	stored, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, approved.RoomID)
	for _, q := range stored {
		if q.RequestID == approved.RequestID {
			approved = q
		}
	}
	if deferFirst {
		raw, _ := json.Marshal(map[string]string{"request_id": db.GenerateUUID(), "message": "Not now", "approve_message_id": first.ReplyID, "plan_action": "defer"})
		if w := call("POST", "/api/v1/chat/conversations/agent_lifecycle/messages", string(raw)); w.Code != 409 {
			t.Fatal("deferral claimed to stop approved work", w.Code)
		}
	}
	// A later model response cannot substitute different scope for this approval.
	d := inboxDelegation{Title: plan.Title, Description: "Deploy unrelated changes", ProjectID: plan.ProjectID, AuthorizationID: approved.MessageID}
	raw, _ := json.Marshal(d)
	if out := s.applyInboxDelegation(ctx, approved, "```cuan-delegate\n"+string(raw)+"\n```"); !strings.Contains(out, "differs from the approved plan") {
		t.Fatal(out)
	}
	dto, _ = s.getFormattedMessagesResult(ctx, first.RoomID, "")
	for _, m := range dto {
		if m.UUID == first.ReplyID && !m.ApprovalAccepted {
			t.Fatal("approved plan still appears pending")
		}
		if strings.Contains(m.Content, "CUAN_MESSAGE_V1") {
			t.Fatal("private envelope exposed")
		}
	}
}

func TestInboxPlanApprovalWorksInCustomerRoom(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow plan approval test in short mode")
	}
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "plan-project", Name: "Plan project"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.taskAgentURL = api.URL

	custRoomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        custRoomID,
		ProjectID: "default",
		Title:     "Beckthe98",
		Topic:     "",
	}); err != nil {
		t.Fatal(err)
	}

	plan := inboxApprovalPlan{Title: "Add deploy wrapper", Description: "Add scripts/deploy.sh wrapper.", ProjectID: "plan-project"}
	encoded, _ := json.Marshal(plan)
	content := "Here is the proposed wrapper.\n```cuan-approval\n" + string(encoded) + "\n```"
	response, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": coordinatorFixtureResponse(content)}})
	script := `#!/bin/sh
if [ "$1" = "--dangerously-skip-permissions" ]; then
 "$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Done' --complete-note 'Added wrapper' >/dev/null || exit 22
 exit 0
fi
printf '%s' '` + string(response) + `'
`
	os.WriteFile(filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy"), []byte(script), 0700)

	post := func(payload map[string]string) db.InboxRequest {
		t.Helper()
		raw, _ := json.Marshal(payload)
		w := call("POST", "/api/v1/chat/conversations/"+custRoomID+"/messages", string(raw))
		if w.Code != 200 && w.Code != 202 {
			t.Fatalf("expected 200/202, got %d: %s", w.Code, w.Body.String())
		}
		var got struct{ Request db.InboxRequest }
		json.Unmarshal(w.Body.Bytes(), &got)
		return got.Request
	}

	first := post(map[string]string{"request_id": db.GenerateUUID(), "message": "@cuan cek script deploy"})
	waitInboxState(t, s, first.RoomID, first.RequestID, "completed")

	// Clicking Approve sends "Approve this plan" with approve_message_id and no @mention.
	approved := post(map[string]string{"request_id": db.GenerateUUID(), "message": "Approve this plan", "approve_message_id": first.ReplyID})
	waitInboxState(t, s, approved.RoomID, approved.RequestID, "completed")

	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("expected one task from customer room plan approval, got %d", len(tasks))
	}
	if tasks[0].AssignedAgent != db.AgentIDCuan {
		t.Fatalf("expected assigned agent %s, got %q", db.AgentIDCuan, tasks[0].AssignedAgent)
	}
}

func TestInboxPlanApprovalWithPriorAttachmentAndQuote(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow plan approval test in short mode")
	}
	s, token, call, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "plan-project", Name: "Plan project"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.taskAgentURL = api.URL

	// Upload a valid attachment for an earlier message in the conversation.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, _ := mw.CreateFormFile("file", "context.txt")
	f.Write([]byte("prior context"))
	mw.Close()
	upReq := httptest.NewRequest("POST", "/api/v1/chat/attachments", &body)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+token)
	upRec := httptest.NewRecorder()
	s.Router().ServeHTTP(upRec, upReq)
	if upRec.Code != 201 {
		t.Fatalf("upload failed: %d %s", upRec.Code, upRec.Body.String())
	}
	var att conversationAttachment
	if err := json.Unmarshal(upRec.Body.Bytes(), &att); err != nil {
		t.Fatal(err)
	}

	custRoomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        custRoomID,
		ProjectID: "default",
		Title:     "Customer Room",
		Topic:     "",
	}); err != nil {
		t.Fatal(err)
	}

	plan := inboxApprovalPlan{Title: "Check deploy script", Description: "Verify deploy script configuration.", ProjectID: "plan-project"}
	encoded, _ := json.Marshal(plan)
	content := "Here is the proposed plan.\n```cuan-approval\n" + string(encoded) + "\n```"
	response, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": coordinatorFixtureResponse(content)}})
	script := `#!/bin/sh
if [ "$1" = "--dangerously-skip-permissions" ]; then
 "$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Done' --complete-note 'Verified' >/dev/null || exit 22
 exit 0
fi
printf '%s' '` + string(response) + `'
`
	os.WriteFile(filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy"), []byte(script), 0700)

	post := func(payload map[string]any) (int, string, db.InboxRequest) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		w := call("POST", "/api/v1/chat/conversations/"+custRoomID+"/messages", string(raw))
		var got struct{ Request db.InboxRequest }
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, w.Body.String(), got.Request
	}

	// 1. User sends a message with an attachment and quote context.
	code, bodyStr, first := post(map[string]any{
		"request_id":     db.GenerateUUID(),
		"message":        "> prior quote\n\n@cuan cek script deploy",
		"attachment_ids": []string{att.ID},
	})
	if code != 200 && code != 202 {
		t.Fatalf("initial message failed: %d %s", code, bodyStr)
	}
	waitInboxState(t, s, first.RoomID, first.RequestID, "completed")

	// 2. Approving with a new attachment_ids slice on the approval request itself must be rejected clearly.
	badCode, badBody, _ := post(map[string]any{
		"request_id":         db.GenerateUUID(),
		"message":            "Approve this plan",
		"approve_message_id": first.ReplyID,
		"attachment_ids":     []string{att.ID},
	})
	if badCode != 400 || !strings.Contains(badBody, "Approve a plan without new attachments") {
		t.Fatalf("expected 400 without new attachments error, got %d: %s", badCode, badBody)
	}

	// 3. Approving a non-agent message in a customer room must fail with agent-conversation error, not attachment error.
	nonAgentCode, nonAgentBody, _ := post(map[string]any{
		"request_id":         db.GenerateUUID(),
		"message":            "Approve this plan",
		"approve_message_id": first.MessageID,
	})
	if nonAgentCode != 400 || strings.Contains(nonAgentBody, "attachments") {
		t.Fatalf("expected 400 agent-conversation error without attachment mention, got %d: %s", nonAgentCode, nonAgentBody)
	}

	// 4. Approving the agent plan in a room with prior attachments & quote succeeds when attachment_ids is empty.
	okCode, okBody, approved := post(map[string]any{
		"request_id":         db.GenerateUUID(),
		"message":            "Approve this plan",
		"approve_message_id": first.ReplyID,
		"attachment_ids":     []string{},
	})
	if okCode != 200 && okCode != 202 {
		t.Fatalf("expected 200/202 on approval, got %d: %s", okCode, okBody)
	}
	waitInboxState(t, s, approved.RoomID, approved.RequestID, "completed")

	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task from approval in room with prior attachments, got %d", len(tasks))
	}
}
