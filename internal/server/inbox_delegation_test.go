package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxDelegationProtocol(t *testing.T) {
	valid := "Plan\n```cuan-delegate\n{\"title\":\"Audit\",\"description\":\"Approved audit\",\"project_id\":\"p1\",\"authorization_message_id\":\"user-id\"}\n```"
	text, d, err := parseInboxDelegation(valid)
	if err != nil || d == nil || text != "Plan" {
		t.Fatal(text, d, err)
	}
	textWithTrailing, dTrailing, err := parseInboxDelegation(valid + " trailing")
	if err != nil || dTrailing == nil || !strings.Contains(textWithTrailing, "trailing") {
		t.Fatal("valid trailing prose rejected", textWithTrailing, dTrailing, err)
	}
	validWithAgent := "Plan\n```cuan-delegate\n{\"title\":\"Audit\",\"description\":\"Approved audit\",\"project_id\":\"p1\",\"authorization_message_id\":\"user-id\",\"agent_id\":\"@dev2\"}\n```"
	_, dAgent, err := parseInboxDelegation(validWithAgent)
	if err != nil || dAgent == nil || dAgent.AgentID != "@dev2" {
		t.Fatal("agent_id in delegation rejected", dAgent, err)
	}
	// Optional initial project_id is valid for internal multi-repo container tasks.
	optionalProject := strings.Replace(valid, "\"p1\"", "\"\"", 1)
	if _, dOpt, err := parseInboxDelegation(optionalProject); err != nil || dOpt == nil || dOpt.ProjectID != "" {
		t.Fatal("optional project_id should be accepted", dOpt, err)
	}
	for _, bad := range []string{valid + valid, strings.Replace(valid, "\"user-id\"", "\"\"", 1), strings.Replace(valid, "\"title\":", "\"shell\":\"dangerous\",\"title\":", 1), strings.Replace(valid, "}\n```", "} {}\n```", 1), valid + "\n```cuan-task\n{}\n```"} {
		if _, _, err := parseInboxDelegation(bad); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
	if _, d, err := parseInboxDelegation("Here is the plan. Shall I proceed?"); err != nil || d != nil {
		t.Fatal("plan executed")
	}
}

func TestParseAllInboxDelegationsBatch(t *testing.T) {
	batch := "Siap, semua masuk antrean.\n" +
		"```cuan-delegate\n{\"title\":\"Fix Inbox labels\",\"description\":\"Polish buttons\",\"project_id\":\"cuan\",\"authorization_message_id\":\"u1\"}\n```\n" +
		"```cuan-delegate\n{\"title\":\"Fix Dojo balance\",\"description\":\"Align installment math\",\"project_name\":\"Dojo\",\"authorization_message_id\":\"u1\"}\n```\n" +
		"```cuan-delegate\n{\"title\":\"Polish landing copy\",\"description\":\"Clarify sponsor CTA\",\"project_name\":\"cuan-landing\",\"authorization_message_id\":\"u1\"}\n```"
	prose, list, err := parseAllInboxDelegations(batch)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prose != "Siap, semua masuk antrean." {
		t.Fatalf("unexpected prose: %q", prose)
	}
	if len(list) != 3 {
		t.Fatalf("got %d delegations, want 3", len(list))
	}
	if list[0].ProjectID != "cuan" || list[1].ProjectName != "Dojo" || list[2].ProjectName != "cuan-landing" {
		t.Fatalf("unexpected projects: %+v", list)
	}
	// Invalid second block must fail the entire batch.
	invalid := batch + "\n```cuan-delegate\n{\"title\":\"Missing auth\"}\n```"
	if _, _, err := parseAllInboxDelegations(invalid); err == nil {
		t.Fatal("expected error for invalid batch entry")
	}
}

func TestDecodeBatchDelegationsWithBothProjectFieldsAndLenient(t *testing.T) {
	raw := `{"reply":"Siap, semua antre.","topic_title":"","action":null,"batch_delegations":[{"title":"Dojo A","description":"Fix balance","project_id":"proj_dojo","project_name":"Dojo","authorization_message_id":"u1"},{"title":"Cuan B","description":"Fix copy","project_id":"proj_cuan","authorization_message_id":"u1"}]}`
	out, err := decodeInboxCoordinatorResponse(raw)
	if err != nil {
		t.Fatalf("strict decode failed: %v", err)
	}
	_, list, err := parseAllInboxDelegations(out)
	if err != nil || len(list) != 2 || list[0].ProjectID != "proj_dojo" || list[0].ProjectName != "" {
		t.Fatalf("unexpected decoded batch: list=%+v err=%v", list, err)
	}
	if diag := inboxResponseDiagnostic(raw); strings.Contains(diag, "unexpected envelope fields") {
		t.Fatalf("diagnostic rejected batch_delegations envelope: %q", diag)
	}
	// Lenient path (extra field 'thought') must preserve batch_delegations instead of dropping them.
	rawExtra := `{"thought":"plan","reply":"Siap, semua antre.","topic_title":"","action":null,"batch_delegations":[{"title":"Dojo A","description":"Fix balance","project_id":"proj_dojo","project_name":"Dojo","authorization_message_id":"u1"}]}`
	lenientOut, reason := recoverCoordinatorReply(rawExtra, false)
	if reason != "" {
		t.Fatalf("lenient decode rejected batch_delegations: %s", reason)
	}
	_, lenientList, err := parseAllInboxDelegations(lenientOut)
	if err != nil || len(lenientList) != 1 || lenientList[0].ProjectID != "proj_dojo" {
		t.Fatalf("lenient decode dropped batch_delegations: out=%q list=%+v err=%v", lenientOut, lenientList, err)
	}
}

func TestInboxDelegationRunsAndReturnsResult(t *testing.T) {
	for _, topic := range []bool{false, true} {
		name := "legacy"
		if topic {
			name = "topic"
		}
		t.Run(name, func(t *testing.T) { runInboxDelegation(t, topic, false) })
	}
}

func TestInboxDelegationManagedProject(t *testing.T) { runInboxDelegation(t, true, true) }

func TestInboxDelegationClearInstructionNeedsNoPlanningTurn(t *testing.T) {
	runInboxDelegation(t, true, false, "Audit this project read-only and report the findings. Do not deploy.")
}

func TestInboxReadOnlyLocalTerminalRejectsRepositoryMutation(t *testing.T) {
	runInboxDelegation(t, true, false, "Audit this project read-only and report the findings. Do not deploy.", "mutate")
}
func TestInboxModelPassCannotCompleteFailedTask(t *testing.T) {
	runInboxDelegation(t, true, true, "Perform the approved audit and report evidence; do not deploy.", "bad-pass")
}

func TestInboxDeniedReviewGetsOneSnapshotFollowup(t *testing.T) {
	runInboxDelegation(t, true, false, "Audit the approved project read-only; do not deploy.", "review-denied")
}

func TestInboxInterruptionResumesSameApprovedTask(t *testing.T) {
	runInboxDelegation(t, true, true, "Build the approved audit and report evidence; do not deploy.", "interrupt")
}

func runInboxDelegation(t *testing.T, topic, managed bool, promptOverride ...string) {
	if testing.Short() {
		t.Skip("skipping slow delegation test in short mode")
	}
	interrupted := len(promptOverride) > 1 && promptOverride[1] == "interrupt"
	badPass := len(promptOverride) > 1 && promptOverride[1] == "bad-pass"
	failedFirst := interrupted || badPass
	reviewDenied := len(promptOverride) > 1 && promptOverride[1] == "review-denied"
	mutate := len(promptOverride) > 1 && promptOverride[1] == "mutate"
	s, token, call, home := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	repository := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-q", "--allow-empty", "-m", "Audit baseline"}} {
		command := exec.Command("git", args...)
		command.Dir = repository
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("audit repository: %s: %v", output, err)
		}
	}
	if err := projects.CreateProject(ctx, &project.Project{ID: "delegate-project", Name: "Delegate project", LocalPath: repository}); err != nil {
		t.Fatal(err)
	}
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.taskAgentURL = api.URL
	content := "```cuan-delegate\n{\"title\":\"Audit security\",\"description\":\"Read-only security audit. Report findings and evidence; do not modify or deploy.\",\"project_id\":\"delegate-project\",\"execution_category\":\"readonly\",\"authorization_message_id\":\"AUTH\"}\n```"
	if managed {
		content = strings.Replace(content, `"project_id":"delegate-project"`, `"project_name":"Managed audit"`, 1)
	}
	raw, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": coordinatorFixtureResponse(content)}})
	verified, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": `{"decision":"pass","explanation":"Audit finished. Evidence checked against the approved request; no changes or deployment.","revision":""}`}})
	script := `#!/bin/sh
if [ "$1" = "--dangerously-skip-permissions" ]; then
 if [ -f "$HOME/attachment-fixture-path" ]; then p=$(cat "$HOME/attachment-fixture-path"); grep -q APPROVED_FILE_SENTINEL "$p" || exit 22; fi
 "$CUAN_TASK_EXECUTABLE" task report --progress 'Checking the approved scope' >/dev/null || exit 20
 "$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Audit fixture complete' --complete-note 'Verified deterministic audit evidence; no code changes' >/dev/null || exit 21
 pwd > "$HOME/task-working-directory"
 printf 'AUDIT_RESULT_RETAINED\n'
 while :; do sleep 1; done
fi
printf '%s' "$2" >> "$HOME/delegation-prompts"
case "$2" in
 *'reported_verification'*) printf '%s' '` + string(verified) + `' ;;
 *) target=$(printf '%s\n' "$2" | sed -n 's/^Target message ID: \([a-f0-9-]*\).*$/\1/p' | tail -n 1)
    [ -n "$target" ] || exit 30
    printf '%s' '` + string(raw) + `' | sed "s/AUTH/$target/g" ;;
esac
`
	if reviewDenied {
		script = strings.Replace(script, "*'reported_verification'*)", `*'reported_verification'*)
 if [ ! -f "$HOME/review-denied-once" ]; then
  touch "$HOME/review-denied-once"
  printf '%s' '{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"run_command"}]}}'
  exit 0
 fi
`, 1)
	}
	if mutate {
		script = strings.Replace(script, ` "$CUAN_TASK_EXECUTABLE" task report --state done`, " printf 'unexpected change' > unexpected.txt\n"+` "$CUAN_TASK_EXECUTABLE" task report --state done`, 1)
	}
	if failedFirst {
		script = strings.Replace(script, `if [ "$1" = "--dangerously-skip-permissions" ]; then`, `if [ "$1" = "--dangerously-skip-permissions" ]; then
 if [ ! -f "$HOME/interrupted-once" ]; then
  printf 'PRESERVED_TASK_ARTIFACT' > retained-before-interruption.txt
  pwd > "$HOME/interruption-workspace"
  touch "$HOME/interrupted-once"
  exit 137
 fi
 grep -q PRESERVED_TASK_ARTIFACT retained-before-interruption.txt || exit 25`, 1)
		if badPass {
			script = strings.Replace(script, "exit 137", "exit 3", 1)
		}
	}
	if err := os.WriteFile(filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	startTestCuanRunner(t, s, token, api.URL)
	conversation := "agent_lifecycle"
	if topic {
		raw, _ := json.Marshal(map[string]string{"agent_id": "agent_lifecycle", "request_id": db.GenerateUUID()})
		response := call("POST", "/api/v1/chat/conversations", string(raw))
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		var c ChatContact
		json.Unmarshal(response.Body.Bytes(), &c)
		conversation = c.ConversationID
	}
	var attachmentIDs []string
	var fixturePath string
	if managed {
		owner, e := s.authSvc.ValidateToken(ctx, token)
		if e != nil {
			t.Fatal(e)
		}
		a := conversationAttachment{ID: db.GenerateUUID(), Name: "approved-notes.txt", Type: "text/plain", Size: 22}
		a.URL = "/api/v1/chat/attachments/" + a.ID
		dir, _ := attachmentDirectory(owner.ID, a.ID)
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		fixturePath = filepath.Join(dir, "content.txt")
		os.WriteFile(fixturePath, []byte("APPROVED_FILE_SENTINEL"), 0600)
		raw, _ := json.Marshal(a)
		os.WriteFile(filepath.Join(dir, "metadata.json"), raw, 0600)
		attachmentIDs = []string{a.ID}
		os.WriteFile(filepath.Join(home, "attachment-fixture-path"), []byte(fixturePath), 0600)
	}
	requestID := db.GenerateUUID()
	humanPrompt := "Create a read-only security audit task and run it. Report here; do not deploy."
	if len(promptOverride) > 0 {
		humanPrompt = promptOverride[0]
	}
	body, _ := json.Marshal(map[string]any{"attachment_ids": attachmentIDs, "request_id": requestID, "message": humanPrompt})
	w := call("POST", "/api/v1/chat/conversations/"+conversation+"/messages", string(body))
	if w.Code != 202 && w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var accepted struct{ Request db.InboxRequest }
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	waitInboxState(t, s, accepted.Request.RoomID, requestID, "completed")
	requests, _ := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, accepted.Request.RoomID)
	for _, q := range requests {
		if q.RequestID == requestID {
			accepted.Request = q
		}
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil || len(tasks) != 1 {
		t.Fatal(tasks, err)
	}
	var retainedPath string
	var retainedBefore os.FileInfo
	if failedFirst {
		wantFirst := "failed"
		if interrupted {
			wantFirst = "interrupted"
		}
		failed := waitWorkspaceTask(t, s, tasks[0].ID, wantFirst)
		if failed.Summary != "" || failed.CompleteNote != "" {
			t.Fatal("fixture must interrupt before final report")
		}
		workspace, err := os.ReadFile(filepath.Join(home, "interruption-workspace"))
		if err != nil {
			t.Fatal(err)
		}
		retainedPath = filepath.Join(strings.TrimSpace(string(workspace)), "retained-before-interruption.txt")
		retainedBefore, err = os.Stat(retainedPath)
		if err != nil {
			t.Fatal(err)
		}
		s.deliverInboxTaskUpdates(ctx)
	}
	if mutate {
		result := waitWorkspaceTask(t, s, tasks[0].ID, "failed")
		if (!strings.Contains(result.LatestAttempt.ErrorMessage, "Read-only repository state changed") && !strings.Contains(result.LatestAttempt.ErrorMessage, "repository state changed")) || result.Status == task.TaskStatusDone {
			t.Fatalf("mutation was not rejected: %+v", result.LatestAttempt)
		}
		if result.LatestAttempt.RunnerID == "local_terminal" {
			if _, err := os.Stat(filepath.Join(repository, "unexpected.txt")); err != nil {
				t.Fatal("mutation evidence was not preserved", err)
			}
		}
		return
	}
	result := waitWorkspaceTask(t, s, tasks[0].ID, "succeeded")
	if failedFirst {
		after, err := os.Stat(retainedPath)
		if err != nil || !os.SameFile(retainedBefore, after) {
			t.Fatal("existing artifact replaced", err)
		}
		if len(result.Attempts) != 2 {
			t.Fatal("recovery did not continue same task", len(result.Attempts))
		}
	}
	if managed {
		p, err := s.projectSvc.Get(ctx, result.ProjectID)
		if err != nil || p.Name != "Managed audit" || p.LocalPath == "" {
			t.Fatal(p, err)
		}
		working, err := os.ReadFile(filepath.Join(home, "task-working-directory"))
		if err != nil || strings.TrimSpace(string(working)) != p.LocalPath {
			t.Fatal("managed workspace not used", string(working), err)
		}
	}

	if managed && !strings.Contains(result.Instructions, fixturePath) {
		t.Fatal("delegated task lost its attachment")
	}
	if result.Status != "review" || !strings.Contains(strings.ToLower(result.Instructions), "do not deploy") {
		t.Fatal(result)
	}
	msgs, _ := s.projectStudioRepo.ListMessagesByRoomID(ctx, accepted.Request.RoomID)
	found := false
	for _, m := range msgs {
		if m.ID == accepted.Request.ReplyID {
			found = strings.Contains(m.Content, "/tasks/"+result.ID) && !strings.Contains(m.Content, "cuan-delegate") && !strings.Contains(m.Content, "report progress and the result here")
		}
	}
	if !found {
		t.Fatal("missing actual launch confirmation", msgs)
	}
	// Persisted launch request can be replayed without executing again.
	before := len(result.Attempts)
	replay := strings.Replace(content, "AUTH", accepted.Request.MessageID, 1)
	response := s.applyInboxDelegation(ctx, accepted.Request, replay)
	if !strings.Contains(response, "already handled") && !strings.Contains(response, "This launch has stopped") {
		t.Fatal(response)
	}
	// A different trigger must reuse the approval's launch identity too.
	otherTrigger := accepted.Request
	otherTrigger.RequestID = db.GenerateUUID()
	otherTrigger.MessageID = db.GenerateUUID()
	otherTrigger.CreatedAt = time.Now().UTC()
	if out := s.applyInboxDelegation(ctx, otherTrigger, replay); !strings.Contains(out, "already handled") && !strings.Contains(out, "This launch has stopped") {
		t.Fatal("approval replay launched again", out)
	}
	s.deliverInboxTaskUpdates(ctx)
	reviewID := delegationMessageID("task-review:" + result.LatestAttempt.ID)
	if reviewDenied {
		waitInboxState(t, s, accepted.Request.RoomID, reviewID, "failed")
		s.deliverInboxTaskUpdates(ctx)
		reviewID = delegationMessageID("task-review:" + result.LatestAttempt.ID + ":snapshot")
	}
	waitInboxState(t, s, accepted.Request.RoomID, reviewID, "completed")
	s.deliverInboxTaskUpdates(ctx)
	result, _ = s.taskSvc.GetTaskDetail(ctx, tasks[0].ID)
	if result.Status != "done" {
		t.Fatal("coordinator did not accept verified result", result.Status)
	}
	if len(result.Attempts) != before {
		t.Fatal("replayed work")
	}
	msgs, _ = s.projectStudioRepo.ListMessagesByRoomID(ctx, accepted.Request.RoomID)
	reviews := 0
	for _, m := range msgs {
		if strings.Contains(m.Content, "Audit finished. Evidence checked") {
			reviews++
		}
	}
	if reviews != 1 {
		t.Fatal("missing or duplicate coordinator result", reviews)
	}
	dtos, err := s.getFormattedMessagesResult(ctx, accepted.Request.RoomID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range dtos {
		if m.AuthorType == "system" && strings.Contains(m.Content, "authorization") {
			t.Fatal("internal review context exposed")
		}
	}
	prompt, _ := os.ReadFile(filepath.Join(home, "delegation-prompts"))
	for _, text := range []string{humanPrompt, "reported_verification", "Without delivered_images, do not call inspection or execution tools."} {
		if !strings.Contains(string(prompt), text) {
			t.Fatal("missing relevant context", text)
		}
	}
	if failedFirst || reviewDenied {
		return
	}
	// A system result or foreign message cannot be used as user approval.
	for _, id := range []string{delegationMessageID("task-review:" + result.LatestAttempt.ID + ":input"), db.GenerateUUID()} {
		bad := strings.Replace(content, "AUTH", id, 1)
		if got := s.applyInboxDelegation(ctx, db.InboxRequest{RoomID: accepted.Request.RoomID, OwnerID: accepted.Request.OwnerID, AgentID: "agent_lifecycle", CreatedAt: time.Now()}, bad); !strings.Contains(got, "approval must come") {
			t.Fatal(got)
		}
	}
	// The coordinator can return concrete corrections to the same task, but the
	// server bounds autonomous retries rather than spawning unlimited sessions.
	for i := 0; i < 2; i++ {
		revision, _ := json.Marshal(inboxDelegation{ProjectID: result.ProjectID, AuthorizationID: accepted.Request.MessageID, TaskID: result.ID, Revision: "Gap: verify the audit evidence. Area: approved security audit. Check: deterministic fixture. Finish: report verified evidence without code changes."})
		q := accepted.Request
		q.RequestID = db.GenerateUUID()
		q.CreatedAt = time.Now()
		response = s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(revision)+"\n```")
		if !strings.Contains(response, "/tasks/"+result.ID) || strings.Contains(response, "report progress and the result here") {
			t.Fatal(response)
		}
		result = waitWorkspaceTask(t, s, result.ID, "succeeded")
	}
	if len(result.Attempts) != 3 {
		t.Fatal("revision did not resume the bound task", len(result.Attempts))
	}
	revision, _ := json.Marshal(inboxDelegation{ProjectID: result.ProjectID, AuthorizationID: accepted.Request.MessageID, TaskID: result.ID, Revision: "Repeat indefinitely"})
	q := accepted.Request
	q.RequestID = db.GenerateUUID()
	q.CreatedAt = time.Now()
	if response = s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(revision)+"\n```"); !strings.Contains(response, "/tasks/"+result.ID) || strings.Contains(response, "cuan-approval") {
		t.Fatal(response)
	}

}

