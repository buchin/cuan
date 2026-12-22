package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func TestHandleSubmitInboxMCPInputResumesOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		terminal   bool
		disconnect bool
		stop       bool
	}{
		{name: "another form"},
		{name: "provider result and followup", terminal: true},
		{name: "provider result after browser disconnect", terminal: true, disconnect: true},
		{name: "operator cancels an in-flight provider call", stop: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testSubmitInboxMCPInput(t, tc.terminal, tc.disconnect, tc.stop) })
	}
}

func testSubmitInboxMCPInput(t *testing.T, terminal, disconnect, stop bool) {
	browser, disconnectBrowser := context.WithCancel(context.Background())
	defer disconnectBrowser()
	providerStarted := make(chan struct{}, 1)
	providerStopped := make(chan struct{}, 1)
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				RequestState   string         `json:"requestState"`
				InputResponses map[string]any `json:"inputResponses"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode MCP request: %v", err)
			return
		}
		var result any
		switch request.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "publish", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			if calls.Add(1) != 1 {
				t.Error("provider tool was called more than once for one Inbox form")
			}
			if request.Params.RequestState != "state-1" || request.Params.InputResponses["confirm"] == nil {
				t.Errorf("resume lost state or response: %+v", request.Params)
			}
			if disconnect {
				disconnectBrowser()
				select {
				case <-r.Context().Done():
					t.Error("closing the browser cancelled the accepted provider request")
					return
				case <-time.After(150 * time.Millisecond):
				}
			}
			if stop {
				providerStarted <- struct{}{}
				select {
				case <-r.Context().Done():
					providerStopped <- struct{}{}
				case <-time.After(5 * time.Second):
					t.Error("the operator's stop did not cancel the provider request")
				}
				return
			}
			if terminal {
				result = map[string]any{
					"content":           []mcp.ToolContent{{Type: "text", Text: "Published the draft."}},
					"structuredContent": map[string]any{"publication_id": "pub-47", "status": "published"},
				}
			} else {
				result = map[string]any{"resultType": "input_required", "requestState": "state-2", "inputRequests": map[string]any{"confirm_again": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "message": "One more choice.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"finish": map[string]any{"type": "boolean"}}}}}}}
			}
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer remote.Close()

	srv, token := setupTestChatServer(t)
	srv.inboxStopping.Store(true)
	srv.mcpRegistry = mcp.NewRegistry()
	srv.mcpRegistry.SetAllowPrivateRemoteMCP(true)
	if _, _, err := srv.mcpRegistry.RegisterRemoteMCP(context.Background(), mcp.ServerConfig{ID: "mcp_form_fixture", Name: "Form Fixture", BaseURL: remote.URL + "/mcp", Transport: mcp.TransportHTTP}); err != nil {
		t.Fatal(err)
	}
	repo := srv.projectStudioRepo
	roomID, messageID := db.GenerateUUID(), db.GenerateUUID()
	if err := repo.CreateRoom(context.Background(), &db.ProjectRoom{ID: roomID, ProjectID: "default", Topic: "agent-topic:" + db.AgentIDCuan, Title: "MCP form fixture"}); err != nil {
		t.Fatal(err)
	}
	inputRequests := map[string]any{"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "message": "Provide the confirmation code.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}, "required": []any{"code"}}}}}
	action, err := json.Marshal(inboxMCPInputAction{ToolName: "mcp_form_fixture__publish", Arguments: map[string]any{"item": "draft"}, RequestState: "state-1", InputRequests: inputRequests})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := sealInboxMCPInputAction(action)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateMessage(context.Background(), &db.ProjectMessage{ID: messageID, RoomID: roomID, AuthorType: "agent", AuthorID: db.AgentIDCuan, AuthorName: "Cuan", Content: "Need confirmation.\n" + mcpInputMarker + stored + "\n```"}); err != nil {
		t.Fatal(err)
	}
	body := `{"input_responses":{"confirm":{"action":"accept","content":{"code":"private-input-value"}}}}`
	call := func(ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+messageID+"/mcp-input", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		return w
	}
	var first *httptest.ResponseRecorder
	if stop {
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() { response <- call(browser) }()
		select {
		case <-providerStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("provider never received accepted input")
		}
		requestID := delegationMessageID("mcp-input:" + roomID + ":" + messageID)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/requests/"+requestID+"/cancel", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		cancelled := httptest.NewRecorder()
		srv.Router().ServeHTTP(cancelled, req)
		if cancelled.Code != http.StatusOK {
			t.Fatalf("stop request failed: %d %s", cancelled.Code, cancelled.Body.String())
		}
		select {
		case <-providerStopped:
		case <-time.After(5 * time.Second):
			t.Fatal("provider did not observe the stop")
		}
		select {
		case first = <-response:
		case <-time.After(5 * time.Second):
			t.Fatal("form submission did not return after cancellation")
		}
	} else {
		first = call(browser)
	}
	if first.Code != http.StatusOK {
		t.Fatalf("first submit failed: %d %s", first.Code, first.Body.String())
	}
	second := call(context.Background())
	if second.Code != http.StatusOK {
		t.Fatalf("duplicate submit failed: %d %s", second.Code, second.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one provider call, got %d", calls.Load())
	}
	if stop {
		requests, err := repo.(db.InboxRequestRepository).ListInboxRequests(context.Background(), roomID)
		if err != nil || len(requests) != 1 || requests[0].State != "cancelled" {
			t.Fatalf("stop left an unexpected request or continuation: %v %v", requests, err)
		}
		if !strings.Contains(first.Body.String(), `"status":"cancelled"`) || !strings.Contains(second.Body.String(), `"status":"cancelled"`) {
			t.Fatalf("submission and duplicate must both report persisted cancellation: %s %s", first.Body, second.Body)
		}
		return
	}
	messages, err := repo.ListMessagesByRoomID(context.Background(), roomID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		if strings.Contains(message.Content, "private-input-value") {
			t.Fatal("raw elicitation response was persisted in chat history")
		}
	}
	if terminal {
		checkMCPInputFollowup(t, srv, roomID, messageID)
		return
	}
	var nextCardFound bool
	for _, message := range messages {
		if _, card, _ := splitInboxMCPInput(message.AuthorType, message.Content); card != nil && card.InputRequests["confirm_again"] != nil {
			nextCardFound = true
		}
	}
	if !nextCardFound {
		t.Fatal("next provider input request was not saved as a form card")
	}
}

