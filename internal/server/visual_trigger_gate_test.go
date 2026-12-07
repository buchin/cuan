package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

const backendAttachmentInstructions = "Perbaiki kegagalan retry runner di internal/runner. Tinjau lampiran screenshot yang dikirim owner sebelum menyimpulkan."

type visualGateHistory struct {
	root       string
	uiBaseline string
	backend    string
	backend2   string
	uiTask     string
}

// visualGateFixture builds a repository where the deployment baseline already
// contains earlier UI and backend work, then adds isolated backend and UI task
// commits on top. Bind decisions must follow source..target, not the baseline.
func visualGateFixture(t *testing.T) (visualGateHistory, func(...string) string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		t.Helper()
		run("add", "-A")
		run("commit", "-m", message)
		return run("rev-parse", "HEAD")
	}

	run("init", "-b", "main")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@example.invalid")
	write("README.md", "# Fixture\n", 0644)
	write("scripts/verify-ui.sh", "#!/bin/sh\nexit 0\n", 0755)
	commit("base")

	write("web/src/features/inbox/InboxView.tsx", "export function InboxView() { return null }\n", 0644)
	uiBaseline := commit("earlier UI change")

	write("internal/runner/gate.go", "package runner\n\nconst version = 1\n", 0644)
	backend := commit("earlier backend change")

	write("internal/runner/gate.go", "package runner\n\nconst version = 2\n", 0644)
	backend2 := commit("backend task change")

	run("checkout", "-b", "ui-task", backend)
	write("web/src/features/tasks/TaskSessionPage.tsx", "export function TaskSessionPage() { return null }\n", 0644)
	uiTask := commit("UI task change")

	return visualGateHistory{root: root, uiBaseline: uiBaseline, backend: backend, backend2: backend2, uiTask: uiTask}, run
}

func visualGateClaim(t *testing.T, detail *task.TaskDetailResponse, instructions, source, target string) *runner.ClaimTaskResponse {
	t.Helper()
	return &runner.ClaimTaskResponse{
		RequiresVision: true,
		Task:           &task.Task{ID: detail.ID, Instructions: instructions},
		Attempt:        detail.LatestAttempt,
		LiveInspection: &task.LiveInspectionIntent{SourceCommit: source, TargetCommit: target},
	}
}

// The recipe must bind from the inspected delta. Before the fix it bound from
// the source commit, so a backend commit after UI work still scheduled capture
// while a UI commit after backend work silently skipped it.
func TestBindRunnerVisualRecipeFollowsInspectionDelta(t *testing.T) {
	history, run := visualGateFixture(t)
	for _, example := range []struct {
		name           string
		instructions   string
		source, target string
		wantRecipe     bool
		wantFiles      []string
	}{
		{"backend after UI with attachment", backendAttachmentInstructions, history.uiBaseline, history.backend2, false, nil},
		{"UI after backend", backendAttachmentInstructions, history.backend, history.uiTask, true, []string{"web/src/features/tasks/TaskSessionPage.tsx"}},
		{"backend commit only", "Backend only: optimize runner retries and tests.", history.backend, history.backend2, false, nil},
		{"same commit with attachment", backendAttachmentInstructions, history.backend2, history.backend2, false, nil},
	} {
		t.Run(example.name, func(t *testing.T) {
			// VisualRecipeAt hashes the working-tree script, so check out the exact target.
			run("checkout", "--detach", example.target)
			s, d, _ := stalledReviewFixture(t, "completed")
			claim := visualGateClaim(t, d, example.instructions, example.source, example.target)
			if err := s.bindRunnerVisualRecipe(context.Background(), claim, history.root); err != nil {
				t.Fatal(err)
			}
			if (claim.VisualRecipe != nil) != example.wantRecipe {
				t.Fatalf("recipe bound=%v want %v (instructions=%q)", claim.VisualRecipe != nil, example.wantRecipe, example.instructions)
			}
			if example.wantRecipe {
				if claim.VisualRecipe.SourceCommit != example.target {
					t.Fatal("recipe not bound to the inspection target")
				}
				if strings.Join(claim.VisualChangedFiles, ",") != strings.Join(example.wantFiles, ",") {
					t.Fatalf("changed UI files=%v want %v", claim.VisualChangedFiles, example.wantFiles)
				}
			} else if len(claim.VisualChangedFiles) > 0 {
				t.Fatalf("backend-only delta exposed UI files: %v", claim.VisualChangedFiles)
			}
		})
	}
}

func visualGateProject(t *testing.T, s *Server, root string) {
	t.Helper()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(context.Background(), &project.Project{ID: "default", Name: "Fixture", LocalPath: root, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
}

// Follow-up verification must classify the task commit's delta against the
// deployment baseline: a backend commit that merely follows earlier UI work
// stays backend-only, while a UI commit requests browser evidence.
func TestVerificationFollowupRequiresBrowserVisualFollowsTaskCommit(t *testing.T) {
	history, _ := visualGateFixture(t)
	for _, example := range []struct {
		name         string
		commit       string
		instructions string
		want         bool
	}{
		{"backend after UI baseline", history.backend2, backendAttachmentInstructions, false},
		{"UI after backend baseline", history.uiTask, backendAttachmentInstructions, true},
		{"backend without visual scope", history.backend2, "Backend only: optimize runner retries and tests.", false},
		{"UI with visual scope", history.uiTask, "Perbaiki tampilan UI Inbox: rapikan layout panel.", true},
		{"unknown commit backend attachment", strings.Repeat("f", 40), backendAttachmentInstructions, false},
		{"unknown commit UI scope", strings.Repeat("f", 40), "Perbaiki tampilan UI Inbox: rapikan layout panel.", true},
	} {
		t.Run(example.name, func(t *testing.T) {
			s, d, _ := stalledReviewFixture(t, "completed")
			visualGateProject(t, s, history.root)
			d.Instructions = example.instructions
			d.CommitSHA = example.commit
			got := s.verificationFollowupRequiresBrowserVisual(context.Background(), d, "Lengkapi bukti verifikasi.")
			if got != example.want {
				t.Fatalf("followup visual=%v want %v for %s", got, example.want, example.name)
			}
		})
	}
}
