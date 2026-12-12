package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestProjectTerminalPushBindsProjectAndPreservesBranchConsent(t *testing.T) {
	previousClient, previousConfig := globalCuanClient, cachedCuanConfig
	t.Cleanup(func() { globalCuanClient, cachedCuanConfig = previousClient, previousConfig })
	hits := make(chan struct {
		Branch         string `json:"branch"`
		AllowDefault   bool   `json:"allow_default"`
		TerminalCommit string `json:"terminal_commit"`
	}, 2)
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"init"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "commit", "--allow-empty", "-m", "Fixture"}} {
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %v %s", err, output)
		}
	}
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/projects/project-a/repo/push" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.NotFound(w, r)
			return
		}
		var input struct {
			Branch         string `json:"branch"`
			AllowDefault   bool   `json:"allow_default"`
			TerminalCommit string `json:"terminal_commit"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			w.WriteHeader(400)
			return
		}
		hits <- input
		w.Write([]byte(`{"pushed":true,"branch":"dev"}`))
	}))
	defer server.Close()
	SetCuanClientConfig(server.URL, "fixture")
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "")
	args := map[string]any{"branch": "dev", "allow_default": true, "project_id": "unrelated"}
	if _, err := pushProjectTerminalBranch(context.Background(), args); err == nil {
		t.Fatal("push succeeded outside a project terminal")
	}
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	if _, err := pushProjectTerminalBranch(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if input := <-hits; input.Branch != "dev" || !input.AllowDefault || input.TerminalCommit != strings.TrimSpace(string(head)) {
		t.Fatal(input)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	if _, err := pushProjectTerminalBranch(context.Background(), args); err == nil {
		t.Fatal("bound task obtained Owner push")
	}
}
