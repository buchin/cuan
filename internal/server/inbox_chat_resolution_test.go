package server

import (
	"context"
	"encoding/json"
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
	cuan := filepath.Join(t.TempDir(), "cuan")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cuan, "./cmd/server")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Cuan CLI: %v\n%s", err, output)
	}
	client := func(token string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), cuan, args...)
		cmd.Dir = clientHome
		// Keep both executables on the fixture API, even if session loading fails.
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
	resolveMCP := func(path, targetID string) (bool, string) {
		t.Helper()
		input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"resolve_inbox_conversation","arguments":{"room_id":"` + targetID + `"}}}` + "\n"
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
	// The native worker routes the approved turn to the coordinator with
	// its MCP session and the approved UUIDs, using the Inbox provider fixture.
	s.inboxStopping.Store(false)
	s.runInboxRequest(store, approved)
	s.inboxStopping.Store(true)
	waitInboxState(t, s, source.ID, approved.RequestID, "completed")
	prompts, err := os.ReadFile(filepath.Join(providerHome, "prompts"))
	if err != nil || !strings.Contains(string(prompts), "The Owner approved this Inbox resolution turn for these exact room UUIDs: "+strings.Join(plan.ResolveRoomIDs, ", ")) {
		t.Fatalf("native Inbox worker did not route the exact approved scope to the coordinator: %v", err)
	}
	assertMCPDenied(approvedSession, target.ID, "no Owner approval")
	assertCLIDenied(approvedSession, second.ID, 1, "no Owner approval")
	if code, detail := resolveCLI("", other.ID, ownerToken); code != 0 {
		t.Fatalf("Owner CLI resolve exited %d: %s", code, detail)
	}
	assertResolved(other.ID, true)
}
