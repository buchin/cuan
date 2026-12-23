package diagnostics

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/taskcli"
)

func TestInboxChatMCP_ExposesAllNativeToolsAndValidSchemas(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID:    "owner_1",
		RoomID:     "room_1",
		RequestID:  "req_1",
		APIURL:     "http://127.0.0.1:1",
		AuthToken:  "tok_1",
		ObservedAt: time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := RunInboxChatMCP(sessionPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}

	var resp struct {
		Result struct {
			Tools []mcpToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("invalid tools/list JSON: %v (%s)", err, out.String())
	}
	wantCount := len(nativeMCPTools) + len(gtdMCPToolDefinitions)
	if len(resp.Result.Tools) != wantCount {
		t.Fatalf("expected %d tools, got %d", wantCount, len(resp.Result.Tools))
	}

	seen := map[string]bool{}
	for _, tool := range resp.Result.Tools {
		seen[tool.Name] = true
		if strings.TrimSpace(tool.Name) == "" || strings.TrimSpace(tool.Description) == "" {
			t.Fatalf("tool %+v has empty name or description", tool)
		}
		if typ, _ := tool.InputSchema["type"].(string); typ != "object" {
			t.Fatalf("tool %s schema type = %q, want object", tool.Name, typ)
		}
	}
	for _, expected := range []string{"list_inbox_conversations", "get_inbox_messages", "read_inbox_attachment", "resolve_inbox_conversation", "list_tasks", "get_task", "update_task", "cancel_task", "retry_task", "steer_task", "delete_task", "get_task_diff", "get_task_logs", "list_github_issues", "list_github_pull_requests", "add_contact_memory", "list_projects", "get_contact"} {
		if !seen[expected] {
			t.Fatalf("missing expected tool %s", expected)
		}
	}
}

func TestInboxChatMCP_ReadsOnlyAttachmentReferencedByExactRoomMessage(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	const roomID = "11111111-1111-4111-8111-111111111111"
	const messageID = "22222222-2222-4222-8222-222222222222"
	const attachmentID = "33333333-3333-4333-8333-333333333333"
	imageBytes := []byte("image-fixture")
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/chat/conversations/" + roomID + "/messages":
			if r.URL.Query().Get("limit") != "all" || r.URL.Query().Get("redact_customer_credentials") != "1" {
				http.Error(w, "missing exact snapshot request", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"messages":[{"id":2,"uuid":"` + messageID + `","author_type":"user","attachments":[{"id":"` + attachmentID + `","name":"screen.png","type":"image/png"}]}]}`))
		case "/api/v1/chat/attachments/" + attachmentID:
			downloads++
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imageBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{OwnerID: "owner_1", RoomID: roomID, RequestID: "req_1", APIURL: srv.URL, AuthToken: "scoped-chat-token", ObservedAt: time.Now().UTC()})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_inbox_attachment","arguments":{"room_id":"` + roomID + `","message_id":"` + messageID + `","attachment_id":"` + attachmentID + `"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_inbox_attachment","arguments":{"room_id":"` + roomID + `","message_id":"wrong-message","attachment_id":"` + attachmentID + `"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_inbox_attachment","arguments":{"room_id":"` + roomID + `","message_id":"2","attachment_id":"` + attachmentID + `"}}}`,
	}, "\n") + "\n"
	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 tool responses, got %d: %s", len(lines), out.String())
	}
	var good struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Data string `json:"data"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &good); err != nil {
		t.Fatal(err)
	}
	if good.Result.IsError || len(good.Result.Content) != 2 || good.Result.Content[1].Type != "image" || good.Result.Content[1].Data != base64.StdEncoding.EncodeToString(imageBytes) {
		t.Fatalf("attachment image not returned as native MCP image content: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"isError":true`) || !strings.Contains(lines[1], "not referenced by that message") || downloads != 2 {
		t.Fatalf("unreferenced attachment was not rejected before download: downloads=%d response=%s", downloads, lines[1])
	}
	if err := json.Unmarshal([]byte(lines[2]), &good); err != nil {
		t.Fatal(err)
	}
	if good.Result.IsError || len(good.Result.Content) != 2 || good.Result.Content[1].Type != "image" || good.Result.Content[1].Data != base64.StdEncoding.EncodeToString(imageBytes) || downloads != 2 {
		t.Fatalf("numeric message id alias did not return referenced attachment: downloads=%d response=%s", downloads, lines[2])
	}
}