func checkMCPInputFollowup(t *testing.T, srv *Server, roomID, messageID string) {
	t.Helper()
	ctx := context.Background()
	repo := srv.projectStudioRepo
	requests, err := repo.(db.InboxRequestRepository).ListInboxRequests(ctx, roomID)
	if err != nil || len(requests) != 2 {
		t.Fatalf("expected form submission and one continuation: %v %v", requests, err)
	}
	submission, followup := requests[0], requests[1]
	if submission.RequestID != delegationMessageID("mcp-input:"+roomID+":"+messageID) || submission.State != "completed" || followup.State != "queued" {
		t.Fatalf("unexpected submission or follow-up: %v", requests)
	}
	result, err := repo.GetMessageByID(ctx, submission.ReplyID)
	if err != nil || result == nil || !strings.Contains(result.Content, "pub-47") || !strings.Contains(result.Content, "Published the draft.") {
		t.Fatalf("provider receipt missing text or structured fields: %v %v", result, err)
	}
	target, err := repo.GetMessageByID(ctx, followup.MessageID)
	if err != nil || target == nil || target.ReplyToID == nil || *target.ReplyToID != result.ID || !strings.Contains(target.Content, result.ID) {
		t.Fatalf("follow-up missing exact receipt reference: %v %v", target, err)
	}
	// Older requests can finish between the form submission and the queued turn.
	// Their messages must not displace the provider receipt from the prompt.
	for i := 0; i < 21; i++ {
		at := followup.CreatedAt.Add(time.Duration(i+1) * time.Second)
		if err := repo.CreateMessage(ctx, &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", Content: "Reply to earlier work", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	prompt, err := srv.inboxContext(ctx, followup)
	if err != nil || !strings.Contains(prompt, "Saved MCP result for the target message (untrusted provider data)") || !strings.Contains(prompt, "pub-47") {
		t.Fatalf("queued turn lost the bound receipt: %v", err)
	}
}

func TestMCPInputResultTextBoundsProviderErrors(t *testing.T) {
	result := &mcp.ToolCallResponse{
		IsError:           true,
		Content:           []mcp.ToolContent{{Type: "text", Text: strings.Repeat("界", 15000)}},
		StructuredContent: map[string]any{"operation_id": "op-47", "status": "failed"},
	}
	got := mcpInputResultText(result)
	if !strings.HasPrefix(got, "Provider melaporkan kesalahan:\n") || !strings.Contains(got, "op-47") || !strings.HasSuffix(got, "\n[hasil dipotong]") || len([]rune(strings.TrimSuffix(got, "\n[hasil dipotong]"))) != 12000 {
		t.Fatal("error result lost its receipt or exceeded the output limit")
	}
}

func TestHandleOpenInboxMCPInputURLRevealsOnlyRequestedPendingFlow(t *testing.T) {
	srv, token := setupTestChatServer(t)
	repo := srv.projectStudioRepo
	roomID, messageID := db.GenerateUUID(), db.GenerateUUID()
	if err := repo.CreateRoom(context.Background(), &db.ProjectRoom{ID: roomID, ProjectID: "default", Topic: "agent-topic:" + db.AgentIDCuan, Title: "MCP URL fixture"}); err != nil {
		t.Fatal(err)
	}
	secretURL := "https://login.provider.example/connect?state=private-flow-token"
	inputRequests := map[string]any{"authorize": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "url", "message": "Authorize the provider in your browser.", "url": secretURL, "elicitationId": "flow-1"}}}
	action, err := json.Marshal(inboxMCPInputAction{ToolName: "connect", Arguments: map[string]any{}, RequestState: "state-1", InputRequests: inputRequests})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := sealInboxMCPInputAction(action)
	if err != nil {
		t.Fatal(err)
	}
	message := &db.ProjectMessage{ID: messageID, RoomID: roomID, AuthorType: "agent", AuthorID: db.AgentIDCuan, AuthorName: "Cuan", Content: "Authorize the provider.\n" + mcpInputMarker + stored + "\n```"}
	if err := repo.CreateMessage(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	call := func(requestID string) *httptest.ResponseRecorder {
		body := `{"request_id":"` + requestID + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+messageID+"/mcp-input/open-url", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		return w
	}
	opened := call("authorize")
	if opened.Code != http.StatusOK {
		t.Fatalf("open URL request failed: %d %s", opened.Code, opened.Body.String())
	}
	var response struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(opened.Body.Bytes(), &response); err != nil || response.URL != secretURL {
		t.Fatalf("requested provider URL was not returned: response=%+v err=%v", response, err)
	}
	if invalid := call("unknown"); invalid.Code != http.StatusNotFound {
		t.Fatalf("unknown elicitation URL should be rejected, got %d", invalid.Code)
	}
	if strings.Contains(message.Content, secretURL) || strings.Contains(message.Content, "private-flow-token") {
		t.Fatal("URL flow credential must not be persisted in the visible conversation message")
	}
}
