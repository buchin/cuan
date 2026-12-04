package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// The resume directive must be on the executed prompt, not only computed: that
// is what stops the next attempt from repeating the approved implementation.
func TestDeveloperPromptNamesRetainedCheckpoint(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "project")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(base, "init", "-b", "main")
	run(base, "config", "user.email", "fixture@example.com")
	run(base, "config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(base, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(base, "add", ".")
	run(base, "commit", "-m", "project baseline")

	workspaces := filepath.Join(root, "workspaces")
	client := git.NewClient()
	// The runner derives the task branch from the task ID, so seed the retained
	// attempt on that same branch exactly as a previous attempt would.
	cfg := git.WorkspaceConfig{
		TaskID:            "task_prompt_checkpoint",
		BaseRepoDir:       base,
		WorkspacesBaseDir: workspaces,
		BranchName:        "task/task_prompt_checkpoint",
		DefaultBranch:     "main",
		AuthorName:        "Fixture",
		AuthorEmail:       "fixture@example.com",
	}
	ws, err := client.PrepareTaskWorkspace(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, "feature.go"), []byte("package app\n\n// approved change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CommitChanges(context.Background(), ws.Path, "feat: approved change", "Fixture", "fixture@example.com"); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{"cuan_settings": project.Settings{Goal: "Approved goal", Instructions: "Preserve approved scope"}})
	instructions := project.SnapshotProjectGuidance("Ship the approved change.", &project.ProjectResponse{ID: "project", Metadata: raw})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer api.Close()

	adapter := &mockStreamingSteeringAdapter{}
	runner := NewRunner(&config.Config{RunnerID: "fixture", RunnerServerURL: api.URL, WorkspacesDir: workspaces}, adapter, api.Client())
	runner.gitClient = client

	now := time.Now()
	claim := ClaimTaskResponse{
		Claimed:       true,
		OwnerID:       "owner",
		WorkingDir:    base,
		DefaultBranch: "main",
		Task:          &task.Task{ID: "task_prompt_checkpoint", Title: "Ship approved change", Instructions: instructions, SourceRoomID: "room", ExecutionCategory: task.ExecutionCategoryCode},
		Attempt:       &task.TaskAttempt{ID: "prompt-attempt", TaskID: "task_prompt_checkpoint", CreatedAt: now},
	}
	runner.runAttempt(context.Background(), claim)

	adapter.mu.Lock()
	prompt := adapter.executedReq.Prompt
	adapter.mu.Unlock()
	// The workspace may re-pin its baseline with a reconciliation commit on top of
	// the prior attempt, so assert on what the branch actually holds now.
	head, err := client.GetLatestCommitSHA(context.Background(), ws.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "Retained task checkpoint") || !strings.Contains(prompt, head) {
		t.Fatalf("developer prompt did not name the retained checkpoint %q: %s", head, prompt)
	}
	if !strings.Contains(prompt, "do not re-implement the approved change from scratch") {
		t.Fatal("developer prompt did not tell the retry to resume instead of re-implementing")
	}
	if !strings.Contains(prompt, "Preserve approved scope") {
		t.Fatal("resume directive displaced the original acceptance guidance")
	}
}
