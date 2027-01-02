package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/taskcli"
)

func TestRepoProjectsAndOpenCLI(t *testing.T) {
	previousClient, previousConfig := globalCuanClient, cachedCuanConfig
	t.Cleanup(func() {
		globalCuanClient, cachedCuanConfig = previousClient, previousConfig
	})
	// Bound task access must take precedence even when an ambient Owner client
	// has already been configured in this process.
	SetCuanClientConfig("http://owner-api.invalid", "owner-token")

	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cap-secret" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/task-agent/task-1/workspace/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"container_dir": "/opt/cuan/data/projects/task-workspaces/task-1",
				"projects": []map[string]any{
					{"id": "proj_dracin", "name": "dracin-api", "repo_url": "https://github.com/buchin/dracin-api", "clone_status": "synced", "opened_in_workspace": true, "workspace_path": "/opt/cuan/data/projects/task-workspaces/task-1/dracin-api"},
					{"id": "proj_termapi", "name": "termapi", "repo_url": "https://github.com/imdojo/termapi", "clone_status": "synced", "opened_in_workspace": false},
				},
			})
		case "/api/v1/task-agent/task-1/workspace/projects/termapi/open":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":        "termapi",
				"path":        "/opt/cuan/data/projects/task-workspaces/task-1/termapi",
				"branch_name": "task/task-1",
				"head_commit": "abcdef123456",
				"reused":      false,
			})
		case "/api/v1/task-agent/task-1/workspace/projects/termapi/push":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["publish"] != true {
				t.Errorf("expected publish=true, got %+v", req)
			}
			if _, hasPath := req["path"]; hasPath {
				seen = append(seen, "HAS_PATH="+req["path"].(string))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "termapi",
				"branch":     "main",
				"commit_sha": "abcdef123456",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	capPath := filepath.Join(t.TempDir(), "cap.json")
	capJSON, _ := json.Marshal(taskcli.Capability{
		API:       srv.URL + "/api/v1/task-agent/task-1",
		Token:     "cap-secret",
		TaskID:    "task-1",
		AttemptID: "att-1",
	})
	if err := os.WriteFile(capPath, capJSON, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capPath)

	var out, errOut bytes.Buffer
	if code := RunRepoCLI([]string{"projects"}, &out, &errOut); code != 0 {
		t.Fatalf("cuan repo projects failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "termapi (proj_termapi)") || !strings.Contains(out.String(), "opened ->") {
		t.Fatalf("unexpected projects output:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := RunRepoCLI([]string{"open", "termapi"}, &out, &errOut); code != 0 {
		t.Fatalf("cuan repo open termapi failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Opened termapi at ") || !strings.Contains(out.String(), "task/task-1") {
		t.Fatalf("unexpected open output:\n%s", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := RunRepoCLI([]string{"push", "--project", "termapi", "--allow-default"}, &out, &errOut); code != 0 {
		t.Fatalf("cuan repo push termapi failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Pushed termapi (main @ abcdef123456)") {
		t.Fatalf("unexpected push output:\n%s", out.String())
	}

	explicitDir := filepath.Join(t.TempDir(), "custom-termapi")
	out.Reset()
	errOut.Reset()
	if code := RunRepoCLI([]string{"push", "--project", "termapi", "--path", explicitDir, "--allow-default"}, &out, &errOut); code != 0 {
		t.Fatalf("cuan repo push with --path failed (%d): %s", code, errOut.String())
	}
	if len(seen) != 5 || seen[0] != "GET /api/v1/task-agent/task-1/workspace/projects" || seen[1] != "POST /api/v1/task-agent/task-1/workspace/projects/termapi/open" || seen[2] != "POST /api/v1/task-agent/task-1/workspace/projects/termapi/push" || seen[3] != "POST /api/v1/task-agent/task-1/workspace/projects/termapi/push" || seen[4] != "HAS_PATH="+explicitDir {
		t.Fatalf("unexpected requests: %v", seen)
	}
}
