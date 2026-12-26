package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunProjectVerificationPropagatesBaseCommitAndSkipsGoForFrontendCommits(t *testing.T) {
	realScript, err := os.ReadFile(filepath.Join("..", "..", "scripts", "test.sh"))
	if err != nil {
		t.Fatalf("read scripts/test.sh: %v", err)
	}

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	setupRepo := func() (string, string, string) {
		t.Helper()
		root := t.TempDir()
		binDir := filepath.Join(root, ".fake-bin")
		mustMkdir := func(p string) {
			if err := os.MkdirAll(p, 0755); err != nil {
				t.Fatal(err)
			}
		}
		mustMkdir(filepath.Join(root, "scripts"))
		mustMkdir(filepath.Join(root, "web", "src"))
		mustMkdir(filepath.Join(root, "internal", "demo"))
		for _, pkg := range []string{"internal/config", "internal/auth", "internal/db", "internal/task", "internal/runner", "pkg/extensions"} {
			mustMkdir(filepath.Join(root, pkg))
			pkgName := filepath.Base(pkg)
			if err := os.WriteFile(filepath.Join(root, pkg, "doc.go"), []byte("package "+pkgName+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		mustMkdir(binDir)

		if err := os.WriteFile(filepath.Join(root, "scripts", "test.sh"), realScript, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.22\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "web", "src", "app.tsx"), []byte("export const a = 1;\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "internal", "demo", "demo.go"), []byte("package demo\n"), 0644); err != nil {
			t.Fatal(err)
		}

		goMarker := filepath.Join(root, ".go-ran")
		fakeGo := "#!/bin/sh\necho ran >> \"" + goMarker + "\"\nexit 0\n"
		if err := os.WriteFile(filepath.Join(binDir, "go"), []byte(fakeGo), 0755); err != nil {
			t.Fatal(err)
		}

		runGit(root, "init", "-b", "dev")
		runGit(root, "add", ".")
		runGit(root, "commit", "-m", "base")
		baseCommit := runGit(root, "rev-parse", "HEAD")
		return root, baseCommit, goMarker
	}

	t.Run("committed web-only branch skips Go tests via runner base commit", func(t *testing.T) {
		root, baseCommit, _ := setupRepo()
		runGit(root, "checkout", "-b", "task/ui-only")
		if err := os.WriteFile(filepath.Join(root, "web", "src", "app.tsx"), []byte("export const a = 2;\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(root, "add", "web/src/app.tsx")
		runGit(root, "commit", "-m", "feat(ui): tweak style")

		res := runProjectVerification(context.Background(), root, baseCommit)
		if !res.Passed {
			t.Fatalf("expected verification to pass, got error=%q summary=%q", res.Error, res.Summary)
		}
		if !strings.Contains(res.Summary, "skipping Go backend test suites") || strings.Contains(res.Summary, "Testing Go packages") {
			t.Fatalf("expected Go backend tests to be skipped, got summary:\n%s", res.Summary)
		}
	})

	t.Run("committed web-only detached snapshot skips Go tests via HEAD~1 fallback", func(t *testing.T) {
		root, _, _ := setupRepo()
		runGit(root, "checkout", "-b", "task/snapshot")
		if err := os.WriteFile(filepath.Join(root, "web", "src", "app.tsx"), []byte("export const a = 3;\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(root, "add", "web/src/app.tsx")
		runGit(root, "commit", "-m", "feat(ui): tweak color")
		runGit(root, "branch", "-D", "dev")
		runGit(root, "checkout", "--detach", "HEAD")

		res := runProjectVerification(context.Background(), root)
		if !res.Passed {
			t.Fatalf("expected verification to pass, got error=%q summary=%q", res.Error, res.Summary)
		}
		if !strings.Contains(res.Summary, "skipping Go backend test suites") || strings.Contains(res.Summary, "Testing Go packages") {
			t.Fatalf("expected Go tests to be skipped in isolated snapshot when HEAD~1 only changed web/, got:\n%s", res.Summary)
		}
	})

	t.Run("committed backend change runs Go tests", func(t *testing.T) {
		root, baseCommit, _ := setupRepo()
		runGit(root, "checkout", "-b", "task/backend")
		if err := os.WriteFile(filepath.Join(root, "internal", "demo", "demo.go"), []byte("package demo\nfunc X() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(root, "add", "internal/demo/demo.go")
		runGit(root, "commit", "-m", "fix(demo): update")

		res := runProjectVerification(context.Background(), root, baseCommit)
		if !res.Passed {
			t.Fatalf("expected verification to pass, got error=%q summary=%q", res.Error, res.Summary)
		}
		if strings.Contains(res.Summary, "skipping Go backend test suites") || !strings.Contains(res.Summary, "Go tests passed successfully") {
			t.Fatalf("expected Go tests to run for backend change, got summary:\n%s", res.Summary)
		}
	})

	t.Run("worktree checkout with git file detects backend-only diff", func(t *testing.T) {
		root, baseCommit, _ := setupRepo()
		wt := filepath.Join(t.TempDir(), "wt")
		runGit(root, "worktree", "add", "-b", "task/wt-backend", wt, baseCommit)
		if info, err := os.Stat(filepath.Join(wt, ".git")); err != nil || info.IsDir() {
			t.Fatalf("expected worktree .git to be a regular file, err=%v", err)
		}
		if err := os.WriteFile(filepath.Join(wt, "internal", "demo", "demo.go"), []byte("package demo\nfunc Y() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
		res := runProjectVerification(context.Background(), wt, baseCommit)
		if !res.Passed {
			t.Fatalf("expected verification to pass in worktree, got error=%q summary=%q", res.Error, res.Summary)
		}
		if !strings.Contains(res.Summary, "skipping frontend build & tests") || !strings.Contains(res.Summary, "Testing Go packages (./internal/demo)") {
			t.Fatalf("expected worktree change detection to scope to ./internal/demo and skip frontend, got summary:\n%s", res.Summary)
		}
	})

	t.Run("fallback picks closest ancestor ref instead of stale origin/dev", func(t *testing.T) {
		root, baseCommit, _ := setupRepo()
		// Create a stale origin/dev pointing at the old commit, then advance dev
		// with a web/src change, and create a backend-only commit on task/backend-only.
		runGit(root, "update-ref", "refs/remotes/origin/dev", baseCommit)
		if err := os.WriteFile(filepath.Join(root, "web", "src", "app.tsx"), []byte("export const a = 42;\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(root, "add", "web/src/app.tsx")
		runGit(root, "commit", "-m", "feat(ui): unrelated earlier commit on dev")
		runGit(root, "checkout", "-b", "task/backend-only")
		if err := os.WriteFile(filepath.Join(root, "internal", "demo", "demo.go"), []byte("package demo\nfunc Z() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(root, "add", "internal/demo/demo.go")
		runGit(root, "commit", "-m", "fix(demo): backend only")

		// No CUAN_TEST_BASE_COMMIT passed: script must pick local `dev` (dist=1),
		// not stale `origin/dev` (dist=2), and skip frontend build/tests.
		res := runProjectVerification(context.Background(), root)
		if !res.Passed {
			t.Fatalf("expected verification to pass, got error=%q summary=%q", res.Error, res.Summary)
		}
		if !strings.Contains(res.Summary, "Change detection base: dev (") || !strings.Contains(res.Summary, "1 file(s) changed") {
			t.Fatalf("expected closest ancestor dev with 1 changed file, got summary:\n%s", res.Summary)
		}
		if !strings.Contains(res.Summary, "skipping frontend build & tests") {
			t.Fatalf("expected frontend to be skipped for backend-only commit, got summary:\n%s", res.Summary)
		}
	})
}
