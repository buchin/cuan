package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestCuanClientDeploymentConfigDistinguishesOmittedAndEmptyScript(t *testing.T) {
	payloads := make(chan map[string]any, 2)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/proj_dojo":
			_, _ = w.Write([]byte(`{"id":"proj_dojo"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/projects/proj_dojo/deployment-config":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			payloads <- payload
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "fixture", HTTPClient: api.Client()}
	disabled, empty := false, ""
	if _, err := client.UpdateProjectDeploymentConfig(context.Background(), "proj_dojo", &disabled, "", nil); err != nil {
		t.Fatal(err)
	}
	payload := <-payloads
	if _, present := payload["deploy_script"]; present || payload["auto_deploy"] != false {
		t.Fatalf("toggle request should omit deploy_script: %#v", payload)
	}
	if _, err := client.UpdateProjectDeploymentConfig(context.Background(), "proj_dojo", nil, "", &empty); err != nil {
		t.Fatal(err)
	}
	if payload := <-payloads; payload["deploy_script"] != "" {
		t.Fatalf("clear request should send an empty deploy_script: %#v", payload)
	}
}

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