func TestInboxDelegationSaveAndApprovalProvenance(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: resolved.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "save", CreatedAt: now, Deadline: now.Add(time.Hour)}
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Save the audit for later. Do not run it.", CreatedAt: now}
	action := inboxDelegation{Action: "save", Title: "Audit", Description: "Read-only audit", ProjectID: "p1", AuthorizationID: q.MessageID}
	raw, _ := json.Marshal(action)
	content := "```cuan-delegate\n" + string(raw) + "\n```"
	// A user-shaped message alone is insufficient: authenticated acceptance is required.
	s.projectStudioRepo.CreateMessage(ctx, message)
	if out := s.applyInboxDelegation(ctx, q, content); !strings.Contains(out, "approval must come") {
		t.Fatal(out)
	}
	// Use a fresh authenticated message for the actual save.
	q.MessageID = db.GenerateUUID()
	message.ID = q.MessageID
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}
	action.AuthorizationID = q.MessageID
	raw, _ = json.Marshal(action)
	content = "```cuan-delegate\n" + string(raw) + "\n```"
	if out := s.applyInboxDelegation(ctx, q, content); !strings.Contains(out, "has not been started") {
		t.Fatal(out)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, "msg_"+q.MessageID)
	if err != nil || len(detail.Attempts) != 0 || detail.Status != "backlog" {
		t.Fatal(detail, err)
	}
}

