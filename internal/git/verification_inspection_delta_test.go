package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitFile(t *testing.T, dir, name, content, msg string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), content)
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "-m", msg)
	return stringsTrim(runGit(t, dir, "rev-parse", "HEAD"))
}

func stringsTrim(s string) string { return strings.TrimSpace(s) }

func TestChangedFilesForInspection_UsesInspectedCommitDelta(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	_ = commitFile(t, dir, "base.txt", "base\n", "base")
	// A (UI-ish file) then B (backend only) then C (UI file)
	_ = commitFile(t, dir, "web/src/App.tsx", "export default 1\n", "ui")
	b := commitFile(t, dir, "internal/runner/gate.go", "package runner\n", "backend")
	c := commitFile(t, dir, "web/src/features/inbox/InboxView.tsx", "export default 2\n", "ui2")

	client := NewClient()
	ctx := context.Background()

	// snapshot helper: detached HEAD at target (matches real verification snapshot).
	at := func(target string) {
		runGit(t, dir, "checkout", "--detach", target)
	}

	// FF / S==T on UI commit: must report the UI file, NOT empty.
	at(c)
	files, err := client.ChangedFilesForInspection(ctx, dir, c, c)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "web/src/features/inbox/InboxView.tsx") {
		t.Fatalf("S==T UI commit lost delta: %v", files)
	}
	if contains(files, "internal/runner/gate.go") {
		t.Fatalf("S==T UI commit leaked other commit file: %v", files)
	}

	// FF / S==T on backend-only commit: must report backend file only.
	at(b)
	files, err = client.ChangedFilesForInspection(ctx, dir, b, b)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "internal/runner/gate.go") {
		t.Fatalf("S==T backend commit lost delta: %v", files)
	}
	if contains(files, "web/src/features/inbox/InboxView.tsx") || contains(files, "web/src/App.tsx") {
		t.Fatalf("S==T backend commit leaked UI file: %v", files)
	}

	// Backend after UI: inspecting backend commit B (S==T==B) must show only B's delta.
	at(b)
	files, err = client.ChangedFilesForInspection(ctx, dir, b, b)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "internal/runner/gate.go") || contains(files, "web/src/App.tsx") {
		t.Fatalf("backend-after-ui should reflect inspected commit B only: %v", files)
	}

	// UI after backend: inspecting C (S==T==C) must show only C's delta.
	at(c)
	files, err = client.ChangedFilesForInspection(ctx, dir, c, c)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "web/src/features/inbox/InboxView.tsx") || contains(files, "internal/runner/gate.go") {
		t.Fatalf("ui-after-backend should reflect inspected commit C only: %v", files)
	}

	// Merge release: target moved ahead (release merge commit) while source is the
	// inspected task commit. The task's own delta must still be used (not target's).
	runGit(t, dir, "checkout", "--detach", b)
	runGit(t, dir, "branch", "-f", "mainline", b)
	runGit(t, dir, "checkout", "mainline")
	_ = commitFile(t, dir, "internal/other.go", "package other\n", "dev commit")
	runGit(t, dir, "merge", "--no-ff", "-m", "merge release", c)
	merge := stringsTrim(runGit(t, dir, "rev-parse", "HEAD"))
	at(merge)
	// source is the UI task commit c, target is merge release commit.
	files, err = client.ChangedFilesForInspection(ctx, dir, c, merge)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "web/src/features/inbox/InboxView.tsx") || contains(files, "internal/other.go") {
		t.Fatalf("merge release should use source commit delta, got: %v", files)
	}
}

func TestChangedFilesForInspection_RootCommit(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	root := commitFile(t, dir, "web/src/App.tsx", "export default 1\n", "root")
	client := NewClient()
	files, err := client.ChangedFilesForInspection(context.Background(), dir, root, root)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "web/src/App.tsx") {
		t.Fatalf("root commit delta missing: %v", files)
	}
}

