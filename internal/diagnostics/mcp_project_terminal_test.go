package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
		TerminalScope  string `json:"terminal_scope"`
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
			TerminalScope  string `json:"terminal_scope"`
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
	args := map[string]any{"allow_default": true, "project_id": "unrelated"}
	if _, err := pushProjectTerminalBranch(context.Background(), args); err == nil {
		t.Fatal("push succeeded outside a project terminal")
	}
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	t.Setenv("CUAN_PROJECT_TERMINAL_SCOPE", "project-term-project-a--task-one")
	if _, err := pushProjectTerminalBranch(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if input := <-hits; input.Branch != "" || !input.AllowDefault || input.TerminalCommit != strings.TrimSpace(string(head)) || input.TerminalScope != "project-term-project-a--task-one" {
		t.Fatal(input)
	}
	args["branch"] = "release"
	if _, err := pushProjectTerminalBranch(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if input := <-hits; input.Branch != "release" || !input.AllowDefault {
		t.Fatal(input)
	}
	if required, _ := projectTerminalPushDefinition.InputSchema["required"].([]string); len(required) != 0 {
		t.Fatalf("branch should be optional for default-target pushes: %v", required)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	if _, err := pushProjectTerminalBranch(context.Background(), args); err == nil {
		t.Fatal("bound task obtained Owner push")
	}
}

func TestProjectTerminalCommitPreservesOtherStagedFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	run := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(path+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-b", "dev")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@example.invalid")
	write("deleted.txt")
	run("add", "deleted.txt")
	run("commit", "-m", "Base")
	base := run("rev-parse", "HEAD")
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	t.Setenv("CUAN_AUTH_TOKEN", "fixture")
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	branch := "verify/terminal"
	ctx := context.Background()
	if _, err := createProjectTerminalBranch(ctx, map[string]any{"branch": branch}); err != nil {
		t.Fatal(err)
	}
	write("other.txt")
	write("draft [1].txt")
	run("add", "other.txt")
	if err := os.Remove("deleted.txt"); err != nil {
		t.Fatal(err)
	}

	args := map[string]any{"branch": branch, "message": "Verify terminal", "files": []any{"draft [1].txt", "deleted.txt"}}
	if _, err := commitProjectTerminalFiles(ctx, args); err != nil {
		t.Fatal(err)
	}
	if got := run("diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); got != "deleted.txt\ndraft [1].txt" {
		t.Fatalf("unexpected files in commit %q", got)
	}
	if got := run("diff", "--cached", "--name-only"); got != "other.txt" {
		t.Fatalf("unexpected staged changes %q", got)
	}
	if got := run("rev-parse", "dev"); got != base {
		t.Fatalf("dev moved to %q", got)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	if _, err := createProjectTerminalBranch(ctx, map[string]any{"branch": "verify/blocked"}); err == nil {
		t.Fatal("task session obtained Owner branch creation")
	}
	if _, err := commitProjectTerminalFiles(ctx, args); err == nil {
		t.Fatal("task session obtained Owner commit")
	}
}

func TestProjectTerminalFetchBindsProjectAndRejectsStaleEvidence(t *testing.T) {
	previousClient, previousConfig := globalCuanClient, cachedCuanConfig
	t.Cleanup(func() { globalCuanClient, cachedCuanConfig = previousClient, previousConfig })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/projects/project-a/terminal/sync-upstream" || r.URL.Query().Get("mode") != "connected" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("branch") != "dev" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"GitHub is unavailable","commit_sha":"stale"}`))
			return
		}
		_, _ = w.Write([]byte(`{"branch":"dev","commit_sha":"fresh","ref":"refs/remotes/origin/dev"}`))
	}))
	defer server.Close()
	SetCuanClientConfig(server.URL, "fixture")
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	t.Setenv("CUAN_AUTH_TOKEN", "fixture")
	ctx := context.Background()
	if _, err := fetchProjectTerminalBranch(ctx, map[string]any{"project_id": "unrelated", "branch": "dev"}); err != nil {
		t.Fatal(err)
	}
	if result, err := fetchProjectTerminalBranch(ctx, map[string]any{"branch": "missing"}); err == nil || result != nil {
		t.Fatal("failed fetch returned stale evidence")
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	if _, err := fetchProjectTerminalBranch(ctx, nil); err == nil {
		t.Fatal("bound task obtained Owner fetch")
	}
}