func TestInboxDelegationApprovalScopeIsStableAcrossTriggerMessages(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "save", CreatedAt: now, Deadline: now.Add(time.Hour)}
	m := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Save the read-only audit. Do not run.", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, m)
	d := inboxDelegation{Action: "save", Title: "Audit", Description: "Read-only audit", ProjectID: "p1", AuthorizationID: q.MessageID}
	apply := func() string {
		raw, _ := json.Marshal(d)
		return s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	}
	if out := apply(); !strings.Contains(out, "has not been started") {
		t.Fatal(out)
	}
	// Another trigger referring to the same approval must not create another task.
	q.MessageID = db.GenerateUUID()
	q.RequestID = db.GenerateUUID()
	if out := apply(); !strings.Contains(out, "has not been started") {
		t.Fatal(out)
	}
	for _, change := range []string{"description", "run"} {
		if change == "description" {
			d.Description = "Modify and deploy everything"
		} else {
			d.Description = "Read-only audit"
			d.Action = "run"
		}
		if out := apply(); !strings.Contains(out, "another scope") {
			t.Fatal("changed approval accepted", out)
		}
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil || len(tasks) != 1 {
		t.Fatal(tasks, err)
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, tasks[0].ID)
	if len(detail.Attempts) != 0 || detail.SourceMessageID != d.AuthorizationID {
		t.Fatal("approval identity or save-only authorization lost")
	}
}

