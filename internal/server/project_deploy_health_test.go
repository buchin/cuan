package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVerifyDeploymentHealth(t *testing.T) {
	const expected = "12a1ac6015f52ae524caacbb4511034480d91218"
	var healthzRequests, upRequests, redirectTargetRequests int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			healthzRequests++
			http.NotFound(w, r)
		case "/up":
			upRequests++
			_ = json.NewEncoder(w).Encode(map[string]string{"commit_sha": expected})
		case "/matching":
			_ = json.NewEncoder(w).Encode(map[string]string{"commit_sha": expected})
		case "/mismatch":
			_ = json.NewEncoder(w).Encode(map[string]string{"commit_sha": strings.Repeat("a", 40)})
		case "/invalid-sha":
			_ = json.NewEncoder(w).Encode(map[string]string{"commit_sha": strings.Repeat("g", 40)})
		case "/redirect":
			http.Redirect(w, r, "/redirect-target", http.StatusFound)
		case "/redirect-target":
			redirectTargetRequests++
			_ = json.NewEncoder(w).Encode(map[string]string{"commit_sha": expected})
		case "/oversized":
			_, _ = w.Write([]byte(strings.Repeat("x", (64<<10)+1)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	t.Run("empty endpoint", func(t *testing.T) {
		if _, err := verifyDeploymentHealth(context.Background(), "", false, expected); err == nil || !strings.Contains(err.Error(), "No project health endpoint") {
			t.Fatalf("expected empty endpoint error, got %v", err)
		}
	})
	t.Run("matching SHA", func(t *testing.T) {
		result, err := verifyDeploymentHealth(context.Background(), api.URL+"/matching", false, expected)
		if err != nil || !strings.Contains(result, "for commit "+expected) {
			t.Fatalf("expected matching SHA success, got %q, %v", result, err)
		}
	})
	t.Run("mismatched SHA", func(t *testing.T) {
		if _, err := verifyDeploymentHealth(context.Background(), api.URL+"/mismatch", false, expected); err == nil || !strings.Contains(err.Error(), "expected "+expected) {
			t.Fatalf("expected SHA mismatch error, got %v", err)
		}
	})
	t.Run("invalid SHA format", func(t *testing.T) {
		if _, err := verifyDeploymentHealth(context.Background(), api.URL+"/invalid-sha", false, expected); err == nil || !strings.Contains(err.Error(), "invalid commit_sha") {
			t.Fatalf("expected invalid SHA format error, got %v", err)
		}
	})
	t.Run("inferred healthz falls back to up", func(t *testing.T) {
		result, err := verifyDeploymentHealth(context.Background(), api.URL+"/healthz", true, expected)
		if err != nil || !strings.Contains(result, "for commit "+expected) {
			t.Fatalf("expected /up fallback success, got %q, %v", result, err)
		}
		if healthzRequests != 1 || upRequests != 1 {
			t.Fatalf("expected one /healthz and one /up request, got healthz=%d up=%d", healthzRequests, upRequests)
		}
	})
	t.Run("redirect is not followed", func(t *testing.T) {
		if _, err := verifyDeploymentHealth(context.Background(), api.URL+"/redirect", false, expected); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
			t.Fatalf("expected redirect response error, got %v", err)
		}
		if redirectTargetRequests != 0 {
			t.Fatalf("expected redirect target not to be requested, got %d requests", redirectTargetRequests)
		}
	})
	t.Run("body over 64 KiB is rejected", func(t *testing.T) {
		if _, err := verifyDeploymentHealth(context.Background(), api.URL+"/oversized", false, expected); err == nil || !strings.Contains(err.Error(), "exceeds 64 KiB") {
			t.Fatalf("expected oversized body error, got %v", err)
		}
	})
}
