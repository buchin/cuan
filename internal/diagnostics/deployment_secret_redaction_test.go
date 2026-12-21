package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListProjectDeploymentsOmitsWebhookSecret(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/projects/proj_a/deployments" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"deployments":    []map[string]any{{"id": "dep_1", "commit_sha": "abc123", "status": "success"}},
			"total":          1,
			"live_sha":       "abc123",
			"webhook_url":    "https://cuan.example/api/v1/projects/proj_a/webhooks/deploy",
			"webhook_secret": "private-signing-secret",
		})
	}))
	defer server.Close()

	client := &CuanClient{BaseURL: server.URL, HTTPClient: server.Client()}
	result, err := client.ListProjectDeployments(context.Background(), "proj_a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := result["webhook_secret"]; ok {
		t.Fatalf("deployment read leaked webhook secret: %+v", result)
	}
	if result["live_sha"] != "abc123" || result["webhook_url"] == nil {
		t.Fatalf("deployment read lost non-secret metadata: %+v", result)
	}
}
