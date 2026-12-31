package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleProjectGenerateSSHKey(t *testing.T) {
	s, ownerToken := setupTestChatServer(t)

	// Unauthenticated request must be rejected.
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/default/ssh-keys/generate", bytes.NewBufferString(`{"name":"VPS_DOJO_SSH_KEY"}`))
	unauthW := httptest.NewRecorder()
	s.Router().ServeHTTP(unauthW, unauthReq)
	if unauthW.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d", unauthW.Code)
	}

	// Invalid name must be rejected.
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects/default/ssh-keys/generate", bytes.NewBufferString(`{"name":"bad-name!"}`))
	badReq.Header.Set("Authorization", "Bearer "+ownerToken)
	badW := httptest.NewRecorder()
	s.Router().ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid key name, got %d: %s", badW.Code, badW.Body.String())
	}

	// Valid shared key generation returns only public key and never leaks private key.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/default/ssh-keys/generate", bytes.NewBufferString(`{"name":"VPS_PRIMARY_SSH_KEY","scope":"shared"}`))
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "PRIVATE KEY") {
		t.Fatalf("response must never contain private key bytes, got: %s", body)
	}
	var resp struct {
		Name       string `json:"name"`
		ResourceID string `json:"resource_id"`
		Scope      string `json:"scope"`
		PublicKey  string `json:"public_key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if resp.Name != "VPS_PRIMARY_SSH_KEY" || resp.ResourceID != "secret:VPS_PRIMARY_SSH_KEY" || resp.Scope != "shared" {
		t.Fatalf("unexpected response metadata: %+v", resp)
	}
	if !strings.HasPrefix(resp.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("expected OpenSSH ed25519 public key, got: %q", resp.PublicKey)
	}

	// Global endpoint (no project ID) also works and defaults to shared scope.
	globalReq := httptest.NewRequest(http.MethodPost, "/api/v1/ssh-keys/generate", bytes.NewBufferString(`{"name":"VPS_GLOBAL_SSH_KEY"}`))
	globalReq.Header.Set("Authorization", "Bearer "+ownerToken)
	globalW := httptest.NewRecorder()
	s.Router().ServeHTTP(globalW, globalReq)
	if globalW.Code != http.StatusOK || strings.Contains(globalW.Body.String(), "PRIVATE KEY") {
		t.Fatalf("expected 200 without private key leak on global route, got %d: %s", globalW.Code, globalW.Body.String())
	}
}
