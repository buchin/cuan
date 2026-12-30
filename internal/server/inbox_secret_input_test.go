package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
)

func TestSplitInboxSecretInput(t *testing.T) {
	raw := "Silakan masukkan API key Tebar MCP.\n```cuan-secret\n{\"label\":\"API Key Tebar MCP\",\"placeholder\":\"Tempel API key...\",\"target\":\"mcp_connect\",\"params\":{\"url\":\"https://api.tebar.app/mcp\",\"name\":\"Tebar MCP\"}}\n```"

	// Non-agent author must be ignored
	cleanUser, secUser := splitInboxSecretInput("user", raw)
	if secUser != nil || cleanUser != raw {
		t.Fatalf("expected non-agent message to ignore cuan-secret")
	}

	clean, sec := splitInboxSecretInput("agent", raw)
	if sec == nil {
		t.Fatalf("expected parsed secret input")
	}
	if clean != "Silakan masukkan API key Tebar MCP." {
		t.Fatalf("unexpected clean text: %q", clean)
	}
	if sec.Label != "API Key Tebar MCP" || sec.Target != "mcp_connect" || sec.Params["url"] != "https://api.tebar.app/mcp" {
		t.Fatalf("unexpected secret input: %+v", sec)
	}

	// Missing url for mcp_connect must be rejected
	bad := "Masukkan key.\n```cuan-secret\n{\"label\":\"API Key\",\"target\":\"mcp_connect\"}\n```"
	if _, parsed := splitInboxSecretInput("agent", bad); parsed != nil {
		t.Fatalf("expected invalid mcp_connect without url to be rejected")
	}

	// Project environment targets must use portable names; malformed keys can
	// otherwise be interpreted as additional assignments during serialization.
	badProjectEnv := "Masukkan key.\n```cuan-secret\n{\"label\":\"VPS access\",\"target\":\"project_env\",\"params\":{\"project_id\":\"proj_test\",\"env_key\":\"SSH_PASS\\nINJECTED\"}}\n```"
	if _, parsed := splitInboxSecretInput("agent", badProjectEnv); parsed != nil {
		t.Fatalf("expected invalid project environment name to be rejected")
	}
}

