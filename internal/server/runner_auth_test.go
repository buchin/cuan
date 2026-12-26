package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
)

func TestRunnerAuthRejectsAuthSecretWhenDistinctRunnerTokenConfigured(t *testing.T) {
	authSecret := strings.Repeat("a", 32)
	runnerToken := strings.Repeat("r", 32)
	cfg := &config.Config{
		AppVersion:  "0.1.0",
		AuthSecret:  authSecret,
		RunnerToken: runnerToken,
	}
	s := NewServer(cfg, nil)

	handler := s.runnerAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Distinct runner token is accepted.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/heartbeat", nil)
	req.Header.Set("X-Runner-Token", runnerToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid runner token, got %d", rec.Code)
	}

	// AuthSecret must be rejected when a distinct runner token is configured.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/runner/heartbeat", nil)
	req.Header.Set("X-Runner-Token", authSecret)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting AuthSecret while distinct RunnerToken is configured, got %d", rec.Code)
	}

	// Bearer AuthSecret must also be rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/runner/heartbeat", nil)
	req.Header.Set("Authorization", "Bearer "+authSecret)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting Bearer AuthSecret while distinct RunnerToken is configured, got %d", rec.Code)
	}
}

func TestRunnerAuthAllowsSharedSecretDuringLegacyConfig(t *testing.T) {
	shared := strings.Repeat("s", 32)
	cfg := &config.Config{
		AppVersion:  "0.1.0",
		AuthSecret:  shared,
		RunnerToken: shared,
	}
	s := NewServer(cfg, nil)

	handler := s.runnerAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/heartbeat", nil)
	req.Header.Set("X-Runner-Token", shared)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with shared legacy secret, got %d", rec.Code)
	}
}