func TestProjectTerminalBranchUsesFetchedCommitAndProtectsDirtyFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "fixture-project")
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	t.Setenv("CUAN_AUTH_TOKEN", "fixture")
	ctx := context.Background()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "dev")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "Old")
	old := run("rev-parse", "HEAD")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "Fetched")
	fetched := run("rev-parse", "HEAD")
	run("update-ref", "refs/remotes/origin/dev", fetched)
	run("switch", "-c", "old-work", old)

	wanted := map[string]any{"branch": "fresh-work", "base_branch": "dev", "base_commit": old}
	if _, err := createProjectTerminalBranch(ctx, wanted); err == nil {
		t.Fatal("accepted stale remote SHA")
	}
	wanted["base_commit"] = fetched
	if err := os.WriteFile("draft.txt", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := createProjectTerminalBranch(ctx, wanted); err == nil || run("rev-parse", "HEAD") != old {
		t.Fatal("moved a checkout with untracked work")
	}
	if data, err := os.ReadFile("draft.txt"); err != nil || string(data) != "keep" {
		t.Fatal("lost untracked work")
	}
	if err := os.Remove("draft.txt"); err != nil {
		t.Fatal(err)
	}
	result, err := createProjectTerminalBranch(ctx, wanted)
	if err != nil || run("rev-parse", "HEAD") != fetched || result.(map[string]any)["commit_sha"] != fetched {
		t.Fatalf("branch did not start at fetched SHA: %v %v", result, err)
	}
}

func TestProjectTerminalSendEmailBindsOwnProjectAndStaysOutOfBoundTasks(t *testing.T) {
	previousClient, previousConfig := globalCuanClient, cachedCuanConfig
	t.Cleanup(func() { globalCuanClient, cachedCuanConfig = previousClient, previousConfig })
	hits := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/projects/project-a/terminal/send-email" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.NotFound(w, r)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		hits <- payload
		w.Write([]byte(`{"status":"sent","resend_email_id":"re_msg_9","recipients":["user@example.com"]}`))
	}))
	defer server.Close()
	SetCuanClientConfig(server.URL, "fixture")
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project-a")
	t.Setenv("CUAN_AUTH_TOKEN", "fixture")
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	ctx := context.Background()
	args := map[string]any{"to": []any{"user@example.com"}, "subject": "Halo", "text": "Isi pesan", "project_id": "unrelated", "from": "evil@example.com"}

	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "0")
	if _, err := sendProjectTerminalEmail(ctx, args); err == nil {
		t.Fatal("email sent outside an authenticated project terminal")
	}
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	result, err := sendProjectTerminalEmail(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	payload := <-hits
	to, _ := payload["to"].([]any)
	if len(to) != 1 || to[0] != "user@example.com" || payload["subject"] != "Halo" || payload["text"] != "Isi pesan" {
		t.Fatalf("unexpected send payload: %v", payload)
	}
	if _, leaked := payload["from"]; leaked {
		t.Fatal("agent-supplied sender reached the capability endpoint")
	}
	if _, leaked := payload["project_id"]; leaked {
		t.Fatal("agent-supplied project reached the capability endpoint")
	}
	if result.(map[string]any)["resend_email_id"] != "re_msg_9" {
		t.Fatalf("unexpected send result: %v", result)
	}

	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/fixture/task")
	if _, err := sendProjectTerminalEmail(ctx, args); err == nil {
		t.Fatal("bound task obtained Owner email send")
	}
}