func TestProjectEnvironmentSecretInputUsesSingleLineEnvironmentContract(t *testing.T) {
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	const projectID = "proj_environment_secret_test"
	if err := store.CreateProject(context.Background(), &project.Project{ID: projectID, Name: "Dojo", DefaultBranch: "main", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(store, nil, "test-auth-secret", t.TempDir())
	input := &InboxSecretInput{Target: "project_env", Params: map[string]string{"project_id": projectID, "env_key": "DOJO_VPS_TOKEN"}}

	if _, code, err := s.processInboxSecretTarget(context.Background(), "room", "message", input, "line-one\nINJECTED=value"); code != http.StatusBadRequest || err == nil {
		t.Fatalf("expected multiline project environment value to be rejected, code=%d err=%v", code, err)
	}

	const secret = "fixture-project-token-value"
	confirmation, code, err := s.processInboxSecretTarget(context.Background(), "room", "message", input, secret)
	if err != nil || code != http.StatusOK {
		t.Fatalf("valid single-line secret was rejected, code=%d err=%v", code, err)
	}
	if !strings.Contains(confirmation, "DOJO_VPS_TOKEN") {
		t.Fatalf("confirmation does not name the saved key: %q", confirmation)
	}
	saved, err := s.projectSvc.Get(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	got := project.ParseEnvironment(project.SettingsFromMetadata(saved.Metadata).Environment)
	if got["DOJO_VPS_TOKEN"] != secret || len(got) != 1 {
		t.Fatalf("project environment does not contain only the intended entry: %#v", got)
	}
}

func TestDecodeInboxCoordinatorResponseSecretInput(t *testing.T) {
	payload := map[string]any{
		"reply":       "Masukkan API key Anda di bawah ini.",
		"topic_title": "",
		"action": map[string]any{
			"kind": "secret_input",
			"payload": map[string]any{
				"label":       "OpenAI API Key",
				"placeholder": "sk-...",
				"target":      "brain_configure",
				"params": map[string]string{
					"provider": "openai",
				},
			},
		},
	}
	rawBytes, _ := json.Marshal(payload)
	out, err := decodeInboxCoordinatorResponse(string(rawBytes))
	if err != nil {
		t.Fatalf("decodeInboxCoordinatorResponse failed: %v", err)
	}
	clean, sec := splitInboxSecretInput("agent", out)
	if sec == nil || sec.Target != "brain_configure" || sec.Params["provider"] != "openai" {
		t.Fatalf("unexpected decoded secret_input: %+v", sec)
	}
	if clean != "Masukkan API key Anda di bawah ini." {
		t.Fatalf("unexpected reply: %q", clean)
	}
}

func TestHandleSubmitInboxSecret_MCPConnectAndNoPlaintextInChat(t *testing.T) {
	const testSecret = "sk-super-secret-tebar-998877"
	var seenAuth string
	mockMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		if seenAuth != "Bearer "+testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"Tebar","version":"1.0"}}}`))
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"send_wa","description":"Send WhatsApp","inputSchema":{"type":"object"}}]}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{}}`))
		}
	}))
	defer mockMCP.Close()

	srv, token := setupTestChatServer(t)
	srv.mcpRegistry = mcp.NewRegistry()
	srv.mcpRegistry.SetAllowPrivateRemoteMCP(true)
	repo := srv.projectStudioRepo

	roomID := db.GenerateUUID()
	msgID := db.GenerateUUID()
	_ = repo.CreateRoom(context.Background(), &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Tebar"})

	secretBlock, _ := json.Marshal(InboxSecretInput{
		Label:       "API Key Tebar MCP",
		Placeholder: "Masukkan API key...",
		Target:      "mcp_connect",
		Params: map[string]string{
			"url":  mockMCP.URL,
			"name": "Tebar MCP",
		},
	})
	_ = repo.CreateMessage(context.Background(), &db.ProjectMessage{
		ID:         msgID,
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan",
		Content:    "Masukkan API key Tebar MCP di bawah ini.\n```cuan-secret\n" + string(secretBlock) + "\n```",
		CreatedAt:  time.Now().UTC(),
	})

	bodyBytes, _ := json.Marshal(submitInboxSecretRequest{Value: testSecret})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+msgID+"/secret", bytes.NewReader(bodyBytes))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenAuth != "Bearer "+testSecret {
		t.Fatalf("expected mock MCP to receive Bearer secret, got %q", seenAuth)
	}

	// Verify raw secret is NEVER stored in any chat message
	msgs, err := repo.ListMessagesByRoomID(context.Background(), roomID)
	if err != nil {
		t.Fatalf("ListMessagesByRoomID failed: %v", err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, testSecret) {
			t.Fatalf("SECURITY VIOLATION: raw secret found in persisted chat message %s", m.ID)
		}
	}

	// Verify formatted DTO marks secret_input as submitted and strips fences
	dtos := srv.getFormattedMessages(context.Background(), roomID, "")
	if len(dtos) != 2 {
		t.Fatalf("expected 2 formatted messages, got %d", len(dtos))
	}
	if dtos[0].SecretInput == nil || !dtos[0].SecretInput.Submitted {
		t.Fatalf("expected first message to have secret_input.submitted=true, got %+v", dtos[0].SecretInput)
	}
	if strings.Contains(dtos[1].Content, "cuan-secret-receipt") {
		t.Fatalf("expected receipt fence stripped from confirmation message, got %q", dtos[1].Content)
	}

	// Verify idempotent re-submission
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+msgID+"/secret", bytes.NewReader(bodyBytes))
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "already_submitted") {
		t.Fatalf("expected idempotent already_submitted response, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func TestHandleSubmitInboxSecret_BrainAndVault(t *testing.T) {
	srv, token := setupTestChatServer(t)
	store := agent.NewAIProviderStore(filepath.Join(t.TempDir(), "providers.json"))
	srv.aiProviderStore = store
	repo := srv.projectStudioRepo

	roomID := db.GenerateUUID()
	vaultMsgID := db.GenerateUUID()
	brainMsgID := db.GenerateUUID()
	_ = repo.CreateRoom(context.Background(), &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Secrets"})

	_ = repo.CreateMessage(context.Background(), &db.ProjectMessage{
		ID:         vaultMsgID,
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan",
		Content:    "Masukkan password VPS.\n```cuan-secret\n{\"label\":\"Password VPS\",\"target\":\"vault\"}\n```",
		CreatedAt:  time.Now().UTC(),
	})
	_ = repo.CreateMessage(context.Background(), &db.ProjectMessage{
		ID:         brainMsgID,
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan",
		Content:    "Masukkan OpenAI API Key.\n```cuan-secret\n{\"label\":\"OpenAI Key\",\"target\":\"brain_configure\",\"params\":{\"provider\":\"openai\"}}\n```",
		CreatedAt:  time.Now().UTC(),
	})

	// 1. Vault target
	const vpsPass = "vps-root-pass-123!"
	body1, _ := json.Marshal(submitInboxSecretRequest{Value: vpsPass})
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+vaultMsgID+"/secret", bytes.NewReader(body1))
	req1.Header.Set("Authorization", "Bearer "+token)
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for vault, got %d: %s", rec1.Code, rec1.Body.String())
	}
	rawEnc, ok := srv.secretVault.Load(roomID + ":" + vaultMsgID)
	if !ok {
		t.Fatalf("expected encrypted secret stored in secretVault")
	}
	secret, secErr := srv.remoteMCPSecret()
	if secErr != nil {
		t.Fatalf("remoteMCPSecret failed: %v", secErr)
	}
	decrypted, err := crypto.DecryptStringAES256GCM(rawEnc.(string), secret)
	if err != nil || decrypted != vpsPass {
		t.Fatalf("expected decrypted secret %q, got %q (err=%v)", vpsPass, decrypted, err)
	}

	// 2. Brain configure target
	const openaiKey = "sk-openai-test-987654"
	body2, _ := json.Marshal(submitInboxSecretRequest{Value: openaiKey})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/chat/conversations/"+roomID+"/messages/"+brainMsgID+"/secret", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for brain_configure, got %d: %s", rec2.Code, rec2.Body.String())
	}
	storedKey, err := store.GetDecryptedAPIKey("openai")
	if err != nil || storedKey != openaiKey {
		t.Fatalf("expected stored openai key %q, got %q (err=%v)", openaiKey, storedKey, err)
	}

	// Verify neither secret appears in any chat message
	msgs, _ := repo.ListMessagesByRoomID(context.Background(), roomID)
	for _, m := range msgs {
		if strings.Contains(m.Content, vpsPass) || strings.Contains(m.Content, openaiKey) {
			t.Fatalf("SECURITY VIOLATION: raw secret found in chat message %s", m.ID)
		}
	}
}

