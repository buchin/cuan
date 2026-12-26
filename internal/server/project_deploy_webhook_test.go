package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestComputeHmacHex(t *testing.T) {
	// Known HMAC-SHA256 test vector: key="key", message="The quick brown fox jumps over the lazy dog"
	key := []byte("key")
	msg := []byte("The quick brown fox jumps over the lazy dog")
	const want = "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"

	got1 := computeHmacHex(key, msg)
	got2 := computeHmacHex(key, msg)

	if got1 != want {
		t.Fatalf("computeHmacHex() = %q, want %q", got1, want)
	}
	if got1 != got2 {
		t.Fatalf("computeHmacHex() not deterministic: %q != %q", got1, got2)
	}
	if len(got1) != 64 {
		t.Fatalf("expected 64-char hex SHA-256 digest, got length %d", len(got1))
	}

	// Ensure changing key or message changes the digest
	if got := computeHmacHex([]byte("other-key"), msg); got == want {
		t.Fatal("computeHmacHex() did not change when key changed")
	}
	if got := computeHmacHex(key, []byte("different message")); got == want {
		t.Fatal("computeHmacHex() did not change when message changed")
	}
}

func TestHandleProjectDeployWebhook_RejectsInvalidSignature(t *testing.T) {
	s, projID := setupTestDeployServer(t)
	r := chi.NewRouter()
	r.Post("/api/v1/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)

	body := []byte(`{"ref":"refs/heads/main","after":"0123456789abcdef0123456789abcdef01234567"}`)

	cases := []struct {
		name  string
		url   string
		setup func(*http.Request)
	}{
		{
			name: "invalid X-Hub-Signature-256 hex",
			url:  "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {
				req.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
			},
		},
		{
			name: "X-Hub-Signature-256 computed with wrong secret",
			url:  "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {
				req.Header.Set("X-Hub-Signature-256", "sha256="+computeHmacHex([]byte("wrong-secret"), body))
			},
		},
		{
			name: "wrong X-Cuan-Deploy-Secret header",
			url:  "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {
				req.Header.Set("X-Cuan-Deploy-Secret", "wrong-secret")
			},
		},
		{
			name:  "wrong secret query parameter",
			url:   "/api/v1/projects/" + projID + "/webhooks/deploy?secret=wrong-secret",
			setup: func(req *http.Request) {},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.url, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			tc.setup(req)

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized, got %d: %s", rec.Code, rec.Body.String())
			}
			var errResp map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("failed to decode error response: %v (body=%q)", err, rec.Body.String())
			}
			if !strings.Contains(errResp["error"], "invalid webhook signature or secret") {
				t.Fatalf("unexpected error message: %q", errResp["error"])
			}
		})
	}
}

func TestHandleProjectDeployWebhook_RejectsEmptySecret(t *testing.T) {
	s, projID := setupTestDeployServer(t)
	r := chi.NewRouter()
	r.Post("/api/v1/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)

	body := []byte(`{"ref":"refs/heads/main","after":"0123456789abcdef0123456789abcdef01234567"}`)

	cases := []struct {
		name  string
		url   string
		setup func(*http.Request)
	}{
		{
			name:  "no signature or secret headers or query",
			url:   "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {},
		},
		{
			name: "empty X-Hub-Signature-256 header",
			url:  "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {
				req.Header.Set("X-Hub-Signature-256", "")
			},
		},
		{
			name: "empty X-Cuan-Deploy-Secret header",
			url:  "/api/v1/projects/" + projID + "/webhooks/deploy",
			setup: func(req *http.Request) {
				req.Header.Set("X-Cuan-Deploy-Secret", "")
			},
		},
		{
			name:  "empty secret query parameter",
			url:   "/api/v1/projects/" + projID + "/webhooks/deploy?secret=",
			setup: func(req *http.Request) {},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.url, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			tc.setup(req)

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized, got %d: %s", rec.Code, rec.Body.String())
			}
			var errResp map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("failed to decode error response: %v (body=%q)", err, rec.Body.String())
			}
			if !strings.Contains(errResp["error"], "invalid webhook signature or secret") {
				t.Fatalf("unexpected error message: %q", errResp["error"])
			}
		})
	}
}
