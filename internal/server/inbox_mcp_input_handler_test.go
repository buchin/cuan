package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func TestHandleSubmitInboxMCPInputResumesOnce(t *testing.T) {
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
			result = map[string]any{"resultType": "input_required", "requestState": "state-2", "inputRequests": map[string]any{"confirm_again": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "message": "One more choice.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"finish": map[string]any{"type": "boolean"}}}}}}}
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer remote.Close()

	srv, token := setupTestChatServer(t)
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
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+messageID+"/mcp-input", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		return w
	}
	first := call()
	if first.Code != http.StatusOK {
		t.Fatalf("first submit failed: %d %s", first.Code, first.Body.String())
	}
	second := call()
	if second.Code != http.StatusOK {
		t.Fatalf("duplicate submit failed: %d %s", second.Code, second.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one provider call, got %d", calls.Load())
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