func TestMultiFieldSecretInput_ProjectEnv(t *testing.T) {
	raw := "Masukkan akses VPS baru:\n```cuan-secret\n" +
		`{"label":"Akses VPS Baru","target":"project_env","params":{"project_id":"proj_vps"},"fields":[{"name":"NEW_VPS_IP","label":"IP VPS","secret":false},{"name":"NEW_VPS_USER","label":"Username","secret":false},{"name":"NEW_VPS_SSH_PASSWORD","label":"Password SSH","secret":true}]}` +
		"\n```"
	clean, sec := splitInboxSecretInput("agent", raw)
	if sec == nil || len(sec.Fields) != 3 {
		t.Fatalf("expected 3 fields, got %+v (clean=%q)", sec, clean)
	}
	if sec.Fields[0].isSecret() || sec.Fields[1].isSecret() || !sec.Fields[2].isSecret() {
		t.Fatalf("unexpected secret flags: %+v", sec.Fields)
	}

	// Reject duplicate field names
	dup := "```cuan-secret\n" +
		`{"label":"Dup","target":"vault","fields":[{"name":"A","label":"One"},{"name":"A","label":"Two"}]}` +
		"\n```"
	if _, parsed := splitInboxSecretInput("agent", dup); parsed != nil {
		t.Fatalf("expected duplicate field names rejected, got %+v", parsed)
	}

	// Reject invalid env key on project_env
	badKey := "```cuan-secret\n" +
		`{"label":"Bad","target":"project_env","params":{"project_id":"proj_vps"},"fields":[{"name":"BAD-KEY","label":"Bad"}]}` +
		"\n```"
	if _, parsed := splitInboxSecretInput("agent", badKey); parsed != nil {
		t.Fatalf("expected invalid env key rejected, got %+v", parsed)
	}

	// Atomic multi-field save via processInboxSecretFieldsTarget
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	const projectID = "proj_vps"
	if err := store.CreateProject(context.Background(), &project.Project{ID: projectID, Name: "Cuan", DefaultBranch: "dev", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(store, nil, "test-auth-secret", t.TempDir())
	confirmation, code, err := s.processInboxSecretFieldsTarget(context.Background(), "room", "msg", sec, map[string]string{
		"NEW_VPS_IP":           "203.0.113.10",
		"NEW_VPS_USER":         "ubuntu",
		"NEW_VPS_SSH_PASSWORD": "super-secret-password",
	})
	if err != nil || code != http.StatusOK {
		t.Fatalf("multi-field project_env save failed: code=%d err=%v", code, err)
	}
	if strings.Contains(confirmation, "super-secret-password") {
		t.Fatalf("SECURITY VIOLATION: password leaked in confirmation: %q", confirmation)
	}
	saved, err := s.projectSvc.Get(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	got := project.ParseEnvironment(project.SettingsFromMetadata(saved.Metadata).Environment)
	if got["NEW_VPS_IP"] != "203.0.113.10" || got["NEW_VPS_USER"] != "ubuntu" || got["NEW_VPS_SSH_PASSWORD"] != "super-secret-password" {
		t.Fatalf("unexpected saved env map: %#v", got)
	}
}