func TestInboxDelegationContinuationInSameRoomAllowsRetry(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()

	// Initial task created in the room
	initMsgID := db.GenerateUUID()
	initReq := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: initMsgID, ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "init", CreatedAt: now, Deadline: now.Add(time.Hour)}
	initMsg := &db.ProjectMessage{ID: initMsgID, RoomID: room.RoomID, AuthorType: "user", Content: "Start initial task", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, initReq, initMsg)

	initDelegation := inboxDelegation{Action: "run", Title: "Initial Task", Description: "Initial task description", ProjectID: "p1", AuthorizationID: initMsgID}
	raw, _ := json.Marshal(initDelegation)
	out := s.applyInboxDelegation(ctx, initReq, "```cuan-delegate\n"+string(raw)+"\n```")
	assertTaskLaunchPreview(t, s, out)

	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	existingTaskID := tasks[0].ID

	// Mark task as blocked (e.g. after attempts reached max or error)
	statusBlocked := task.TaskStatusBlocked
	if detail, err := s.taskSvc.GetTaskDetail(ctx, existingTaskID); err == nil && detail.LatestAttempt != nil {
		s.taskSvc.UpdateAttemptStatus(ctx, detail.LatestAttempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Fixture task blocked"})
	}
	s.taskSvc.UpdateTask(ctx, existingTaskID, "coordinator", task.UpdateTaskRequest{Status: &statusBlocked})
	s.terminalManager.CloseSession(existingTaskID)
	for i := 0; i < 50; i++ {
		if active, _ := s.terminalManager.ProjectExecutionActive("p1"); !active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Exhaust the automatic business retry allowance without granting a new scope.
	for i := 0; i < 2; i++ {
		a, e := s.taskSvc.CreateAttempt(ctx, existingTaskID, "owner", task.CreateAttemptRequest{RunnerID: "fixture", AgentName: "agent_lifecycle"})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.taskSvc.UpdateAttemptStatus(ctx, a.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); e != nil {
			t.Fatal(e)
		}
		if _, e = s.taskSvc.UpdateAttemptStatus(ctx, a.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusFailed, ErrorMessage: "Business verification failed"}); e != nil {
			t.Fatal(e)
		}
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, existingTaskID)
	if taskRevisionAttemptCount(detail) < 3 {
		t.Fatal("fixture did not exhaust automatic retry budget")
	}
	s.taskSvc.UpdateTask(ctx, existingTaskID, "coordinator", task.UpdateTaskRequest{Status: &statusBlocked})
	// User sends a new message in the same room ("Gas", "Lanjut")
	continuationMsgID := db.GenerateUUID()
	continuationReq := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: continuationMsgID, ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "cont", CreatedAt: now.Add(time.Minute), Deadline: now.Add(2 * time.Hour)}
	continuationMsg := &db.ProjectMessage{ID: continuationMsgID, RoomID: room.RoomID, AuthorType: "user", Content: "Gas", CreatedAt: now.Add(time.Minute)}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, continuationReq, continuationMsg)

	// Coordinator delegates continuation for the existing task with new user message as AuthorizationID
	continuationDelegation := inboxDelegation{
		Action:          "run",
		TaskID:          existingTaskID,
		ProjectID:       "p1",
		AuthorizationID: initMsgID,
		Revision:        "Continue previous work with fixes",
	}
	rawCont, _ := json.Marshal(continuationDelegation)
	contOut := s.applyInboxDelegation(ctx, continuationReq, "```cuan-delegate\n"+string(rawCont)+"\n```")

	if strings.Contains(contOut, "outside this approved conversation scope") {
		t.Fatalf("continuation wrongly rejected as outside scope: %s", contOut)
	}
	if strings.Contains(contOut, "retry limit") {
		t.Fatalf("continuation wrongly rejected due to retry limit: %s", contOut)
	}
	assertTaskLaunchPreview(t, s, contOut)

	// Verify task status was reset to queued, doing or review
	updatedDetail, _ := s.taskSvc.GetTaskDetail(ctx, existingTaskID)
	if updatedDetail.Status != task.TaskStatusQueued && updatedDetail.Status != task.TaskStatusDoing && updatedDetail.Status != task.TaskStatusReview {
		t.Fatalf("expected task status to be queued, doing or review, got: %s", updatedDetail.Status)
	}
}

func TestInboxDelegation_CrossRoomTaskDelegationAllowedForOwnerAndTeam(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	projects.CreateProject(ctx, &project.Project{ID: "p2", Name: "Project Two"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	now := time.Now().UTC()

	// Room 1: Initial task creation
	room1ID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        room1ID,
		ProjectID: "p1",
		Title:     "Room 1",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	initMsgID := db.GenerateUUID()
	initReq := db.InboxRequest{
		OwnerID:     ownerID,
		AgentID:     "agent_lifecycle",
		RoomID:      room1ID,
		RequestID:   db.GenerateUUID(),
		MessageID:   initMsgID,
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "init",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	initMsg := &db.ProjectMessage{
		ID:         initMsgID,
		RoomID:     room1ID,
		AuthorType: "user",
		AuthorName: "Team Lead",
		Content:    "Start feature implementation",
		CreatedAt:  now,
	}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, initReq, initMsg)

	initDelegation := inboxDelegation{
		Action:          "save",
		Title:           "Feature Implementation",
		Description:     "Implement feature.\n- [ ] Task 1 done",
		DoDChecklist:    []task.DoDItem{{Text: "Task 1 done"}},
		ProjectID:       "p1",
		AuthorizationID: initMsgID,
	}
	rawInit, _ := json.Marshal(initDelegation)
	outInit := s.applyInboxDelegation(ctx, initReq, "```cuan-delegate\n"+string(rawInit)+"\n```")
	if strings.Contains(outInit, "could not") {
		t.Fatalf("failed to create initial task in room1: %s", outInit)
	}

	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if err != nil || len(tasks) == 0 {
		t.Fatalf("could not retrieve saved task: %v", err)
	}
	existingTaskID := tasks[0].ID

	// Room 2: Different room context (cross-room / cross-session)
	room2ID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        room2ID,
		ProjectID: "p2",
		Title:     "Discussion in Room 2",
		CreatedAt: now.Add(time.Hour),
		UpdatedAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	crossRoomMsgID := db.GenerateUUID()
	crossRoomReq := db.InboxRequest{
		OwnerID:     ownerID,
		AgentID:     "agent_lifecycle",
		RoomID:      room2ID,
		RequestID:   db.GenerateUUID(),
		MessageID:   crossRoomMsgID,
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "cross",
		CreatedAt:   now.Add(2 * time.Hour),
		Deadline:    now.Add(4 * time.Hour),
	}
	crossRoomMsg := &db.ProjectMessage{
		ID:         crossRoomMsgID,
		RoomID:     room2ID,
		AuthorType: "user",
		AuthorName: "Team Member",
		Content:    "Lanjut perbaikan untuk task ini",
		CreatedAt:  now.Add(2 * time.Hour),
	}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, crossRoomReq, crossRoomMsg)

	// Cross-room delegation for the task created in Room 1
	crossDelegation := inboxDelegation{
		Action:          "run",
		TaskID:          existingTaskID,
		AuthorizationID: crossRoomMsgID,
		Revision:        "Fix edge cases in feature.\n- [ ] Edge cases handled",
	}
	rawCross, _ := json.Marshal(crossDelegation)
	outCross := s.applyInboxDelegation(ctx, crossRoomReq, "```cuan-delegate\n"+string(rawCross)+"\n```")
	t.Logf("outCross: %s", outCross)

	if strings.Contains(outCross, "outside this approved conversation scope") {
		t.Fatalf("cross-room delegation wrongly rejected with scope error: %s", outCross)
	}
	if strings.Contains(outCross, "belongs to another scope") {
		t.Fatalf("cross-room delegation wrongly rejected with belongs to another scope: %s", outCross)
	}
	if strings.Contains(outCross, "could not start") {
		t.Fatalf("cross-room delegation could not start: %s", outCross)
	}
	assertTaskLaunchPreview(t, s, outCross)

	// Verify DoD checklist was expanded with the new revision item
	taskDetail, err := s.taskSvc.GetTaskDetail(ctx, existingTaskID)
	if err != nil {
		t.Fatalf("could not load updated task: %v", err)
	}
	hasEdgeCases := false
	for _, item := range taskDetail.DoDChecklist {
		if strings.Contains(item.Text, "Edge cases handled") {
			hasEdgeCases = true
			break
		}
	}
	if hasEdgeCases || len(taskDetail.DoDChecklist) != 1 {
		t.Fatalf("revision changed original acceptance criteria: %+v", taskDetail.DoDChecklist)
	}
}

func TestInboxDelegation_CrossRoomRevisionWithoutAuthorizationIDUsesCurrentMessage(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	now := time.Now().UTC()

	// Room 1: Create task
	room1ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room1ID, ProjectID: "p1", Title: "Room 1", CreatedAt: now, UpdatedAt: now})
	initMsgID := db.GenerateUUID()
	initReq := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room1ID, RequestID: db.GenerateUUID(), MessageID: initMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	initMsg := &db.ProjectMessage{ID: initMsgID, RoomID: room1ID, AuthorType: "user", Content: "Create base task", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, initReq, initMsg)

	initDelegation := inboxDelegation{Action: "save", Title: "Base Task", Description: "Initial scope\n- [ ] Initial DoD", DoDChecklist: []task.DoDItem{{Text: "Initial DoD"}}, ProjectID: "p1", AuthorizationID: initMsgID}
	rawInit, _ := json.Marshal(initDelegation)
	s.applyInboxDelegation(ctx, initReq, "```cuan-delegate\n"+string(rawInit)+"\n```")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if len(tasks) == 0 {
		t.Fatal("task was not created")
	}
	taskID := tasks[0].ID

	// Room 2: User revises task without explicitly providing authorization_id
	room2ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room2ID, ProjectID: "p1", Title: "Room 2", CreatedAt: now.Add(time.Hour), UpdatedAt: now.Add(time.Hour)})
	userMsgID := db.GenerateUUID()
	userReq := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room2ID, RequestID: db.GenerateUUID(), MessageID: userMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now.Add(2 * time.Hour), Deadline: now.Add(4 * time.Hour)}
	userMsg := &db.ProjectMessage{ID: userMsgID, RoomID: room2ID, AuthorType: "user", Content: "Tolong revisi task ini agar support cache", CreatedAt: now.Add(2 * time.Hour)}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, userReq, userMsg)

	// Delegation with TaskID and Revision but empty AuthorizationID
	revDelegation := inboxDelegation{Action: "run", TaskID: taskID, Revision: "Add cache layer\n- [ ] Cache layer tested"}
	rawRev, _ := json.Marshal(revDelegation)
	outRev := s.applyInboxDelegation(ctx, userReq, "```cuan-delegate\n"+string(rawRev)+"\n```")
	if strings.Contains(outRev, "outside this approved conversation scope") {
		t.Fatalf("cross-room delegation wrongly rejected: %s", outRev)
	}
	assertTaskLaunchPreview(t, s, outRev)

	detail, _ := s.taskSvc.GetTaskDetail(ctx, taskID)
	hasCache := false
	for _, item := range detail.DoDChecklist {
		if strings.Contains(item.Text, "Cache layer tested") {
			hasCache = true
			break
		}
	}
	if hasCache || len(detail.DoDChecklist) != 1 {
		t.Fatalf("revision changed original acceptance criteria: %+v", detail.DoDChecklist)
	}
}