func TestChangedFilesForInspection_MergeCommitAndEmptySource(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	base := commitFile(t, dir, "README.md", "base\n", "base")

	runGit(t, dir, "checkout", "-b", "task", base)
	_ = commitFile(t, dir, "web/src/features/inbox/InboxView.tsx", "export default 1\n", "ui")

	runGit(t, dir, "checkout", "main")
	_ = commitFile(t, dir, "internal/server/routes.go", "package server\n", "backend")

	runGit(t, dir, "checkout", "task")
	runGit(t, dir, "merge", "--no-ff", "-m", "reconcile main", "main")
	mergeCommit := stringsTrim(runGit(t, dir, "rev-parse", "HEAD"))

	client := NewClient()
	files, err := client.ChangedFilesForInspection(context.Background(), dir, mergeCommit, mergeCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "web/src/features/inbox/InboxView.tsx") {
		t.Fatalf("merge commit source lost UI file: %v", files)
	}
	if contains(files, "internal/server/routes.go") {
		t.Fatalf("merge commit source leaked incoming mainline file: %v", files)
	}

	if _, err := client.ChangedFilesForInspection(context.Background(), dir, "", mergeCommit); err == nil {
		t.Fatal("empty sourceCommit must not silently inspect targetCommit")
	}
}

func TestChangedFilesForInspection_BackendMergeReconcilingMainUI(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	base := commitFile(t, dir, "README.md", "base\n", "base")

	// Task branch makes a pure backend change.
	runGit(t, dir, "checkout", "-b", "task", base)
	_ = commitFile(t, dir, "internal/server/archive.go", "package server\n", "backend archive")

	// Mainline advances with an unrelated UI fix.
	runGit(t, dir, "checkout", "main")
	_ = commitFile(t, dir, "web/src/features/inbox/InboxSubPanel.tsx", "export const x = 1\n", "unrelated ui fix")

	// Task reconciles main into itself (2-parent merge: parent1=task, parent2=main).
	runGit(t, dir, "checkout", "task")
	runGit(t, dir, "merge", "--no-ff", "-m", "reconcile main", "main")
	sourceMerge := stringsTrim(runGit(t, dir, "rev-parse", "HEAD"))

	// Cuan release applies sourceMerge onto main (parent1=main, parent2=sourceMerge).
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "merge", "--no-ff", "-m", "Apply verified task source "+sourceMerge, sourceMerge)
	releaseMerge := stringsTrim(runGit(t, dir, "rev-parse", "HEAD"))

	client := NewClient()
	// Release merge inspection must report only backend archive.go.
	files, err := client.ChangedFilesForInspection(context.Background(), dir, sourceMerge, releaseMerge)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "internal/server/archive.go") || contains(files, "web/src/features/inbox/InboxSubPanel.tsx") {
		t.Fatalf("release merge leaked unrelated UI file: %v", files)
	}
	// Direct task merge inspection (S==T) must also exclude incoming main UI file.
	files, err = client.ChangedFilesForInspection(context.Background(), dir, sourceMerge, sourceMerge)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "internal/server/archive.go") || contains(files, "web/src/features/inbox/InboxSubPanel.tsx") {
		t.Fatalf("task reconcile merge leaked unrelated UI file: %v", files)
	}
}

func TestChangedFilesForCommit_StaleOriginBaseBranch(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	base := commitFile(t, dir, "README.md", "base\n", "base")
	runGit(t, dir, "update-ref", "refs/remotes/origin/main", base)

	_ = commitFile(t, dir, "web/src/features/inbox/InboxView.tsx", "export default 1\n", "earlier ui")
	backend := commitFile(t, dir, "internal/runner/gate.go", "package runner\n", "later backend on main")

	files, err := NewClient().ChangedFilesForCommit(context.Background(), dir, "main", backend)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(files, "internal/runner/gate.go") || contains(files, "web/src/features/inbox/InboxView.tsx") {
		t.Fatalf("stale origin/main leaked earlier UI commit: %v", files)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
