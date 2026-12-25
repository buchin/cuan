package httptestsuite

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSystemLogsRequiresOwnerAndValidatesService(t *testing.T) {
	srv, token := setupTestChatServer(t)

	// Unauthenticated request must be rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs?service=cuan-runner&lines=20", nil)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 without auth, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Owner-authenticated request with invalid service must return 400.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/logs?service=sshd", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed service, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Owner-authenticated request with allowed service returns 200 JSON payload.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/logs?service=cuan-runner&lines=10", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner, got %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"source"`, `"service":"cuan-runner"`, `"lines"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in response: %s", want, body)
		}
	}
}