// Autonomous manager continuations must stop at the correction budget even
// though their turns are system-authored and have no user authorization
// message to resolve. Regression: the budget gate required a resolved
// authorization equal to the source message, which internal manager turns
// never satisfy, so revise loops ran unbounded in production.
func TestInboxDelegation_SystemManagerRevisionStopsAtCorrectionBudget(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	now := time.Now().UTC()

	roomID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "p1", Title: "Room", CreatedAt: now, UpdatedAt: now})
	initMsgID := db.GenerateUUID()
	initReq := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: initMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	initMsg := &db.ProjectMessage{ID: initMsgID, RoomID: roomID, AuthorType: "user", Content: "Build service", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, initReq, initMsg)

	initDelegation := inboxDelegation{Action: "save", Title: "Build Service", Description: "Build core service\n- [ ] Core built", ProjectID: "p1", AuthorizationID: initMsgID}
	rawInit, _ := json.Marshal(initDelegation)
	s.applyInboxDelegation(ctx, initReq, "```cuan-delegate\n"+string(rawInit)+"\n```")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if len(tasks) == 0 {
		t.Fatal("task was not created")
	}
	taskID := tasks[0].ID

	// Three completed business attempts exhaust the autonomous cycle budget.
	for i, id := range []string{"budget-attempt-1", "budget-attempt-2", "budget-attempt-3"} {
		attempt := &task.TaskAttempt{ID: id, TaskID: taskID, Status: task.AttemptStatusSucceeded, ExitCode: new(int), CreatedAt: now.Add(time.Duration(i+1) * time.Minute)}
		if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
	}

	// A system-authored manager turn (no user message) tries another revision.
	managerMsgID := db.GenerateUUID()
	managerReq := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: managerMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now.Add(time.Hour), Deadline: now.Add(2 * time.Hour)}
	managerMsg := &db.ProjectMessage{ID: managerMsgID, RoomID: roomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: inboxOwnershipPolicy + "\nReview [/tasks/" + taskID + "].", CreatedAt: now.Add(time.Hour)}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, managerReq, managerMsg)

	// Production tasks carry a generated delegation source message, not the
	// user approval message, so resolving authorization to the approval
	// message never equals SourceMessageID. Reproduce that identity gap.
	detailBefore, _ := s.taskSvc.GetTaskDetail(ctx, taskID)
	detailBefore.SourceMessageID = db.GenerateUUID()
	if err := s.taskSvc.Store().UpdateTask(ctx, &detailBefore.Task); err != nil {
		t.Fatal(err)
	}

	revDelegation := inboxDelegation{Action: "run", TaskID: taskID, AuthorizationID: initMsgID, Revision: "Try yet another paraphrase case"}
	rawRev, _ := json.Marshal(revDelegation)
	out := s.applyInboxDelegation(ctx, managerReq, "```cuan-delegate\n"+string(rawRev)+"\n```")
	if launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(taskID, managerReq.RequestID)); err == nil && launch != nil {
		t.Fatalf("budget-exhausted autonomous revision launched execution: %s (%s)", launch.State, out)
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, taskID)
	if detail.Status != task.TaskStatusBlocked {
		t.Fatalf("budget-exhausted task not parked blocked: status=%s output=%s", detail.Status, out)
	}
}

func TestInboxDelegation_CrossRoomRevisionReferencingOriginalApproval(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	now := time.Now().UTC()

	// Room 1: Initial task creation
	room1ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room1ID, ProjectID: "p1", Title: "Room 1", CreatedAt: now, UpdatedAt: now})
	origMsgID := db.GenerateUUID()
	origReq := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room1ID, RequestID: db.GenerateUUID(), MessageID: origMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	origMsg := &db.ProjectMessage{ID: origMsgID, RoomID: room1ID, AuthorType: "user", Content: "Build service", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origReq, origMsg)

	initDelegation := inboxDelegation{Action: "save", Title: "Build Service", Description: "Build core service\n- [ ] Core built", ProjectID: "p1", AuthorizationID: origMsgID}
	rawInit, _ := json.Marshal(initDelegation)
	s.applyInboxDelegation(ctx, origReq, "```cuan-delegate\n"+string(rawInit)+"\n```")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if len(tasks) == 0 {
		t.Fatal("task was not created")
	}
	taskID := tasks[0].ID

	// Room 2: Delegation explicitly referencing origMsgID from Room 1
	room2ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room2ID, ProjectID: "p1", Title: "Room 2", CreatedAt: now.Add(time.Hour), UpdatedAt: now.Add(time.Hour)})
	r2MsgID := db.GenerateUUID()
	r2Req := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room2ID, RequestID: db.GenerateUUID(), MessageID: r2MsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now.Add(time.Hour), Deadline: now.Add(2 * time.Hour)}
	r2Msg := &db.ProjectMessage{ID: r2MsgID, RoomID: room2ID, AuthorType: "user", Content: "Revisi task dengan approval awal", CreatedAt: now.Add(time.Hour)}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, r2Req, r2Msg)

	crossDelegation := inboxDelegation{Action: "run", TaskID: taskID, AuthorizationID: origMsgID, Revision: "Continue core service with security hardening\n- [ ] Hardening applied"}
	rawCross, _ := json.Marshal(crossDelegation)
	out := s.applyInboxDelegation(ctx, r2Req, "```cuan-delegate\n"+string(rawCross)+"\n```")
	if strings.Contains(out, "outside this approved conversation scope") {
		t.Fatalf("cross-room delegation wrongly rejected: %s", out)
	}
	assertTaskLaunchPreview(t, s, out)
}

