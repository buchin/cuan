package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCuanClientDeleteProjectCallsGetThenDelete(t *testing.T) {
	var calls []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/larik":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{{"id": "proj_123", "name": "larik"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/proj_123":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "proj_123", "name": "larik"})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/projects/proj_123":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	res, err := client.DeleteProject(context.Background(), "larik")
	if err != nil {
		t.Fatal(err)
	}
	if res["id"] != "proj_123" || res["status"] != "deleted" {
		t.Fatalf("unexpected delete result: %#v", res)
	}
	want := []string{
		"GET /api/v1/projects/larik",
		"GET /api/v1/projects",
		"GET /api/v1/projects/proj_123",
		"DELETE /api/v1/projects/proj_123",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v want %v", calls, want)
	}
}

func TestCuanClientDeleteProjectStopsOnUnresolvedName(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			t.Errorf("must not send DELETE for ambiguous/missing project: %s", r.URL.Path)
		}
		if r.URL.Path == "/api/v1/projects/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/api/v1/projects" {
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{}})
			return
		}
		http.NotFound(w, r)
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	_, err := client.DeleteProject(context.Background(), "missing")
	if err == nil || !strings.Contains(err.Error(), "project_not_found") {
		t.Fatalf("expected project_not_found error, got %v", err)
	}
}

func TestProjectCLIDeleteOutputsJSON(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/proj_123":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "proj_123", "name": "demo"})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/projects/proj_123":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "proj_123", "deleted": true})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errOut bytes.Buffer
	code := RunProjectCLI([]string{"delete", "proj_123"}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	if parsed["id"] != "proj_123" || parsed["deleted"] != true {
		t.Fatalf("unexpected output: %#v", parsed)
	}

	out.Reset()
	errOut.Reset()
	if code := RunProjectCLI([]string{"delete"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("expected exit 2 for missing id, got %d", code)
	}
}

func TestMCPDeleteProjectValidationAndCatalog(t *testing.T) {
	found := false
	for _, tool := range nativeMCPTools {
		if tool.Name == "delete_project" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("delete_project missing from nativeMCPTools")
	}

	if _, err := DeleteProject(context.Background(), "   "); err == nil {
		t.Fatal("expected error for empty project_id")
	}

	previous := globalCuanClient
	globalCuanClient = &CuanClient{}
	t.Cleanup(func() { globalCuanClient = previous })
	if _, err := DeleteProject(context.Background(), "proj_123"); err == nil {
		t.Fatal("expected error when client is unconfigured")
	}
}
