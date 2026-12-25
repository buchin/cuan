package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetSystemLogsViaCuanClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system/logs" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("service") != "cuan-runner" || r.URL.Query().Get("lines") != "25" || r.URL.Query().Get("filter") != "att_123" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"source":     "journalctl",
			"service":    "cuan-runner",
			"line_count": 1,
			"lines":      []string{"runner-01 started att_123"},
		})
	}))
	defer srv.Close()

	client := &CuanClient{BaseURL: srv.URL, AuthToken: "test-token", HTTPClient: srv.Client()}
	got, err := client.GetSystemLogs(context.Background(), 25, "cuan-runner", "att_123")
	if err != nil {
		t.Fatalf("GetSystemLogs failed: %v", err)
	}
	if got["source"] != "journalctl" {
		t.Fatalf("expected source=journalctl, got %#v", got["source"])
	}
}