func TestInboxDelegation_CrossRoomRejectedForVisitorOrUnauthenticated(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	// Room 1: Legitimate task creation by owner
	room1ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room1ID, ProjectID: "p1", Title: "Room 1", CreatedAt: now, UpdatedAt: now})
	origMsgID := db.GenerateUUID()
	origReq := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room1ID, RequestID: db.GenerateUUID(), MessageID: origMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	origMsg := &db.ProjectMessage{ID: origMsgID, RoomID: room1ID, AuthorType: "user", Content: "Build service", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origReq, origMsg)

	initDelegation := inboxDelegation{Action: "save", Title: "Build Service", Description: "Build core service", ProjectID: "p1", AuthorizationID: origMsgID}
	rawInit, _ := json.Marshal(initDelegation)
	s.applyInboxDelegation(ctx, origReq, "```cuan-delegate\n"+string(rawInit)+"\n```")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if len(tasks) == 0 {
		t.Fatal("task was not created")
	}
	taskID := tasks[0].ID

	// Room 2: Visitor (different unauthenticated owner / visitor without accepted inbox request)
	room2ID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room2ID, ProjectID: "p1", Title: "Visitor Room", CreatedAt: now.Add(time.Hour), UpdatedAt: now.Add(time.Hour)})
	visitorMsgID := db.GenerateUUID()
	visitorReq := db.InboxRequest{OwnerID: "unauthorized_visitor", AgentID: "agent_lifecycle", RoomID: room2ID, RequestID: db.GenerateUUID(), MessageID: visitorMsgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now.Add(time.Hour), Deadline: now.Add(2 * time.Hour)}
	// No accepted request for visitorMsgID or visitor owner
	visitorDelegation := inboxDelegation{Action: "run", TaskID: taskID, AuthorizationID: visitorMsgID, Revision: "Malicious injection\n- [ ] hacked"}
	rawVis, _ := json.Marshal(visitorDelegation)
	out := s.applyInboxDelegation(ctx, visitorReq, "```cuan-delegate\n"+string(rawVis)+"\n```")
	if !strings.Contains(out, "approval must come from a user message in this conversation") {
		t.Fatalf("expected visitor cross-room delegation to be rejected, got: %s", out)
	}
}