func TestInboxChatMCP_AuthenticatedCallsAndRoomTaskInspection(t *testing.T) {
	const resolveRoom = "11111111-1111-4111-8111-111111111111"
	t.Setenv("CUAN_AUTH_TOKEN", "ambient-leaked-token")
	t.Setenv("DATABASE_URL", "postgres://invalid:invalid@127.0.0.1:1/invalid")
	// A provider launcher may carry a task capability in its environment. The
	// authenticated Inbox session must clear it so Owner room reads stay on the
	// short-lived Owner API session instead of the isolated task endpoint.
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/stale-task-capability.json")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "stale-task-capability")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/chat/contacts":
			_, _ = w.Write([]byte(`{"contacts":[{"conversation_id":"room-xyz","name":"Regresi Snapshot Verifier","project_id":"proj_1","task_count":2,"active_tasks":1},{"conversation_id":"` + resolveRoom + `","resolution_observed_at":"2026-11-10T08:00:00Z"}]}`))
		case "/api/v1/chat/conversations/" + resolveRoom + "/resolution":
			var payload map[string]any
			if r.Method != http.MethodPatch || json.NewDecoder(r.Body).Decode(&payload) != nil ||
				payload["resolved"] != true || payload["observed_at"] != "2026-11-10T08:00:00Z" {
				http.Error(w, "missing resolution observation", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"id":"` + resolveRoom + `","resolved":true,"resolved_at":"2026-11-10T08:00:00Z"}`))
		case "/api/v1/chat/conversations/room-xyz/messages":
			_, _ = w.Write([]byte(`{"messages":[{"id":"msg-1","room_id":"room-xyz","author_type":"user","author_name":"User","content":"cek status"}]}`))
		case "/api/v1/tasks":
			_, _ = w.Write([]byte(`{"tasks":[{"id":"task_1","project_id":"proj_1","title":"Fix MCP","status":"doing","priority":"high"}]}`))
		case "/api/v1/contacts":
			_, _ = w.Write([]byte(`{"contacts":[{"id":"contact_cur","session_uuid":"room-xyz","name":"Budi","email":"budi@example.invalid"}]}`))
		case "/api/v1/contacts/contact_cur/memory":
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	workspace := t.TempDir()
	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID:          "owner_1",
		RoomID:           "room-xyz",
		RequestID:        "req_1",
		Workspace:        workspace,
		CurrentContactID: "contact_cur",
		APIURL:           srv.URL,
		AuthToken:        "scoped-chat-token",
		ObservedAt:       time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_inbox_messages","arguments":{"room_id":"room-xyz","limit":10}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tasks","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_contact","arguments":{"contact_id":"current"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"resolve_inbox_conversation","arguments":{"room_id":"` + resolveRoom + `"}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut)
	if code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 responses, got %d: %s", len(lines), out.String())
	}
	expectedSubstrings := []string{
		"Regresi Snapshot Verifier",
		"cek status",
		"Fix MCP",
		"budi@example.invalid",
		resolveRoom,
	}
	for i, want := range expectedSubstrings {
		if strings.Contains(lines[i], `"isError":true`) || !strings.Contains(lines[i], want) {
			t.Fatalf("response %d failed: want %q in %s", i+1, want, lines[i])
		}
	}
}

func TestInboxChatMCP_SearchForwardsQueryAndStatusWithoutRoomID(t *testing.T) {
	var forwarded []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v1/chat/contacts" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		forwarded = append(forwarded, q.Get("q")+"|"+q.Get("tab")+"|"+q.Get("view"))
		w.Header().Set("Content-Type", "application/json")
		if q.Get("q") == "Tebar MCP" && q.Get("tab") == "done" {
			_, _ = w.Write([]byte(`{"contacts":[{"conversation_id":"room-tebar","name":"Tebar MCP distribution","project_id":"proj_1","workflow_status":"done","search_snippet":"Selesaikan integrasi Tebar MCP","search_message_id":"msg-old-1","resolved":true,"done_tasks":1,"task_count":1,"related_tasks":[{"id":"task-tebar","title":"Integrasikan Tebar MCP","status":"done","source_room_id":"room-tebar","project_id":"proj_1"}]}],"total":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"contacts":[],"total":0}`))
	}))
	defer srv.Close()

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID: "owner_1", RoomID: "room-current", RequestID: "req_1",
		APIURL: srv.URL, AuthToken: "scoped-chat-token", ObservedAt: time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"query":"Tebar MCP","status":"done","limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"query":"tidak ada hasil","status":"done","limit":10}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}
	if len(forwarded) != 2 || forwarded[0] != "Tebar MCP|done|list" || forwarded[1] != "tidak ada hasil|done|list" {
		t.Fatalf("query/status were not forwarded to the contacts endpoint: %v", forwarded)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got: %s", out.String())
	}
	for _, want := range []string{"room-tebar", "Tebar MCP distribution", "workflow_status", "done", "Selesaikan integrasi Tebar MCP", "msg-old-1", "task-tebar", "Integrasikan Tebar MCP"} {
		if strings.Contains(lines[0], `"isError":true`) || !strings.Contains(lines[0], want) {
			t.Fatalf("search response missing %q (no room ID was supplied): %s", want, lines[0])
		}
	}
	// A no-match search is an honest empty result, not an error or a room-ID request.
	if strings.Contains(lines[1], `"isError":true`) || !strings.Contains(lines[1], `conversations\": []`) {
		t.Fatalf("expected honest empty search result, got: %s", lines[1])
	}
}

