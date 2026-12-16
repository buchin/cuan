package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxPlanGrantsCoordinatorResolutionOnlyForCurrentOwnerApproval(t *testing.T) {
	s, ownerToken, ownerCall, providerHome := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, ownerToken)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(s.Router())
	defer api.Close()
	s.cfg.RunnerServerURL = api.URL

	clientHome := t.TempDir()
	// TestMain starts the production CLI or MCP handler in a fresh process.
	// Reuse the test binary so no nested Go build runs inside the server suite.
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client := func(token string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), executable, args...)
		cmd.Dir = clientHome
		// Keep both processes on the fixture API, even if session loading fails.
		cmd.Env = []string{"HOME=" + clientHome, "CUAN_API_URL=" + api.URL, "CUAN_AUTH_TOKEN=" + token}
		return cmd
	}

	createRoom := func(title, topic string) *db.ProjectRoom {
		t.Helper()
		room := &db.ProjectRoom{Title: title, Topic: topic, ProjectID: "p1"}
		if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
			t.Fatal(err)
		}
		return room
	}
	source := createRoom("Inbox coordinator", "agent-topic:agent_lifecycle")
	other := createRoom("Other visitor", "visitor")
	target := createRoom("Approved visitor", "visitor")
	second := createRoom("Second approved visitor", "visitor")
	stale := createRoom("Visitor with activity after approval", "visitor")
	message := func(roomID string, at time.Time) *db.ProjectMessage {
		t.Helper()
		m := &db.ProjectMessage{RoomID: roomID, AuthorType: "user", AuthorName: "Visitor", Content: "Preserve this message", CreatedAt: at}
		if err := s.projectStudioRepo.CreateMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	message(other.ID, time.Now().Add(-time.Minute))
	history := message(target.ID, time.Now().Add(-time.Minute))
	cliHistory := message(second.ID, time.Now().Add(-time.Minute))

	store := s.projectStudioRepo.(db.InboxLifecycleRepository)
	finish := func(q db.InboxRequest, reply *db.ProjectMessage) {
		t.Helper()
		q.State = "completed"
		if err := store.FinishInboxRequest(ctx, q, reply); err != nil {
			t.Fatal(err)
		}
	}
	messagesPath := "/api/v1/chat/conversations/" + source.ID + "/messages"
	acceptAndClaim := func(body string) db.InboxRequest {
		t.Helper()
		w := ownerCall(http.MethodPost, messagesPath, body)
		var receipt struct{ Request db.InboxRequest }
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Request.RequestID == "" {
			t.Fatalf("could not accept Inbox request: %d %s", w.Code, w.Body.String())
		}
		claimed, ok, err := store.ClaimInboxRequest(ctx, receipt.Request.RoomID, receipt.Request.RequestID)
		if err != nil || !ok {
			t.Fatalf("could not claim Inbox request: %t %v", ok, err)
		}
		return claimed
	}
	session := func(q db.InboxRequest) string {
		t.Helper()
		turn := context.WithValue(ctx, tasteMemberKey{}, owner.ID)
		turn = context.WithValue(turn, inboxRequestTraceKey{}, inboxRequestTrace{
			RoomID: q.RoomID, RequestID: q.RequestID, AgentID: q.AgentID,
		})
		path, cleanup, err := s.prepareInboxChatSession(turn, t.TempDir(), "")
		if err != nil || path == "" {
			t.Fatalf("prepare Inbox session: %v", err)
		}
		t.Cleanup(cleanup)
		return path
	}
	resolveMCP := func(path, targetID string, verifyOnly ...bool) (bool, string) {
		t.Helper()
		mode := ""
		if len(verifyOnly) > 0 && verifyOnly[0] {
			mode = `,"verify_only":true`
		}
		input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"resolve_inbox_conversation","arguments":{"room_id":"` + targetID + `"` + mode + `}}}` + "\n"
		cmd := client("fixture-unconfigured", "mcp", "--inbox-chat", path)
		cmd.Stdin = strings.NewReader(input)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("MCP process: %v\n%s", err, output)
		}
		var rpc struct {
			Result *struct {
				IsError bool `json:"isError"`
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal(output, &rpc); err != nil || rpc.Result == nil || len(rpc.Result.Content) != 1 {
			t.Fatalf("missing MCP result: %v %s", err, output)
		}
		return rpc.Result.IsError, rpc.Result.Content[0].Text
	}
	resolveCLI := func(path, targetID, token string) (int, string) {
		t.Helper()
		cmd := client(token, "chat", "resolve", targetID)
		if path != "" {
			cmd.Env = append(cmd.Env, diagnostics.InboxChatSessionFileEnv+"="+path)
		}
		output, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(output)
		}
		if failure, ok := err.(*exec.ExitError); ok {
			return failure.ExitCode(), string(output)
		}
		t.Fatalf("CLI process: %v", err)
		return 0, ""
	}
	assertResolved := func(id string, want bool) {
		t.Helper()
		room, err := s.projectStudioRepo.GetRoomByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if (room.ResolvedAt != nil) != want {
			t.Fatalf("resolved=%t, want %t", room.ResolvedAt != nil, want)
		}
	}
	assertMCPDenied := func(path, id, reason string) {
		t.Helper()
		isError, detail := resolveMCP(path, id)
		if !isError || !strings.Contains(detail, reason) {
			t.Fatalf("expected MCP denial (%s), got isError=%t, %s", reason, isError, detail)
		}
	}
	assertCLIDenied := func(path, id string, wantExit int, reason string) {
		t.Helper()
		// Even a configured Owner client must not override a scoped or invalid session.
		code, detail := resolveCLI(path, id, ownerToken)
		if code != wantExit || !strings.Contains(detail, reason) {
			t.Fatalf("expected CLI denial (exit %d, %s), got exit %d: %s", wantExit, reason, code, detail)
		}
	}

	readOnly := acceptAndClaim(`{"message":"Summarize my Inbox and leave conversation statuses unchanged","request_id":"` + db.GenerateUUID() + `"}`)
	noApproval := session(readOnly)
	assertMCPDenied(noApproval, other.ID, "no Owner approval")
	assertCLIDenied(noApproval, other.ID, 1, "no Owner approval")
	assertResolved(other.ID, false)
	finish(readOnly, nil)

	// Admit the saved proposal through the real Inbox router and issue the
	// MCP session from the context of the accepted Owner turn.
	proposal := acceptAndClaim(`{"message":"Which visitors are ready to archive?","request_id":"` + db.GenerateUUID() + `"}`)
	plan := inboxApprovalPlan{
		Title: "Archive visitors", Description: "Archive the selected conversations and preserve their messages.",
		ResolveRoomIDs: []string{target.ID, second.ID, stale.ID},
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	finish(proposal, &db.ProjectMessage{
		ID: proposal.ReplyID, RoomID: source.ID, AuthorType: "agent", AuthorID: proposal.AgentID,
		Content: "Selected conversations:\n```cuan-approval\n" + string(raw) + "\n```", CreatedAt: time.Now(),
	})
	approval := `{"request_id":"` + db.GenerateUUID() + `","message":"Approve","approve_message_id":"` + proposal.ReplyID + `","plan_action":"approve"}`
	raw, err = os.ReadFile(noApproval)
	if err != nil {
		t.Fatal(err)
	}
	var priorSession diagnostics.InboxChatSession
	if err := json.Unmarshal(raw, &priorSession); err != nil {
		t.Fatal(err)
	}
	spoof := httptest.NewRequest(http.MethodPost, messagesPath, strings.NewReader(approval))
	spoof.Header.Set("Authorization", "Bearer "+priorSession.AuthToken)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, spoof)
	if w.Code != http.StatusForbidden {
		t.Fatalf("coordinator attempted to approve its own proposal: %d %s", w.Code, w.Body.String())
	}

	mixed := acceptAndClaim(`{"message":"Oke gas, rangkum saja dan jangan ubah status","request_id":"` + db.GenerateUUID() + `"}`)
	assertMCPDenied(session(mixed), target.ID, "no Owner approval")
	finish(mixed, nil)

	approved := acceptAndClaim(approval)
	saved, err := s.inboxApprovedPlan(ctx, approved)
	if err != nil || saved == nil || !saved.Plan.coordinatorResolution() {
		t.Fatalf("missing Inbox-only approval: %v", err)
	}
	approvedSession := session(approved)
	assertMCPDenied(approvedSession, other.ID, "no Owner approval")
	assertCLIDenied(approvedSession, other.ID, 1, "no Owner approval")
	assertMCPDenied(approvedSession, "invalid", "valid conversation UUID")
	assertCLIDenied(approvedSession, "invalid", 2, "Usage: cuan chat resolve <room-id>")
	assertMCPDenied(noApproval, target.ID, "no Owner approval")
	assertCLIDenied(noApproval, second.ID, 1, "no Owner approval")
	assertCLIDenied(filepath.Join(clientHome, "missing-session"), second.ID, 1, "chat session unavailable")
	message(stale.ID, time.Now())
	assertMCPDenied(approvedSession, stale.ID, "New messages arrived")
	assertCLIDenied(approvedSession, stale.ID, 1, "New messages arrived")
	assertResolved(target.ID, false)
	assertResolved(second.ID, false)
	assertResolved(other.ID, false)
	assertResolved(stale.ID, false)
	assertMCPStatus := func(want bool) {
		t.Helper()
		isError, detail := resolveMCP(approvedSession, target.ID, true)
		var status struct {
			Resolved *bool `json:"resolved"`
		}
		if isError || json.Unmarshal([]byte(detail), &status) != nil || status.Resolved == nil || *status.Resolved != want {
			t.Fatalf("MCP verification: want resolved=%t, got %s", want, detail)
		}
	}
	assertMCPStatus(false)
	if isError, _ := resolveMCP(approvedSession, other.ID, true); !isError {
		t.Fatal("MCP read an unapproved room")
	}
	assertResolved(target.ID, false)
	if isError, detail := resolveMCP(approvedSession, target.ID); isError {
		t.Fatalf("approved MCP resolve failed: %s", detail)
	}
	if code, detail := resolveCLI(approvedSession, second.ID, "fixture-unconfigured"); code != 0 {
		assertResolved(second.ID, false)
		t.Fatalf("approved CLI resolve exited %d: %s", code, detail)
	} else {
		var receipt struct {
			ID       string
			Resolved bool
		}
		if err := json.Unmarshal([]byte(detail), &receipt); err != nil || receipt.ID != second.ID || !receipt.Resolved {
			t.Fatalf("approved CLI did not confirm the target: %v %s", err, detail)
		}
	}
	assertMCPStatus(true)
	for _, id := range []string{target.ID, second.ID} {
		assertResolved(id, true)
	}
	for _, id := range []string{other.ID, stale.ID} {
		assertResolved(id, false)
	}
	for _, original := range []*db.ProjectMessage{history, cliHistory} {
		if savedMessage, err := s.projectStudioRepo.GetMessageByID(ctx, original.ID); err != nil || savedMessage == nil || savedMessage.Content != original.Content {
			t.Fatalf("resolved conversation history was not preserved: %v", err)
		}
	}
	// The worker reports stored outcomes for the approved rooms without
	// routing the reply through the provider.
	s.inboxStopping.Store(false)
	s.runInboxRequest(store, approved)
	s.inboxStopping.Store(true)
	waitInboxState(t, s, source.ID, approved.RequestID, "completed")
	if _, err := os.Stat(filepath.Join(providerHome, "prompts")); !os.IsNotExist(err) {
		t.Fatalf("archive approval unexpectedly called a provider: %v", err)
	}
	reply, err := s.projectStudioRepo.GetMessageByID(ctx, approved.ReplyID)
	if err != nil || reply == nil || !strings.Contains(reply.Content, "2 dari 3 percakapan terarsip") || !strings.Contains(reply.Content, stale.ID) {
		t.Fatalf("expected a native partial result, got %+v, %v", reply, err)
	}
	assertMCPDenied(approvedSession, target.ID, "no Owner approval")
	assertCLIDenied(approvedSession, second.ID, 1, "no Owner approval")
	if code, detail := resolveCLI("", other.ID, ownerToken); code != 0 {
		t.Fatalf("Owner CLI resolve exited %d: %s", code, detail)
	}
	assertResolved(other.ID, true)
}

func TestInboxPlanGrantsNativeResolutionAndAcceptsOnlyMatchingTask(t *testing.T) {
	for _, scenario := range []string{"matching", "different rooms", "unchecked criterion", "review saved archive", "review reopened room", "review criterion mismatch", "review missing archive", "review native card", "review ambiguous card"} {
		t.Run(scenario, func(t *testing.T) {
			s, token, call, providerHome := inboxFixture(t)
			ctx := t.Context()
			owner, err := s.authSvc.ValidateToken(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			createRoom := func(title string) string {
				room := &db.ProjectRoom{Title: title, ProjectID: "p1"}
				if title == "Approval conversation" {
					room.Topic = "agent-topic:agent_lifecycle"
				}
				if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
					t.Fatal(err)
				}
				return room.ID
			}
			source := createRoom("Approval conversation")
			target := createRoom("Visitor to archive")
			other := createRoom("Outside approved scope")
			store := s.projectStudioRepo.(db.InboxLifecycleRepository)
			saveApproval := func(plan inboxApprovalPlan, at time.Time) db.InboxRequest {
				approved := &approvedInboxPlan{Action: "approve", MessageID: db.GenerateUUID(), Plan: plan}
				payload, err := json.Marshal(attachmentMessage{Text: "Approved", Approval: approved})
				if err != nil {
					t.Fatal(err)
				}
				message := &db.ProjectMessage{
					ID: db.GenerateUUID(), RoomID: source, AuthorType: "user", AuthorID: "operator_user",
					Content: attachmentEnvelope + string(payload), CreatedAt: at,
				}
				q := db.InboxRequest{
					RoomID: source, OwnerID: owner.ID, AgentID: db.AgentIDCuan, MessageID: message.ID,
					RequestID: delegationMessageID("approve-plan:" + source + ":" + approved.MessageID),
					ReplyID:   db.GenerateUUID(), PayloadHash: fmt.Sprintf("%x", sha256.Sum256([]byte(message.Content))),
					CreatedAt: at, Deadline: at.Add(time.Hour), State: "queued",
				}
				if _, _, err := store.AcceptInboxRequest(ctx, q, message); err != nil {
					t.Fatal(err)
				}
				claimed, ok, err := store.ClaimInboxRequest(ctx, source, q.RequestID)
				if !ok || err != nil {
					t.Fatalf("approval claim failed: %v", err)
				}
				return claimed
			}
			now := time.Now().UTC()
			priorRoom := target
			if scenario == "different rooms" {
				priorRoom = other
			}
			reviewOnly := strings.HasPrefix(scenario, "review ")
			originalPlan := inboxApprovalPlan{Title: "Archive selected visitor", ProjectID: "p1",
				ExecutionCategory: task.ExecutionCategoryOps, ResolveRoomIDs: []string{priorRoom}}
			if reviewOnly {
				// Historical tasks can predate the typed room scope.
				originalPlan.ResolveRoomIDs = nil
			}
			original := saveApproval(originalPlan, now.Add(-time.Minute))
			original.State = "completed"
			if err := store.FinishInboxRequest(ctx, original, nil); err != nil {
				t.Fatal(err)
			}
			item := &task.Task{
				ID: "msg_" + original.MessageID, Title: "Archive visitor", ProjectID: "p1",
				SourceRoomID: source, SourceMessageID: original.MessageID, ExecutionCategory: task.ExecutionCategoryOps,
				Status: task.TaskStatusBlocked, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
				DoDChecklist: []task.DoDItem{{ID: "archive", Text: priorRoom}},
			}
			if scenario == "unchecked criterion" {
				item.DoDChecklist = append(item.DoDChecklist, task.DoDItem{ID: "report", Text: "Publish the weekly report"})
			}
			nativeCard := scenario == "review native card" || scenario == "review ambiguous card"
			if nativeCard {
				item.DoDChecklist = append(item.DoDChecklist, task.DoDItem{ID: "report", Text: "Verify ```cuan-task and the archived room."})
			}
			if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			attempt := &task.TaskAttempt{ID: "failed-attempt", TaskID: item.ID, AttemptNumber: 1, Status: task.AttemptStatusFailed, CreatedAt: now}
			if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
				t.Fatal(err)
			}

			plan := inboxApprovalPlan{Title: "Archive selected visitor", ResolveRoomIDs: []string{target, target}, ResolutionTaskID: item.ID}
			var savedArchive *time.Time
			if reviewOnly {
				plan.ResolutionReviewCriteria = []string{priorRoom}
				if scenario == "review criterion mismatch" {
					plan.ResolutionReviewCriteria = []string{"Publish the weekly report"}
				}
				if scenario != "review missing archive" {
					archive := saveApproval(inboxApprovalPlan{Title: "Archive room", ResolveRoomIDs: []string{target}}, now.Add(-30*time.Second))
					s.runInboxRequest(store, archive)
					waitInboxState(t, s, source, archive.RequestID, "completed")
					room, err := s.projectStudioRepo.GetRoomByID(ctx, target)
					if err != nil || room.ResolvedAt == nil {
						t.Fatalf("could not stage saved archive: %+v %v", room, err)
					}
					savedArchive = room.ResolvedAt
				}
				if scenario == "review reopened room" {
					if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
						RoomID: target, AuthorType: "user", Content: "A new visitor message", CreatedAt: now.Add(-time.Second),
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if nativeCard {
				if scenario == "review ambiguous card" {
					archive := saveApproval(inboxApprovalPlan{Title: "Archive another room", ResolveRoomIDs: []string{other}}, now.Add(-10*time.Second))
					s.runInboxRequest(store, archive)
				}
				path := "/api/v1/chat/conversations/" + source + "/messages"
				submit := func(payload map[string]string) db.InboxRequest {
					t.Helper()
					payload["request_id"] = db.GenerateUUID()
					body, err := json.Marshal(payload)
					if err != nil {
						t.Fatal(err)
					}
					w := call(http.MethodPost, path, string(body))
					var receipt struct{ Request db.InboxRequest }
					if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
						t.Fatalf("could not accept command: %d %s", w.Code, w.Body.String())
					}
					waitInboxState(t, s, source, receipt.Request.RequestID, "completed")
					return receipt.Request
				}
				q := submit(map[string]string{"message": "/verifikasi-arsip " + item.ID})
				message, err := s.projectStudioRepo.GetMessageByID(ctx, q.ReplyID)
				if err != nil || message == nil {
					t.Fatalf("native command reply: %v", err)
				}
				gotPlan := parseInboxApprovalPlan(message.Content)
				gotTask, err := s.taskSvc.Store().GetTask(ctx, item.ID)
				if err != nil || gotTask.Status != task.TaskStatusBlocked || gotTask.DoDChecklist[0].Completed {
					t.Fatalf("proposal changed the task: %+v %v", gotTask, err)
				}
				if scenario == "review ambiguous card" {
					if gotPlan != nil || !strings.Contains(message.Content, "Kartu verifikasi belum bisa dibuat") {
						t.Fatalf("ambiguous history produced a proposal: %s", message.Content)
					}
				} else {
					if !strings.Contains(message.Content, "Bukti arsip ditemukan untuk 1 percakapan") ||
						gotPlan == nil || gotPlan.ResolutionTaskID != item.ID || len(gotPlan.ResolveRoomIDs) != 1 ||
						gotPlan.ResolveRoomIDs[0] != target || len(gotPlan.ResolutionReviewCriteria) != len(item.DoDChecklist) ||
						gotPlan.ResolutionReviewCriteria[1] != item.DoDChecklist[1].Text {
						t.Fatalf("incorrect saved proposal: %+v", gotPlan)
					}
					approval := submit(map[string]string{"message": "Setuju", "approve_message_id": q.ReplyID})
					reply, err := s.projectStudioRepo.GetMessageByID(ctx, approval.ReplyID)
					if err != nil || reply == nil || !strings.Contains(reply.Content, "Task terkait sudah tuntas") {
						t.Fatalf("incorrect approval receipt: %+v %v", reply, err)
					}
					gotTask, err = s.taskSvc.Store().GetTask(ctx, item.ID)
					if err != nil || gotTask.Status != task.TaskStatusDone || !gotTask.DoDChecklist[1].Completed {
						t.Fatalf("approval did not complete the task: %+v %v", gotTask, err)
					}
				}
				room, err := s.projectStudioRepo.GetRoomByID(ctx, target)
				if err != nil || room.ResolvedAt == nil || !room.ResolvedAt.Equal(*savedArchive) {
					t.Fatalf("review changed the original archive: %+v %v", room, err)
				}
				latest, err := s.taskSvc.Store().GetLatestAttempt(ctx, item.ID)
				if err != nil || latest.ID != attempt.ID || latest.Status != task.AttemptStatusFailed {
					t.Fatalf("review changed the original attempt: %+v %v", latest, err)
				}
				if _, err := os.Stat(filepath.Join(providerHome, "prompts")); !os.IsNotExist(err) {
					t.Fatalf("native card unexpectedly called a provider: %v", err)
				}
				return
			}
			approval := saveApproval(plan, now)
			if reviewOnly {
				bearer, err := s.authSvc.IssueInboxTurnSession(ctx, owner.ID, source, approval.RequestID)
				if err != nil {
					t.Fatal(err)
				}
				call := func(id, body string) *httptest.ResponseRecorder {
					r := httptest.NewRequest(http.MethodPatch, "/api/v1/chat/conversations/"+id+"/resolution", strings.NewReader(body))
					r.Header.Set("Authorization", "Bearer "+bearer)
					w := httptest.NewRecorder()
					s.Router().ServeHTTP(w, r)
					return w
				}
				if w := call(target, `{"resolved":true}`); w.Code != http.StatusForbidden {
					t.Fatalf("verification approval allowed archive: %d %s", w.Code, w.Body.String())
				}
				if w := call(other, `{"verify_only":true}`); w.Code != http.StatusForbidden {
					t.Fatalf("verification approval exposed an unrelated room: %d %s", w.Code, w.Body.String())
				}
				if w := call(target, `{"verify_only":true}`); w.Code != http.StatusOK {
					t.Fatalf("verification approval could not read its own room: %d %s", w.Code, w.Body.String())
				}
			}
			s.runInboxRequest(store, approval)
			waitInboxState(t, s, source, approval.RequestID, "completed")
			reply, err := s.projectStudioRepo.GetMessageByID(ctx, approval.ReplyID)
			expectedReply := "1 dari 1 percakapan terarsip"
			if reviewOnly {
				expectedReply = "Task masih tertahan"
				if scenario == "review saved archive" {
					expectedReply = "1 dari 1 percakapan terverifikasi terarsip"
				}
			}
			if err != nil || reply == nil || !strings.Contains(reply.Content, expectedReply) {
				t.Fatalf("invalid archive receipt: %+v, %v", reply, err)
			}
			if reviewOnly {
				room, err := s.projectStudioRepo.GetRoomByID(ctx, target)
				if err != nil || (savedArchive == nil && room.ResolvedAt != nil) ||
					(savedArchive != nil && (room.ResolvedAt == nil || !room.ResolvedAt.Equal(*savedArchive))) {
					t.Fatalf("read-only review changed the room: %+v %v", room, err)
				}
			}
			got, err := s.taskSvc.Store().GetTask(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := task.TaskStatusBlocked
			if scenario == "matching" || scenario == "review saved archive" {
				want = task.TaskStatusDone
			}
			if got.Status != want || got.DoDChecklist[0].Completed != (want == task.TaskStatusDone) {
				t.Fatalf("task after archive: %+v, want %s", got, want)
			}
			latest, err := s.taskSvc.Store().GetLatestAttempt(ctx, item.ID)
			if err != nil || latest.ID != attempt.ID || latest.Status != task.AttemptStatusFailed {
				t.Fatalf("archive must preserve the original attempt: %+v %v", latest, err)
			}
			untouched, err := s.projectStudioRepo.GetRoomByID(ctx, other)
			if err != nil || untouched.ResolvedAt != nil {
				t.Fatalf("archive affected an unapproved room: %+v %v", untouched, err)
			}
			if _, err := os.Stat(filepath.Join(providerHome, "prompts")); !os.IsNotExist(err) {
				t.Fatalf("archive approval unexpectedly called a provider: %v", err)
			}
		})
	}
}
