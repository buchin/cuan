package diagnostics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCuanClientRefreshesOn401AndRetriesOnce(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	refreshCalls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			refreshCalls++
			var req struct {
				RefreshToken string `json:"refresh_token"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RefreshToken != "rt-old" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid or expired refresh token"}`))
				return
			}
			_, _ = w.Write([]byte(`{"token":"access-new","refresh_token":"rt-new"}`))
		case "/protected":
			if r.Header.Get("Authorization") != "Bearer access-new" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()

	client := &CuanClient{
		BaseURL:      api.URL,
		AuthToken:    "access-expired",
		RefreshToken: "rt-old",
		HTTPClient:   api.Client(),
	}
	resp, err := client.doRequest(context.Background(), http.MethodGet, "/protected", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d after refresh retry", resp.StatusCode)
	}
	_, _ = io.ReadAll(resp.Body)
	if refreshCalls != 1 {
		t.Fatalf("refresh calls=%d, want 1", refreshCalls)
	}
	if client.AuthToken != "access-new" || client.RefreshToken != "rt-new" {
		t.Fatalf("client tokens not rotated: auth=%q refresh=%q", client.AuthToken, client.RefreshToken)
	}

	// Second request uses the fresh token directly, no further refresh.
	resp2, err := client.doRequest(context.Background(), http.MethodGet, "/protected", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || refreshCalls != 1 {
		t.Fatalf("second request status=%d refreshCalls=%d", resp2.StatusCode, refreshCalls)
	}
}

func TestCuanClient401WithoutRefreshTokenStays401(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "expired", HTTPClient: api.Client()}
	resp, err := client.doRequest(context.Background(), http.MethodGet, "/anything", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status=%d, want untouched 401", resp.StatusCode)
	}
}