func TestInboxChatMCP_RejectsExpiredOrInvalidSessionAndCrossWorkspaceEscape(t *testing.T) {
	dir := t.TempDir()
	expiredPath := filepath.Join(dir, "expired.json")
	rawExpired, _ := json.Marshal(InboxChatSession{
		OwnerID:    "owner_1",
		RoomID:     "room_1",
		RequestID:  "req_1",
		APIURL:     "http://127.0.0.1:1",
		AuthToken:  "tok_1",
		ObservedAt: time.Now().Add(-30 * time.Minute),
	})
	_ = os.WriteFile(expiredPath, rawExpired, 0600)

	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(expiredPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, &errOut); code == 0 {
		t.Fatal("expected expired session to be rejected")
	}

	workspace := filepath.Join(dir, "ws-a")
	otherWorkspace := filepath.Join(dir, "ws-b")
	_ = os.MkdirAll(workspace, 0700)
	_ = os.MkdirAll(otherWorkspace, 0700)

	validPath := filepath.Join(dir, "valid.json")
	rawValid, _ := json.Marshal(InboxChatSession{
		OwnerID:    "owner_1",
		RoomID:     "room_1",
		RequestID:  "req_1",
		Workspace:  workspace,
		APIURL:     "http://127.0.0.1:1",
		AuthToken:  "tok_1",
		ObservedAt: time.Now().UTC(),
	})
	_ = os.WriteFile(validPath, rawValid, 0600)

	out.Reset()
	errOut.Reset()
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inspect_git_status","arguments":{"path":"` + otherWorkspace + `"}}}` + "\n"
	if code := RunInboxChatMCP(validPath, strings.NewReader(req), &out, &errOut); code != 0 {
		t.Fatalf("unexpected exit code %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"isError":true`) || !strings.Contains(out.String(), "outside the authorized workspace") {
		t.Fatalf("expected cross-workspace escape rejection, got: %s", out.String())
	}
}

func TestInboxChatMCP_CrossRoomFilteringPaginationAndTaskBreakdown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/chat/contacts":
			_, _ = w.Write([]byte(`{"contacts":[
				{"conversation_id":"room-1","name":"Room Cloke 1","project_id":"proj_cloke","type":"agent","task_count":3,"done_tasks":2,"failed_tasks":1,"active_tasks":0,"message_count":8,"has_messages":true},
				{"conversation_id":"room-2","name":"Room Cuan 1","project_id":"proj_cuan","type":"agent","task_count":2,"done_tasks":1,"failed_tasks":0,"active_tasks":1,"message_count":5,"has_messages":true},
				{"conversation_id":"room-3","name":"Room Cloke 2","project_id":"proj_cloke","type":"customer","task_count":1,"done_tasks":0,"failed_tasks":1,"active_tasks":0,"message_count":4,"has_messages":true}
			]}`))
		case "/api/v1/chat/conversations/room-1/messages":
			_, _ = w.Write([]byte(`{
				"room_id":"room-1",
				"messages":[{"id":"m1","room_id":"room-1","author_type":"user","author_name":"Owner","content":"Cek deploy"}],
				"requests":[{"request_id":"req-1","state":"failed","safe_error":"tool permission denied"}],
				"tasks":[{"id":"task-1","project_id":"proj_cloke","source_room_id":"room-1","title":"Fix deploy","status":"done"}],
				"task_count":3,"done_tasks":2,"failed_tasks":1,"active_tasks":0,"has_more":true
			}`))
		case "/api/v1/tasks":
			_, _ = w.Write([]byte(`{"tasks":[
				{"id":"task-1","project_id":"proj_cloke","source_room_id":"room-1","title":"Fix deploy","status":"done","priority":"high"},
				{"id":"task-2","project_id":"proj_cuan","source_room_id":"room-2","title":"Add MCP tool","status":"doing","priority":"normal"}
			],"total_count":2,"has_more":false}`))
		case "/api/v1/tasks/task-1":
			_, _ = w.Write([]byte(`{"id":"task-1","project_id":"proj_cloke","source_room_id":"room-1","title":"Fix deploy","status":"done","priority":"high"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID:    "owner_1",
		RoomID:     "room-1",
		RequestID:  "req_1",
		APIURL:     srv.URL,
		AuthToken:  "scoped-chat-token",
		ObservedAt: time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"project_id":"proj_cloke","limit":1,"offset":0}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"project_id":"proj_cloke","limit":1,"offset":1}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_inbox_messages","arguments":{"room_id":"room-1","limit":10}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_tasks","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_task","arguments":{"task_id":"task-1"}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}

	parseToolPayload := func(line string) map[string]any {
		t.Helper()
		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("unmarshal rpc: %v (%s)", err, line)
		}
		resMap := resp.Result.(map[string]any)
		if resMap["isError"] == true {
			t.Fatalf("unexpected tool error: %s", line)
		}
		text := resMap["content"].([]any)[0].(map[string]any)["text"].(string)
		var payload map[string]any
		if err := json.Unmarshal([]byte(text), &payload); err != nil {
			t.Fatalf("unmarshal payload: %v (%s)", err, text)
		}
		return payload
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 responses, got %d: %s", len(lines), out.String())
	}

	// 1. Filtered & paginated conversations page 1
	p1 := parseToolPayload(lines[0])
	if int(p1["total_count"].(float64)) != 2 || p1["has_more"] != true || int(p1["next_offset"].(float64)) != 1 {
		t.Fatalf("expected total_count=2 has_more=true next_offset=1, got %+v", p1)
	}
	conv1 := p1["conversations"].([]any)[0].(map[string]any)
	if conv1["id"] != "room-1" || conv1["project_id"] != "proj_cloke" || int(conv1["done_tasks"].(float64)) != 2 || int(conv1["failed_tasks"].(float64)) != 1 {
		t.Fatalf("missing project/task breakdown in conversation 1: %+v", conv1)
	}

	// 2. Page 2 of filtered conversations
	p2 := parseToolPayload(lines[1])
	if p2["has_more"] != false || len(p2["conversations"].([]any)) != 1 {
		t.Fatalf("expected 1 conversation with has_more=false on page 2, got %+v", p2)
	}
	conv2 := p2["conversations"].([]any)[0].(map[string]any)
	if conv2["id"] != "room-3" {
		t.Fatalf("expected room-3 on page 2, got %+v", conv2)
	}

	// 3. get_inbox_messages preserves linked tasks, status breakdown, requests, has_more
	msgPayload := parseToolPayload(lines[2])
	if int(msgPayload["done_tasks"].(float64)) != 2 || int(msgPayload["failed_tasks"].(float64)) != 1 || msgPayload["has_more"] != true {
		t.Fatalf("get_inbox_messages dropped breakdown/has_more: %+v", msgPayload)
	}
	tasksField, ok := msgPayload["tasks"].([]any)
	if !ok || len(tasksField) != 1 || tasksField[0].(map[string]any)["id"] != "task-1" {
		t.Fatalf("get_inbox_messages dropped linked tasks: %+v", msgPayload)
	}

	// 4 & 5. Compact list_tasks & get_task preserve source_room_id
	listPayload := parseToolPayload(lines[3])
	firstTask := listPayload["tasks"].([]any)[0].(map[string]any)
	if firstTask["source_room_id"] != "room-1" {
		t.Fatalf("compact list_tasks missing source_room_id: %+v", firstTask)
	}
	getPayload := parseToolPayload(lines[4])
	if getPayload["source_room_id"] != "room-1" {
		t.Fatalf("compact get_task missing source_room_id: %+v", getPayload)
	}
}

func TestInboxChatMCP_IsolationRejectsBoundTaskSessionAndPublicWeb(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	// 1. Public-web & CRM MCP modes reject Inbox/task tools.
	for _, toolName := range []string{"list_inbox_conversations", "get_inbox_messages", "list_tasks", "get_task"} {
		req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + toolName + `","arguments":{"room_id":"r","task_id":"t"}}}` + "\n"
		var pubOut, pubErr bytes.Buffer
		if code := RunPublicWebMCP(strings.NewReader(req), &pubOut, &pubErr); code != 0 {
			t.Fatalf("RunPublicWebMCP failed: %s", pubErr.String())
		}
		if !strings.Contains(pubOut.String(), `"code":-32601`) {
			t.Fatalf("expected -32601 in public-web mode for %s, got: %s", toolName, pubOut.String())
		}
	}

	// 2. Bound task session cannot read Owner Inbox rooms or the host DB, and
	// its task reads are scoped to its own project by the server.
	ownerRequests := 0
	ownerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ownerRequests++
		http.Error(w, "unexpected owner access", http.StatusForbidden)
	}))
	defer ownerSrv.Close()

	dbConnects := 0
	forbiddenDB := sql.OpenDB(forbiddenOwnerConnector{&dbConnects})
	defer forbiddenDB.Close()

	oldClient, oldDB, oldDisabled := globalCuanClient, platformDB, platformDBDisabled
	globalCuanClient = &CuanClient{BaseURL: ownerSrv.URL, AuthToken: "ambient-owner", HTTPClient: ownerSrv.Client()}
	platformDB = forbiddenDB
	platformDBDisabled = false
	t.Cleanup(func() {
		globalCuanClient = oldClient
		platformDB = oldDB
		platformDBDisabled = oldDisabled
	})

	taskSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bound-task-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/task-agent/task-ext-1":
			_, _ = w.Write([]byte(`{"id":"task-ext-1","title":"External Project Task","status":"doing"}`))
		case "/api/v1/task-agent/task-ext-1/chat/conversations":
			_, _ = w.Write([]byte(`{"contacts":[{"conversation_id":"iso-room-1","name":"QA Room","created_by_task_id":"task-ext-1"}]}`))
		case "/api/v1/task-agent/task-ext-1/chat/conversations/owner-room-secret/messages":
			http.Error(w, `{"error":"bound task sessions can only access isolated test rooms they created; access to Owner rooms is denied"}`, http.StatusForbidden)
		case "/api/v1/task-agent/task-ext-1/reads/tasks":
			_, _ = w.Write([]byte(`{"tasks":[{"id":"task-ext-1","title":"External Project Task","status":"doing"}],"total":1,"scope":"bound_project"}`))
		case "/api/v1/task-agent/task-ext-1/reads/tasks/foreign-owner-task":
			http.Error(w, `{"error":"A bound task session can only read tasks in its own project"}`, http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer taskSrv.Close()

	capJSON, _ := json.Marshal(taskcli.Capability{
		API:       taskSrv.URL + "/api/v1/task-agent/task-ext-1",
		Token:     "bound-task-token",
		TaskID:    "task-ext-1",
		AttemptID: "att-1",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))

	// Owner room message read is rejected with 403
	var out, errOut bytes.Buffer
	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_inbox_messages","arguments":{"room_id":"owner-room-secret"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tasks","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_task","arguments":{"task_id":"foreign-owner-task"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_task","arguments":{"task_id":"task-ext-1"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"query":"QA Room","status":"discussion"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"query":"owner-room-secret","status":"all"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/list"}`,
	}, "\n") + "\n"
	if code := RunMCP(strings.NewReader(reqs), &out, &errOut); code != 0 {
		t.Fatalf("RunMCP failed (%d): %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("expected 8 lines, got %d: %s", len(lines), out.String())
	}
	// list_inbox_conversations only returns isolated test room
	if strings.Contains(lines[0], `"isError":true`) || !strings.Contains(lines[0], "iso-room-1") {
		t.Fatalf("expected isolated room list, got: %s", lines[0])
	}
	// get_inbox_messages on Owner room returns 403
	if !strings.Contains(lines[1], `"isError":true`) || !strings.Contains(lines[1], "403") {
		t.Fatalf("expected 403 rejecting Owner room in bound task session, got: %s", lines[1])
	}
	if strings.Contains(lines[7], `"name":"read_inbox_attachment"`) {
		t.Fatal("bound task sessions must not be offered the Owner Inbox attachment reader")
	}
	// list_tasks in a bound task session reads the scoped capability
	// endpoint (bound project only) instead of an Owner-wide listing.
	if strings.Contains(lines[2], `"isError":true`) || !strings.Contains(lines[2], "task-ext-1") {
		t.Fatalf("expected scoped list_tasks success in bound task session, got: %s", lines[2])
	}
	// get_task on a foreign (cross-project) task is rejected by the scoped
	// endpoint with 403.
	if !strings.Contains(lines[3], `"isError":true`) || !strings.Contains(lines[3], "403") || !strings.Contains(lines[3], "bound task session") {
		t.Fatalf("expected foreign get_task rejected by scoped read, got: %s", lines[3])
	}
	// get_task on own bound task delegates to get_current_task capability
	if strings.Contains(lines[4], `"isError":true`) || !strings.Contains(lines[4], "task-ext-1") {
		t.Fatalf("expected own bound get_task to succeed via task capability, got: %s", lines[4])
	}
	// Search inside a bound task session only filters its isolated rooms.
	if strings.Contains(lines[5], `"isError":true`) || !strings.Contains(lines[5], "iso-room-1") || !strings.Contains(lines[5], "discussion") {
		t.Fatalf("expected isolated-room search hit with workflow status, got: %s", lines[5])
	}
	if strings.Contains(lines[6], `"isError":true`) || strings.Contains(lines[6], "iso-room-1") || !strings.Contains(lines[6], `conversations\": []`) {
		t.Fatalf("expected honest empty isolated search for an Owner-room query, got: %s", lines[6])
	}
	if ownerRequests != 0 || dbConnects != 0 {
		t.Fatalf("bound task session leaked to Owner API (%d) or host DB (%d)", ownerRequests, dbConnects)
	}
}

