package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCuanClientListRunnersAndInstaboxStatus(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runners":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "runner-01", "status": "busy"},
				{"id": "instabox", "status": "offline"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/settings/instabox/runner":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"configured": true,
				"state":      "suspended",
				"runner":     "offline",
				"can_wake":   true,
			})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	runners, err := client.ListRunners(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if runners["total"] != 2 {
		t.Fatalf("expected total=2, got %#v", runners)
	}

	ib, err := client.GetInstaboxStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ib["configured"] != true || ib["state"] != "suspended" || ib["can_wake"] != true {
		t.Fatalf("unexpected instabox status: %#v", ib)
	}
}

func TestMCPRunnerDiagnosticsCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range nativeMCPTools {
		seen[tool.Name] = true
	}
	for _, name := range []string{"list_runners", "get_instabox_status"} {
		if !seen[name] {
			t.Fatalf("%s missing from nativeMCPTools", name)
		}
	}
}
