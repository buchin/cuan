package diagnostics

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRunTaskForwardsReviewedRevision(t *testing.T) {
	const revision = "Continue within the approved task scope using the current review findings."
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/tasks/reviewed-task/run-agent" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatalf("unexpected run-task request: %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			AgentID  string `json:"agent_id"`
			Revision string `json:"revision"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.AgentID != "agent_cuan" || payload.Revision != revision {
			t.Fatalf("run-task scope lost: agent=%q revision=%q", payload.AgentID, payload.Revision)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"attempt_id":"attempt-1","status":"queued"}`))
	}))
	defer api.Close()

	oldClient, oldDB := globalCuanClient, platformDB
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	platformDB = &sql.DB{} // Must not fall back to ambient state.
	defer func() { globalCuanClient = oldClient; platformDB = oldDB }()

	result, err := RunTask(context.Background(), "reviewed-task", "agent_cuan", revision)
	if err != nil || result.(map[string]any)["attempt_id"] != "attempt-1" || calls != 1 {
		t.Fatalf("run reviewed task: result=%v calls=%d err=%v", result, calls, err)
	}
}