func TestInboxChatMCP_ProjectNameFilterPreservesServerMatchedRooms(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v1/chat/contacts" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("project_id") {
		case "cloke", "proj_cloke":
			_, _ = w.Write([]byte(`{
				"filtered_project_id": "proj_cloke",
				"contacts": [
					{"conversation_id":"room-cloke","name":"Cloke Room","project_id":"proj_cloke","type":"agent","task_count":3,"done_tasks":2,"failed_tasks":1,"active_tasks":0,"message_count":8,"has_messages":true}
				]
			}`))
		default:
			_, _ = w.Write([]byte(`{"contacts":[]}`))
		}
	}))
	defer srv.Close()

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID:    "owner_1",
		RoomID:     "room-cloke",
		RequestID:  "req_1",
		APIURL:     srv.URL,
		AuthToken:  "scoped-chat-token",
		ObservedAt: time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"project_id":"cloke","limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_inbox_conversations","arguments":{"project_id":"proj_cloke","limit":10}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %s", len(lines), out.String())
	}
	for i, line := range lines {
		if strings.Contains(line, `"isError":true`) || !strings.Contains(line, "room-cloke") || !strings.Contains(line, "proj_cloke") {
			t.Fatalf("response %d failed to preserve server-matched room: %s", i+1, line)
		}
	}
}

