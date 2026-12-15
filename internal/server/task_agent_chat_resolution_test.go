package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxPlanGrantsTaskAgentConversationResolution(t *testing.T) {
	s, ownerToken, ownerCall, _ := inboxFixture(t)
	s.inboxStopping.Store(true) // Exercise durable admission independently of the provider.
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, ownerToken)
	if err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Test project"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	const coordinator = "agent_resolution_fixture"
	if err := s.agentRepo.CreateAgent(ctx, &db.Agent{ID: coordinator, Name: "@resolution-fixture", Harness: "agy", Provider: "agy", Enabled: true, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	createRoom := func(title, topic string) *db.ProjectRoom {
		t.Helper()
		room := &db.ProjectRoom{Title: title, Topic: topic, ProjectID: "p1"}
		if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
			t.Fatal(err)
		}
		return room
	}
	source := createRoom("Inbox coordinator", "agent-topic:"+coordinator)
	target := createRoom("Visitor conversation with authorization", "visitor")
	other := createRoom("Visitor conversation outside scope", "visitor")
	stale := createRoom("Visitor conversation with new activity", "visitor")
	active := createRoom("Visitor conversation with unfinished work", "visitor")
	missingRoomID := db.GenerateUUID()
	oldMessage := &db.ProjectMessage{RoomID: target.ID, AuthorType: "user", Content: "Preserve this message", CreatedAt: time.Now().Add(-time.Minute)}
	if err := s.projectStudioRepo.CreateMessage(ctx, oldMessage); err != nil {
		t.Fatal(err)
	}

	// Seed a completed proposal reply and approve it through the real Inbox API.
	plan := inboxApprovalPlan{
		Title: "Resolve visitor conversations", Description: "Resolve the explicitly selected conversations.",
		ProjectID: "p1", ExecutionCategory: "ops", ResolveRoomIDs: []string{target.ID, stale.ID, active.ID, missingRoomID},
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	store := s.projectStudioRepo.(db.InboxLifecycleRepository)
	seedProposal := func(t *testing.T, roomID, ownerID string) string {
		t.Helper()
		proposal := db.InboxRequest{
			RoomID: roomID, OwnerID: ownerID, AgentID: coordinator,
			RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
			State: "queued", CreatedAt: time.Now().Add(-time.Minute), Deadline: time.Now().Add(time.Hour),
		}
		if _, _, err := store.AcceptInboxRequest(ctx, proposal, &db.ProjectMessage{
			ID: proposal.MessageID, RoomID: roomID, AuthorType: "user", Content: "Show me which rooms can be archived.", CreatedAt: proposal.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		proposal.State = "completed"
		if err := store.FinishInboxRequest(ctx, proposal, &db.ProjectMessage{
			ID: proposal.ReplyID, RoomID: roomID, AuthorType: "agent", AuthorID: coordinator,
			Content: "Review the selected conversations.\n```cuan-approval\n" + string(raw) + "\n```", CreatedAt: proposal.CreatedAt.Add(time.Second),
		}); err != nil {
			t.Fatal(err)
		}
		return proposal.ReplyID
	}
	proposalID := seedProposal(t, source.ID, owner.ID)
	messages, err := s.getFormattedMessagesResult(ctx, source.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var displayedPlan *inboxApprovalPlan
	for _, message := range messages {
		if message.UUID == proposalID {
			displayedPlan = message.ApprovalPlan
		}
	}
	if displayedPlan == nil || displayedPlan.ActionNote != "Resolve these Inbox rooms: "+strings.Join(plan.ResolveRoomIDs, ", ") {
		t.Fatalf("approval card did not show the exact scope: %+v", displayedPlan)
	}
	approvalPath := "/api/v1/chat/conversations/" + source.ID + "/messages"
	approvalBody := `{"request_id":"` + db.GenerateUUID() + `","message":"Approve","approve_message_id":"` + proposalID + `","plan_action":"approve"}`
	t.Run("member cannot grant resolution", func(t *testing.T) {
		invite, err := s.authSvc.CreateInvite(ctx, owner.ID, "member@example.test", auth.RoleMember)
		if err != nil {
			t.Fatal(err)
		}
		member, err := s.authSvc.AcceptInvite(ctx, invite.Token, "Member", "memberSecretPass123")
		if err != nil {
			t.Fatal(err)
		}
		// Use a proposal produced for this member so the tested denial is the
		// Owner approval check, after normal Inbox proposal validation.
		memberRoom := createRoom("Member coordinator", "agent-topic:"+coordinator)
		memberProposalID := seedProposal(t, memberRoom.ID, member.User.ID)
		body := `{"message":"Approve","approve_message_id":"` + memberProposalID + `","plan_action":"approve"}`
		r := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+memberRoom.ID+"/messages", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+member.Token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Only the Owner can approve") {
			t.Fatalf("member approval status %d: %s", w.Code, w.Body.String())
		}
	})
	rec := ownerCall(http.MethodPost, approvalPath, approvalBody)
	if rec.Code != http.StatusAccepted {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var approval struct{ Request db.InboxRequest }
	if err := json.Unmarshal(rec.Body.Bytes(), &approval); err != nil || approval.Request.RoomID != source.ID || approval.Request.MessageID == "" {
		t.Fatalf("missing accepted approval: %v, %s", err, rec.Body.String())
	}
	// The public receipt omits the approver's identity and payload hash. The
	// native lifecycle loads them from the accepted request before delegating.
	acceptedRequest, claimed, err := store.ClaimInboxRequest(ctx, source.ID, approval.Request.RequestID)
	if err != nil || !claimed {
		t.Fatalf("could not claim native approval request: %v", err)
	}
	acceptedPlan, err := s.inboxApprovedPlan(ctx, acceptedRequest)
	if err != nil || acceptedPlan == nil {
		t.Fatalf("missing native approval: %v", err)
	}
	delegated := s.applyInboxDelegation(ctx, acceptedRequest, approvedPlanDelegation(acceptedPlan, acceptedRequest.MessageID))
	approved, err := s.taskSvc.Store().GetTask(ctx, "msg_"+approval.Request.MessageID)
	if err != nil {
		t.Fatalf("approved task was not created: %v, %s", err, delegated)
	}
	if approved.SourceRoomID != source.ID || !strings.Contains(approved.Instructions, strings.Join(plan.ResolveRoomIDs, ", ")) {
		t.Fatal("native delegation did not bind the approved room IDs to the task")
	}
	unscoped, err := s.taskSvc.CreateTask(ctx, owner.ID, task.CreateTaskRequest{
		Title: "Unrelated work", Instructions: "Room mentioned in task text: " + target.ID, SourceRoomID: source.ID, ProjectID: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	start := func(item *task.Task) (*task.TaskAttempt, string) {
		t.Helper()
		attempt, err := s.taskSvc.CreateAttempt(ctx, item.ID, "owner", task.CreateAttemptRequest{RunnerID: "fixture", AgentName: "agent_lifecycle"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
			t.Fatal(err)
		}
		_, _, token, cleanup, err := s.issueTaskAgent(ctx, item.ID, attempt.ID, "agent_lifecycle")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cleanup)
		return attempt, token
	}
	attempt, approvedToken := start(approved)
	_, unscopedToken := start(unscoped)

	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		RoomID: stale.ID, AuthorType: "user", Content: "New visitor message", CreatedAt: approval.Request.CreatedAt.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID: "pending-work", SourceRoomID: active.ID, Title: "Pending work", Status: task.TaskStatusBacklog, CreatedAt: oldMessage.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}

	call := func(taskID, roomID, token, body string) *httptest.ResponseRecorder {
		path := "/api/v1/task-agent/" + taskID + "/chat/conversations/" + roomID + "/resolution"
		req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, req)
		return rec
	}
	const resolve = `{"resolved":true}`
	t.Run("task token does not grant Owner access", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPatch, "/api/v1/chat/conversations/"+target.ID+"/resolution", strings.NewReader(resolve))
		r.Header.Set("Authorization", "Bearer "+approvedToken)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("task token reached Owner resolver: %d %s", w.Code, w.Body.String())
		}
	})
	for _, tc := range []struct {
		name, taskID, roomID, token, body string
		status                            int
	}{
		{"outside scope", approved.ID, other.ID, approvedToken, resolve, 403},
		{"source room alone", approved.ID, source.ID, approvedToken, resolve, 403},
		{"no approved scope", unscoped.ID, target.ID, unscopedToken, resolve, 403},
		{"task ID mismatch", approved.ID, target.ID, unscopedToken, resolve, 403},
		{"unauthenticated", approved.ID, target.ID, "", resolve, 401},
		{"invalid UUID", approved.ID, "invalid-id", approvedToken, resolve, 400},
		{"approved room does not exist", approved.ID, missingRoomID, approvedToken, resolve, 404},
		{"reopen forbidden", approved.ID, target.ID, approvedToken, `{"resolved":false}`, 403},
		{"cancel forbidden", approved.ID, active.ID, approvedToken, `{"resolved":true,"cancel_unfinished":true}`, 403},
		{"caller cutoff forbidden", approved.ID, stale.ID, approvedToken, `{"resolved":true,"observed_at":"2050-01-01T00:00:00Z"}`, 403},
		{"new message after approval", approved.ID, stale.ID, approvedToken, resolve, 409},
		{"unfinished work", approved.ID, active.ID, approvedToken, resolve, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if out := call(tc.taskID, tc.roomID, tc.token, tc.body); out.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", out.Code, tc.status, out.Body.String())
			}
		})
	}
	for _, room := range []*db.ProjectRoom{target, other, stale, active, source} {
		saved, err := s.projectStudioRepo.GetRoomByID(ctx, room.ID)
		if err != nil || saved.ResolvedAt != nil {
			t.Fatalf("rejected write changed room %s: %v, %+v", room.ID, err, saved)
		}
	}
	t.Run("exact scope", func(t *testing.T) {
		out := call(approved.ID, target.ID, approvedToken, resolve)
		var receipt struct {
			ID         string    `json:"id"`
			Resolved   bool      `json:"resolved"`
			ResolvedAt time.Time `json:"resolved_at"`
		}
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &receipt) != nil ||
			receipt.ID != target.ID || !receipt.Resolved || !receipt.ResolvedAt.Equal(approval.Request.CreatedAt) {
			t.Fatalf("missing scoped receipt: %d %s", out.Code, out.Body.String())
		}
		saved, err := s.projectStudioRepo.GetRoomByID(ctx, target.ID)
		if err != nil || !saved.IsResolved(oldMessage.CreatedAt) {
			t.Fatal("room was not archived", err)
		}
		messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, target.ID)
		if err != nil || len(messages) != 1 || messages[0].ID != oldMessage.ID {
			t.Fatalf("message history changed: %v, %+v", err, messages)
		}
	})
	t.Run("edited approval cannot widen scope", func(t *testing.T) {
		m, err := s.projectStudioRepo.GetMessageByID(ctx, approval.Request.MessageID)
		if err != nil {
			t.Fatal(err)
		}
		edited := decodeApprovedInboxPlan(m.Content)
		edited.Plan.ResolveRoomIDs = append(edited.Plan.ResolveRoomIDs, other.ID)
		raw, err := json.Marshal(attachmentMessage{Text: "Approve", Approval: edited})
		if err != nil {
			t.Fatal(err)
		}
		m.Content = attachmentEnvelope + string(raw)
		if err := s.projectStudioRepo.UpdateMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
		if out := call(approved.ID, other.ID, approvedToken, resolve); out.Code != http.StatusForbidden {
			t.Fatalf("changed approval granted authority: %d %s", out.Code, out.Body.String())
		}
	})
	t.Run("inactive attempt", func(t *testing.T) {
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusCanceled}); err != nil {
			t.Fatal(err)
		}
		if out := call(approved.ID, target.ID, approvedToken, resolve); out.Code != http.StatusConflict {
			t.Fatalf("inactive attempt retained access: %d %s", out.Code, out.Body.String())
		}
	})
	t.Run("authenticated coordinator and Owner", func(t *testing.T) {
		coordinatorToken, err := s.authSvc.IssueEphemeralSession(ctx, owner.ID, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		path := "/api/v1/chat/conversations/" + other.ID + "/resolution"
		req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(resolve))
		req.Header.Set("Authorization", "Bearer "+coordinatorToken)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("authenticated coordinator resolution: %d %s", w.Code, w.Body.String())
		}
		if out := ownerCall(http.MethodPatch, path, `{"resolved":false}`); out.Code != http.StatusOK {
			t.Fatalf("Owner reopen: %d %s", out.Code, out.Body.String())
		}
	})
}
