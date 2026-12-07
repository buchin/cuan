package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func inspectionGit(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	return exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
}

func inspectionRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	createTestBaseRepo(t, root)
	run := func(args ...string) string {
		t.Helper()
		out, err := inspectionGit(t, root, args...)
		if err != nil {
			t.Fatal(err, out)
		}
		return strings.TrimSpace(string(out))
	}
	return root, run
}

func writeInspectionFile(t *testing.T, root, name, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func commitInspectionWork(t *testing.T, run func(...string) string) string {
	t.Helper()
	run("add", "-A")
	run("commit", "-m", "inspection fixture")
	return run("rev-parse", "HEAD")
}

// The inspection diff must be the work between source and target, never the
// files owned by the source commit itself. A backend commit followed by a UI
// commit used to hide the UI change, and a UI commit followed by backend work
// used to keep binding visual verification.
func TestChangedFilesForInspectionReadsSourceTargetDelta(t *testing.T) {
	root, run := inspectionRepo(t)
	base := run("rev-parse", "HEAD")

	writeInspectionFile(t, root, "scripts/verify-ui.sh", "#!/bin/sh\nexit 0\n", 0755)
	writeInspectionFile(t, root, "internal/runner/gate.go", "package runner\n\nconst version = 1\n", 0644)
	uiCommit := commitInspectionWork(t, run)

	writeInspectionFile(t, root, "internal/runner/gate.go", "package runner\n\nconst version = 2\n", 0644)
	backendCommit := commitInspectionWork(t, run)

	writeInspectionFile(t, root, "web/src/features/inbox/InboxView.tsx", "export function InboxView() { return null }\n", 0644)
	finalCommit := commitInspectionWork(t, run)

	for _, example := range []struct {
		name           string
		source, target string
		want           []string
	}{
		{"UI after backend commit", backendCommit, finalCommit, []string{"web/src/features/inbox/InboxView.tsx"}},
		{"backend after UI commit", uiCommit, backendCommit, []string{"internal/runner/gate.go"}},
		{"root source", base, finalCommit, []string{"internal/runner/gate.go", "scripts/verify-ui.sh", "web/src/features/inbox/InboxView.tsx"}},
		{"same commit", finalCommit, finalCommit, nil},
	} {
		t.Run(example.name, func(t *testing.T) {
			got, err := NewClient().ChangedFilesForInspection(context.Background(), root, example.source, example.target)
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(got)
			want := append([]string(nil), example.want...)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("inspection(%s..%s)=%v want %v", example.source[:8], example.target[:8], got, want)
			}
		})
	}
	if status, err := inspectionGit(t, root, "status", "--porcelain=v1"); err != nil || strings.TrimSpace(string(status)) != "" {
		t.Fatal("inspection changed the source worktree", err, string(status))
	}
}

// A source root commit with a large tree used to be inspected by dumping its
// whole tree, which exceeded the snapshot output budget and fell back to
// unscoped classification. The real delta is only the one added UI file.
func TestChangedFilesForInspectionRootSourceHandlesLargeTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	gitFixture := func(args ...string) string {
		t.Helper()
		out, err := inspectionGit(t, root, args...)
		if err != nil {
			t.Fatal(err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitFixture("init", "-b", "main")
	gitFixture("config", "user.name", "Fixture")
	gitFixture("config", "user.email", "fixture@example.invalid")
	if err := os.MkdirAll(filepath.Join(root, "generated"), 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2500; i++ {
		name := filepath.Join(root, "generated", fmt.Sprintf("%04d-%s.txt", i, strings.Repeat("x", 32)))
		if err := os.WriteFile(name, []byte("generated\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	gitFixture("add", "-A")
	gitFixture("commit", "-m", "large root")
	rootCommit := gitFixture("rev-parse", "HEAD")

	writeInspectionFile(t, root, "web/src/features/inbox/InboxView.tsx", "export function InboxView() { return null }\n", 0644)
	gitFixture("add", "-A")
	gitFixture("commit", "-m", "ui change")
	target := gitFixture("rev-parse", "HEAD")

	got, err := NewClient().ChangedFilesForInspection(context.Background(), root, rootCommit, target)
	if err != nil {
		t.Fatalf("root source inspection failed: %v", err)
	}
	if len(got) != 1 || got[0] != "web/src/features/inbox/InboxView.tsx" {
		t.Fatalf("root source inspection returned %v", got)
	}
}
