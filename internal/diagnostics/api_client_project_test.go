package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestCuanClientGetProjectResolvesProjectName(t *testing.T) {
	var paths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/projects/dojo":
			http.NotFound(w, r)
		case "/api/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{{"id": "proj_dojo", "name": "Dojo", "repo_name": "dojo"}}})
		case "/api/v1/projects/proj_dojo":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "proj_dojo", "name": "Dojo", "repo_url": "https://github.com/example/dojo.git"})
		default:
			t.Errorf("unexpected API path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	project, err := client.GetProject(context.Background(), "dojo")
	if err != nil {
		t.Fatal(err)
	}
	if project["id"] != "proj_dojo" || project["name"] != "Dojo" {
		t.Fatalf("name lookup returned wrong project: %#v", project)
	}
	wantPaths := []string{"/api/v1/projects/dojo", "/api/v1/projects", "/api/v1/projects/proj_dojo"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("project lookup paths=%v want %v", paths, wantPaths)
	}
}

func TestCuanClientGetProjectRejectsAmbiguousName(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/projects/dojo" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/api/v1/projects" {
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{
				{"id": "proj_dojo_a", "name": "Dojo", "repo_name": "dojo-a"},
				{"id": "proj_dojo_b", "name": "DOJO", "repo_name": "dojo-b"},
			}})
			return
		}
		t.Errorf("ambiguous lookup must not fetch a project, got %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	project, err := client.GetProject(context.Background(), "dojo")
	if err != nil {
		t.Fatal(err)
	}
	if project["error"] != "project_name_ambiguous" {
		t.Fatalf("ambiguous project name was not reported: %#v", project)
	}
	ids, ok := project["project_ids"].([]string)
	if !ok || !reflect.DeepEqual(ids, []string{"proj_dojo_a", "proj_dojo_b"}) {
		t.Fatalf("ambiguous project candidates=%#v", project["project_ids"])
	}
}