func TestInboxDelegation_ArchivedDefaultFallbackToActiveProject(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	// Archive the default project and register an active project
	projects.CreateProject(ctx, &project.Project{ID: "default", Name: "Default", IsArchived: true})
	projects.CreateProject(ctx, &project.Project{ID: "proj_cuan_active", Name: "Cuan Active"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: resolved.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "approval", CreatedAt: now, Deadline: now.Add(time.Hour)}

	planPayload := attachmentMessage{
		Text: "Approved: Account UI Cleanup",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: db.GenerateUUID(),
			Plan: inboxApprovalPlan{
				Title:       "Account UI Cleanup",
				Description: "Cleanup redundant account popover menu items",
				ProjectName: "Default",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: attachmentEnvelope + string(rawMsg), CreatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Account UI Cleanup",
		Description:     "Cleanup redundant account popover menu items",
		ProjectName:     "Default",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")

	if strings.Contains(out, "could not be prepared") || strings.Contains(out, "archived project") {
		t.Fatalf("delegation should not fail on archived Default project: %s", out)
	}
	assertTaskLaunchPreview(t, s, out)
}

func TestInboxDelegation_PopulatesDoDChecklist(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "ui-project", Name: "UI"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: resolved.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "approval", CreatedAt: now, Deadline: now.Add(time.Hour)}
	checklist := []string{
		"Eliminasi ikon search",
		"Ganti dropdown select dengan filter chips",
		"Sederhanakan label Agent @sm",
		"Pastikan build lulus verifikasi",
	}
	planPayload := attachmentMessage{
		Text: "Approved: Tasks UI Mobile Cleanup",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: db.GenerateUUID(),
			Plan: inboxApprovalPlan{
				Title:        "Tasks UI Mobile Cleanup",
				Description:  "Revisi UI Tasks:\n- [x] Eliminasi ikon search\n2. Ganti dropdown select dengan filter chips\n3. Sederhanakan label Agent @sm\n4. Pastikan build lulus verifikasi",
				DoDChecklist: checklist,
				ProjectName:  "Default",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: attachmentEnvelope + string(rawMsg), CreatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Tasks UI Mobile Cleanup",
		Description:     "Revisi UI Tasks:\n- [x] Eliminasi ikon search\n2. Ganti dropdown select dengan filter chips\n3. Sederhanakan label Agent @sm\n4. Pastikan build lulus verifikasi",
		DoDChecklist:    normalizeStructuredDoD(checklist),
		ProjectName:     "Default",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "could not") {
		t.Fatalf("unexpected delegation failure: %s", out)
	}

	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: q.RoomID})
	if err != nil || len(tasks) == 0 {
		t.Fatalf("expected created task, err: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.DoDChecklist) != 4 {
		t.Fatalf("expected 4 DoD checklist items populated on task, got %d", len(detail.DoDChecklist))
	}
	for _, item := range detail.DoDChecklist {
		if item.Completed || item.Evidence != "" {
			t.Fatal("new approved task inherited claimed completion")
		}
	}
	if detail.DoDChecklist[0].Text != "Eliminasi ikon search" {
		t.Errorf("unexpected DoD item 0: %s", detail.DoDChecklist[0].Text)
	}
}

func TestInboxDelegation_PreservesAIProseExplanation(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "terminal-project", Name: "Terminal"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      resolved.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	planPayload := attachmentMessage{
		Text: "Approved: Investigasi terminal",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: q.MessageID,
			Plan: inboxApprovalPlan{
				Title:       "Investigasi terminal",
				Description: "Periksa input terminal dan websocket stream",
				ProjectName: "Default",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(rawMsg),
		CreatedAt:  now,
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	explanation := "Penyebabnya adalah koneksi stdin sedang menunggu proses selesai."
	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Investigasi terminal",
		Description:     "Periksa input terminal dan websocket stream",
		ProjectName:     "Default",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	combinedInput := explanation + "\n\n```cuan-delegate\n" + string(raw) + "\n```"

	out := s.applyInboxDelegation(ctx, q, combinedInput)
	if !strings.HasPrefix(out, explanation) {
		t.Fatalf("expected output to preserve AI explanation as prefix, got: %s", out)
	}
	if !strings.Contains(out, "View work") {
		t.Fatalf("expected output to contain task link, got: %s", out)
	}
}

func TestInboxDelegation_DeduplicatesIdenticalTaskLinks(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "terminal-project", Name: "Terminal"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      resolved.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	planPayload := attachmentMessage{
		Text: "Approved: Koreksi bug link",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: q.MessageID,
			Plan: inboxApprovalPlan{
				Title:       "Koreksi bug link",
				Description: "Perbaiki duplikasi link pada pembentukan balasan",
				ProjectName: "Default",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(rawMsg),
		CreatedAt:  now,
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	taskID := "msg_" + q.MessageID
	// The AI explanation already contains a [View work] link to the exact task being created/launched
	explanation := "Siap, perbaikan langsung kami proses.\n\n[View work](/tasks/" + taskID + ")"
	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Koreksi bug link",
		Description:     "Perbaiki duplikasi link pada pembentukan balasan",
		ProjectName:     "Default",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	combinedInput := explanation + "\n\n```cuan-delegate\n" + string(raw) + "\n```"

	out := s.applyInboxDelegation(ctx, q, combinedInput)
	expectedLink := "[View work](/tasks/" + taskID + ")"
	if count := strings.Count(out, expectedLink); count != 1 {
		t.Fatalf("expected exactly 1 occurrence of %q in balasan, got %d. Full output:\n%s", expectedLink, count, out)
	}
}

func TestInboxDelegation_PreservesMultiTaskLinks(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "terminal-project", Name: "Terminal"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
	resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      resolved.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	planPayload := attachmentMessage{
		Text: "Approved: Task Kedua",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: q.MessageID,
			Plan: inboxApprovalPlan{
				Title:       "Task Kedua",
				Description: "Menjalankan task kedua setelah task pertama selesai",
				ProjectName: "Default",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(rawMsg),
		CreatedAt:  now,
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	launchedTaskID := "msg_" + q.MessageID
	previousTaskID := "task_previous_reference_123"
	// Explanation references another task, and the delegation launches the new task
	explanation := "Task sebelumnya telah selesai: [View work](/tasks/" + previousTaskID + "). Melanjutkan task baru."
	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Task Kedua",
		Description:     "Menjalankan task kedua setelah task pertama selesai",
		ProjectName:     "Default",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	combinedInput := explanation + "\n\n```cuan-delegate\n" + string(raw) + "\n```"

	out := s.applyInboxDelegation(ctx, q, combinedInput)
	previousLink := "[View work](/tasks/" + previousTaskID + ")"
	// Newly launched links use the canonical project task path; the historic
	// previous-task link in stored text is preserved verbatim.
	launchedLink := "[View work](/projects/terminal-project/tasks/" + launchedTaskID + ")"

	if strings.Count(out, previousLink) != 1 {
		t.Fatalf("expected previous task link %q to be preserved exactly once, got: %s", previousLink, out)
	}
	if strings.Count(out, launchedLink) != 1 {
		t.Fatalf("expected launched task link %q to appear exactly once, got: %s", launchedLink, out)
	}
}

func TestInboxDelegation_CustomerRoomAllowsMultiProjectDelegation(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	// Register a target project "dojo"
	projectsStore := project.NewMemoryStore()
	if err := projectsStore.CreateProject(ctx, &project.Project{
		ID:   "proj_dojo_test",
		Name: "dojo",
	}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projectsStore, nil, "", t.TempDir())

	// Simulate a visitor/customer room with ProjectID "default"
	roomID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Visitor #test",
		Topic:     "",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      roomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}

	planPayload := attachmentMessage{
		Text: "Approved: Aktivasi Akses PAY-74",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: q.MessageID,
			Plan: inboxApprovalPlan{
				Title:       "Aktivasi Akses PAY-74",
				Description: "Verifikasi payment dan aktifkan akses di Dojo",
				ProjectID:   "proj_dojo_test",
				ProjectName: "dojo",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(rawMsg),
		CreatedAt:  now,
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	// Delegate using project name "dojo"
	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Aktivasi Akses PAY-74",
		Description:     "Verifikasi payment dan aktifkan akses di Dojo",
		ProjectID:       "proj_dojo_test",
		ProjectName:     "dojo",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "could not") || strings.Contains(out, "another project") {
		t.Fatalf("expected delegation to succeed from default room to dojo project, got: %s", out)
	}
	if !strings.Contains(out, "View work") {
		t.Fatalf("expected view work message, got: %s", out)
	}

	// Verify room's project was updated to target project
	updatedRoom, err := s.projectStudioRepo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedRoom.ProjectID != "proj_dojo_test" {
		t.Fatalf("expected room project_id to be updated to proj_dojo_test, got: %s", updatedRoom.ProjectID)
	}
}

func TestInboxDelegation_ResolvesProjectByName(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectsStore := project.NewMemoryStore()
	if err := projectsStore.CreateProject(ctx, &project.Project{
		ID:   "proj_dojo_uuid",
		Name: "dojo",
	}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projectsStore, nil, "", t.TempDir())

	roomID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Visitor #test2",
		Topic:     "",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      roomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}

	planPayload := attachmentMessage{
		Text: "Approved: Cek Akses User",
		Approval: &approvedInboxPlan{
			Action:    "approve",
			MessageID: q.MessageID,
			Plan: inboxApprovalPlan{
				Title:       "Cek Akses User",
				Description: "Periksa akses lisensi akun di dojo",
				ProjectID:   "dojo", // Passed as project name
				ProjectName: "dojo",
			},
		},
	}
	rawMsg, _ := json.Marshal(planPayload)
	message := &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     q.RoomID,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(rawMsg),
		CreatedAt:  now,
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	delegation := inboxDelegation{
		Action:          "run",
		Title:           "Cek Akses User",
		Description:     "Periksa akses lisensi akun di dojo",
		ProjectID:       "dojo", // Passed as project name
		ProjectName:     "dojo",
		AuthorizationID: q.MessageID,
	}
	raw, _ := json.Marshal(delegation)
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "could not") || strings.Contains(out, "another project") {
		t.Fatalf("expected delegation to resolve project name 'dojo' to uuid, got: %s", out)
	}
	if !strings.Contains(out, "View work") {
		t.Fatalf("expected view work message, got: %s", out)
	}
}

func TestInboxDelegation_InstructionsDoNotProhibitDeploy(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	roomID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "p1", Title: "Room 1", CreatedAt: now, UpdatedAt: now})
	msgID := db.GenerateUUID()
	req := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: msgID, ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	msg := &db.ProjectMessage{ID: msgID, RoomID: roomID, AuthorType: "user", Content: "Build service", CreatedAt: now}
	s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, req, msg)

	del := inboxDelegation{Action: "save", Title: "Build Service", Description: "Build core service\n- [ ] Core built", ProjectID: "p1", AuthorizationID: msgID}
	raw, _ := json.Marshal(del)
	s.applyInboxDelegation(ctx, req, "```cuan-delegate\n"+string(raw)+"\n```")
	tasks, _ := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: "p1"})
	if len(tasks) == 0 {
		t.Fatal("task was not created")
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail.Instructions, "do not deploy unless authorized") {
		t.Fatalf("task instructions must NOT contain obsolete prohibition 'do not deploy unless authorized', got: %s", detail.Instructions)
	}
	if !strings.Contains(detail.Instructions, "Report actual progress and verification evidence. Stay within this scope.") {
		t.Fatalf("task instructions missing expected scope guidance, got: %s", detail.Instructions)
	}
}

func assertTaskLaunchPreview(t *testing.T, s *Server, output string) {
	t.Helper()
	match := inboxReviewTaskLink.FindStringSubmatch(output)
	if len(match) != 2 || strings.Contains(output, "report progress and the result here") {
		t.Fatalf("expected task preview without launch boilerplate: %s", output)
	}
	detail, err := s.taskSvc.GetTaskDetail(context.Background(), match[1])
	if err != nil || detail.LatestAttempt == nil {
		t.Fatalf("preview did not represent an actual execution: %v", err)
	}
}

func TestDefaultDelegationNeverChoosesArbitraryProject(t *testing.T) {
	for _, name := range []string{"ambiguous", "conversation target", "no active project"} {
		pinned := name == "conversation target"
		t.Run(name, func(t *testing.T) {
			s, _, _, _ := inboxFixture(t)
			ctx := context.Background()
			projects := project.NewMemoryStore()
			for _, p := range []*project.Project{{ID: "default", Name: "Default", IsArchived: true}, {ID: "alpha", Name: "Alpha"}, {ID: "beta", Name: "Beta"}} {
				if name == "no active project" {
					p.IsArchived = true
				}
				if err := projects.CreateProject(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))
			resolved := s.resolveConversationContext(ctx, "agent_lifecycle", "")
			if pinned {
				room, err := s.projectStudioRepo.GetRoomByID(ctx, resolved.RoomID)
				if err != nil {
					t.Fatal(err)
				}
				room.ProjectID = "beta"
				if err := s.projectStudioRepo.UpdateRoom(ctx, room); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now().UTC()
			q := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: resolved.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", PayloadHash: "approval", CreatedAt: now, Deadline: now.Add(time.Hour)}
			plan := inboxApprovalPlan{Title: "Read-only audit", Description: "Inspect existing work without changes or deployment", ProjectName: "Default"}
			payload, _ := json.Marshal(attachmentMessage{Text: "Approved: Read-only audit", Approval: &approvedInboxPlan{Action: "approve", MessageID: db.GenerateUUID(), Plan: plan}})
			message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: attachmentEnvelope + string(payload), CreatedAt: now}
			if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(inboxDelegation{Action: "run", Title: plan.Title, Description: plan.Description, ProjectName: plan.ProjectName, AuthorizationID: q.MessageID})
			out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
			items, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: q.RoomID})
			if err != nil {
				t.Fatal(err)
			}
			if pinned {
				assertTaskLaunchPreview(t, s, out)
				if len(items) != 1 || items[0].ProjectID != "beta" {
					t.Fatalf("lost conversation project: %+v", items)
				}
			} else {
				want := "project is ambiguous"
				if name == "no active project" {
					want = "no active project"
				}
				if len(items) != 0 || !strings.Contains(out, want) {
					t.Fatalf("unresolved Default launched work: tasks=%d output=%s", len(items), out)
				}
			}
			all, err := s.projectSvc.List(ctx)
			if err != nil || len(all) != 3 {
				t.Fatalf("delegation created a replacement project: %d %v", len(all), err)
			}
		})
	}
}

