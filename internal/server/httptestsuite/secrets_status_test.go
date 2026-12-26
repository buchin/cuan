package httptestsuite

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSystemSecretsStatusRequiresOwnerAndNeverLeaksValues(t *testing.T) {
	srv, token := setupTestChatServer(t)

	// Unauthenticated request must be rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/secrets-status", nil)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 without auth, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Owner-authenticated request returns boolean-only health metadata without secret values.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/secrets-status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner, got %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"auth_secret_strong"`,
		`"runner_token_configured"`,
		`"runner_token_strong"`,
		`"runner_token_distinct"`,
		`"dojo_webhook_configured"`,
		`"production_ready"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing field %s in response: %s", want, body)
		}
	}
	if strings.Contains(body, "test-secret-key-32-chars-long!") {
		t.Fatalf("secret value leaked in secrets-status response: %s", body)
	}
}
