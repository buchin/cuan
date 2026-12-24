package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/auth"
)

func TestPersonalAccessTokenEndpoints(t *testing.T) {
	srv, _, call, _ := inboxFixture(t)
	router := srv.Router()

	// Unauthenticated request rejected
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/auth/tokens", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rr.Code)
	}

	// Create PAT using owner session
	rr = call(http.MethodPost, "/api/v1/auth/tokens", `{"name":"MCP Agent","expires_in_days":30}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create PAT failed: %d %s", rr.Code, rr.Body.String())
	}
	var created auth.CreatePersonalAccessTokenResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create PAT: %v", err)
	}
	if !strings.HasPrefix(created.Token, auth.PersonalAccessTokenPrefix) {
		t.Fatalf("expected cuan_pat_ prefix, got %q", created.Token)
	}

	// Use PAT to call /api/v1/auth/me
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with PAT on /api/v1/auth/me, got %d %s", rr.Code, rr.Body.String())
	}

	// List PATs using the PAT itself (never exposes plaintext token)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("list PAT failed: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), created.Token) {
		t.Fatalf("list response leaked plaintext token")
	}

	// Revoke PAT
	rr = call(http.MethodDelete, "/api/v1/auth/tokens/"+created.Item.ID, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke PAT failed: %d %s", rr.Code, rr.Body.String())
	}

	// Revoked PAT immediately rejected with 401
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with revoked PAT, got %d", rr.Code)
	}
}