func TestInboxDelegationNormalTurnNormalizesReconcileFlag(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	projects.CreateProject(ctx, &project.Project{ID: "p-reconcile", Name: "Project Reconcile"})
	s.SetProjectService(project.NewService(projects, nil, "", t.TempDir()))

	now := time.Now().UTC()
	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "p-reconcile",
		Title:     "Room Reconcile",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	msgID := db.GenerateUUID()
	q := db.InboxRequest{
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		RoomID:      roomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   msgID,
		ReplyID:     db.GenerateUUID(),
		State:       "queued",
		PayloadHash: "approval",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	plan := inboxApprovalPlan{Title: "Fix and verify", Description: "Deploy and test without regress", ProjectID: "p-reconcile"}
	payload, _ := json.Marshal(attachmentMessage{Text: "Gas", Approval: &approvedInboxPlan{Action: "approve", MessageID: db.GenerateUUID(), Plan: plan}})
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: attachmentEnvelope + string(payload), CreatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, message); err != nil {
		t.Fatal(err)
	}

	// Coordinator mistakenly sets Reconcile: true on a normal user turn
	raw, _ := json.Marshal(inboxDelegation{
		Action:          "run",
		Reconcile:       true,
		Title:           plan.Title,
		Description:     plan.Description,
		ProjectID:       plan.ProjectID,
		AuthorizationID: q.MessageID,
	})
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "the retry reconciliation contract does not match this request") {
		t.Fatalf("normal user turn was rejected due to Reconcile: true flag: %s", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: q.RoomID})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task to be launched, got %d (err: %v)", len(tasks), err)
	}
}

func TestCancelledLaunchNeedsOutcomeDeliverySkipsSettledWork(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")

	if s.cancelledLaunchNeedsOutcomeDelivery(ctx, nil) {
		t.Fatal("expected nil launch not to require outcome delivery")
	}
	if s.cancelledLaunchNeedsOutcomeDelivery(ctx, &task.TaskLaunch{ID: "l-queued", RoomID: room.RoomID, State: "queued"}) {
		t.Fatal("expected queued launch not to require cancelled outcome delivery")
	}
	if s.cancelledLaunchNeedsOutcomeDelivery(ctx, &task.TaskLaunch{ID: "l-suppressed", RoomID: room.RoomID, State: "stopped", SafeError: "Task is in terminal status."}) {
		t.Fatal("expected suppressed stopped launch not to require outcome delivery")
	}

	pending := &task.TaskLaunch{ID: "l-cancelled", TaskID: "t-cancelled", RoomID: room.RoomID, AgentID: "agent_lifecycle", State: "cancelled"}
	if !s.cancelledLaunchNeedsOutcomeDelivery(ctx, pending) {
		t.Fatal("expected unposted cancelled launch to require outcome delivery")
	}
	s.publishTaskLaunchOutcome(ctx, *pending, "cancelled", "Pekerjaan dalam antrean dibatalkan.")
	if s.cancelledLaunchNeedsOutcomeDelivery(ctx, pending) {
		t.Fatal("expected already-posted cancelled launch to be skipped without GetTaskDetail")
	}
}

func TestFormatBatchScopeBoundary(t *testing.T) {
	if got := formatBatchScopeBoundary(inboxDelegation{Title: "Solo task"}); got != "" {
		t.Fatalf("expected empty boundary for single task, got %q", got)
	}
	got := formatBatchScopeBoundary(inboxDelegation{
		Title:         "Pisahkan kredensial MCP per proyek",
		batchIndex:    2,
		batchTotal:    3,
		batchSiblings: []string{"Batasi akses GitHub per repositori", "Percepat pemberitahuan web push"},
	})
	for _, want := range []string{
		"## Batch Scope Boundary (Task 2 of 3)",
		`"Pisahkan kredensial MCP per proyek"`,
		"Out of scope for this task",
		"- Batasi akses GitHub per repositori",
		"- Percepat pemberitahuan web push",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("boundary missing %q:\n%s", want, got)
		}
	}
}

func TestApplyInboxDelegationBatchIsolatesPerTaskScope(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	msgID := db.GenerateUUID()
	msgText := "Kerjakan:\n- Batasi akses GitHub per repositori\n- Pisahkan akun koneksi MCP untuk tiap proyek\n- Percepat pemberitahuan web push"
	msg := &db.ProjectMessage{
		ID:         msgID,
		RoomID:     room.RoomID,
		AuthorType: "user",
		AuthorID:   "owner",
		Content:    msgText,
		CreatedAt:  now,
	}
	q := db.InboxRequest{
		RequestID:   db.GenerateUUID(),
		MessageID:   msg.ID,
		ReplyID:     db.GenerateUUID(),
		RoomID:      room.RoomID,
		OwnerID:     "owner",
		AgentID:     "agent_lifecycle",
		State:       "queued",
		PayloadHash: "batch-scope",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, msg); err != nil {
		t.Fatalf("accept inbox request: %v", err)
	}
	proj, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatalf("ensure default project: %v", err)
	}
	makeBlock := func(title, desc string) string {
		raw, _ := json.Marshal(inboxDelegation{
			Title:           title,
			Description:     desc,
			ProjectID:       proj.ID,
			AuthorizationID: msg.ID,
		})
		return "```cuan-delegate\n" + string(raw) + "\n```"
	}
	content := strings.Join([]string{
		"Siap, ane lanjutkan tiga prioritas.",
		makeBlock("Batasi akses GitHub per repositori", "Only restrict GitHub repository scope."),
		makeBlock("Pisahkan kredensial MCP per proyek", "Only isolate MCP credentials per project."),
		makeBlock("Percepat pemberitahuan web push", "Only speed up web push notifications."),
	}, "\n")
	out := s.applyInboxDelegation(ctx, q, content)
	if strings.Contains(out, "I could not start the work:") {
		t.Fatalf("batch delegation failed: %s", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room.RoomID})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	byTitle := map[string]*task.TaskDetailResponse{}
	for _, item := range tasks {
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil {
			t.Fatalf("get detail %s: %v", item.ID, err)
		}
		byTitle[detail.Title] = detail
	}
	mcpTask := byTitle["Pisahkan kredensial MCP per proyek"]
	if mcpTask == nil {
		t.Fatalf("missing MCP task in %+v", byTitle)
	}
	for _, want := range []string{
		"## Batch Scope Boundary (Task 2 of 3)",
		"- Batasi akses GitHub per repositori",
		"- Percepat pemberitahuan web push",
		"do NOT absorb sibling batch items",
	} {
		if !strings.Contains(mcpTask.Instructions, want) {
			t.Fatalf("MCP task missing %q:\n%s", want, mcpTask.Instructions)
		}
	}
}