func TestInboxChatMCP_ExposesRemoteConnectorIdentityAndExecutesBothQualifiedAndRaw(t *testing.T) {
	var called []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-chat-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/remote-tools":
			if got := r.URL.Query().Get("agent_id"); got != "agent_cuan" {
				t.Fatalf("expected agent_id=agent_cuan, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"tools": []mcp.ToolDefinition{
					{
						Name:        "tebar__list_accounts",
						Description: "[Tebar (tebar-http) · remote tool: list_accounts] List connected social accounts",
						InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
						AppID:       "tebar-http",
						AppName:     "Tebar",
						RemoteName:  "list_accounts",
					},
					{
						Name:        "tebar__create_post",
						Description: "[Tebar (tebar-http) · remote tool: create_post] Publish a post",
						InputSchema: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
						AppID:       "tebar-http",
						AppName:     "Tebar",
						RemoteName:  "create_post",
					},
					{
						Name:        "list_apps",
						Description: "List apps in remote connector",
						AppID:       "tebar-http",
						AppName:     "Tebar",
						RemoteName:  "list_apps",
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-tools/call":
			var req struct {
				Name      string         `json:"name"`
				AgentID   string         `json:"agent_id"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			called = append(called, req.AgentID+":"+req.Name)
			_ = json.NewEncoder(w).Encode(mcp.ToolCallResponse{
				Content: []mcp.ToolContent{{Type: "text", Text: "ok:" + req.Name}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(InboxChatSession{
		OwnerID:   "owner_1",
		AgentID:   "agent_cuan",
		RoomID:    "room_1",
		RequestID: "req_1",
		RemoteConnectors: []InboxChatRemoteConnector{
			{
				AppID:   "tebar-http",
				AppName: "Tebar",
				SkillID: "skill_tebar-http",
				Tools:   []string{"tebar__list_accounts", "tebar__create_post"},
			},
		},
		APIURL:     srv.URL,
		AuthToken:  "scoped-chat-token",
		ObservedAt: time.Now().UTC(),
	})
	if err := os.WriteFile(sessionPath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"tebar__create_post","arguments":{"text":"hello"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_post","arguments":{"text":"hello-raw"}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunInboxChatMCP(sessionPath, strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("RunInboxChatMCP failed (%d): %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses, got %d: %s", len(lines), out.String())
	}

	for _, expected := range []string{`"instructions"`, "tebar__create_post", "tebar-http", "Owner-authenticated Inbox chat session", "cuan-owner-inbox", "mcp__cuan-owner-inbox__get_task", "mcp__cuan-owner-inbox__get_inbox_messages", "mcp__cuan-owner-inbox__send_inbox_message"} {
		if !strings.Contains(lines[0], expected) {
			t.Fatalf("expected initialize instructions to advertise connector and Owner tool availability (%q), got: %s", expected, lines[0])
		}
	}

	var listResp struct {
		Result struct {
			Tools []mcpToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("invalid tools/list JSON: %v", err)
	}
	found := map[string]mcpToolDefinition{}
	for _, tool := range listResp.Result.Tools {
		found[tool.Name] = tool
	}
	for _, expected := range []string{"list_inbox_conversations", "get_inbox_messages", "send_inbox_message", "get_task", "tebar__list_accounts", "tebar__create_post", "tebar__list_apps"} {
		tool, ok := found[expected]
		if !ok {
			t.Fatalf("missing expected remote tool %q in tools/list", expected)
		}
		if strings.HasPrefix(expected, "tebar__") {
			if !strings.Contains(tool.Description, "[Tebar (tebar-http)") {
				t.Fatalf("expected connector attribution in %q description, got: %q", expected, tool.Description)
			}
			if typ, _ := tool.InputSchema["type"].(string); typ != "object" {
				t.Fatalf("expected object schema for %q, got: %+v", expected, tool.InputSchema)
			}
		}
	}

	if !strings.Contains(lines[2], "ok:tebar__create_post") || !strings.Contains(lines[3], "ok:create_post") {
		t.Fatalf("expected both qualified and raw tool calls to succeed, got:\n%s\n%s", lines[2], lines[3])
	}
	if len(called) != 2 || called[0] != "agent_cuan:tebar__create_post" || called[1] != "agent_cuan:create_post" {
		t.Fatalf("unexpected remote calls: %+v", called)
	}
}
