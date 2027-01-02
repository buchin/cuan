package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cuangit "github.com/buchin/cuan/internal/git"
)

func TestManagedDeveloperRejectsStaleCheckpointUntilLocalBaselineReconciled(t *testing.T) {
	root := documentationFixture(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("feature.go", "package feature\n")
	run("add", "feature.go")
	run("commit", "-m", "Approved local change")
	run("checkout", "dev")
	write("baseline.go", "package baseline\n")
	run("add", "baseline.go")
	run("commit", "-m", "New project baseline")
	baseline := run("rev-parse", "HEAD")
	run("checkout", "task")
	runner := &Runner{gitClient: cuangit.NewClient()}
	workspace := &cuangit.TaskWorkspace{Path: root, BaseCommit: baseline}
	head, refs, status := run("rev-parse", "HEAD"), run("show-ref"), run("status", "--porcelain")
	if err := runner.verifyManagedDeveloperBaseline(context.Background(), workspace); err == nil || !strings.Contains(err.Error(), "private task branch") {
		t.Fatal("stale unchanged checkpoint was accepted for another source review", err)
	}
	if head != run("rev-parse", "HEAD") || refs != run("show-ref") || status != run("status", "--porcelain") {
		t.Fatal("baseline check mutated saved work")
	}
	// The developer may reconcile locally; no remote publication is needed.
	run("merge", "--no-edit", "dev")
	if err := runner.verifyManagedDeveloperBaseline(context.Background(), workspace); err != nil {
		t.Fatal("reconciled task branch rejected", err)
	}
	if err := runner.verifyManagedDeveloperBaseline(context.Background(), &cuangit.TaskWorkspace{Path: root}); err == nil {
		t.Fatal("unknown baseline silently accepted")
	}
}

func TestReconcileManagedDeveloperBaseline_CleanMergeAndConflictAbort(t *testing.T) {
	// 1. Clean non-overlapping drift auto-merges cleanly without wasting an attempt.
	root := documentationFixture(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("feature.go", "package feature\n")
	run("add", "feature.go")
	run("commit", "-m", "Approved local change")
	run("checkout", "dev")
	write("unrelated.go", "package unrelated\n")
	run("add", "unrelated.go")
	run("commit", "-m", "Upstream unrelated commit")
	baseline := run("rev-parse", "HEAD")
	run("checkout", "task")
	runner := &Runner{gitClient: cuangit.NewClient()}
	workspace := &cuangit.TaskWorkspace{Path: root, BaseCommit: baseline}
	if !runner.reconcileManagedDeveloperBaseline(context.Background(), workspace) {
		t.Fatal("expected clean non-overlapping baseline to auto-reconcile")
	}
	if err := runner.verifyManagedDeveloperBaseline(context.Background(), workspace); err != nil {
		t.Fatalf("expected baseline verification to pass after clean auto-reconcile: %v", err)
	}

	// 2. Real conflict aborts cleanly and leaves branch untouched.
	conflictRoot := documentationFixture(t)
	crun := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", conflictRoot}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	cwrite := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(conflictRoot, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cwrite("shared.go", "package shared\nconst V = 1\n")
	crun("add", "shared.go")
	crun("commit", "-m", "Task edit")
	crun("checkout", "dev")
	cwrite("shared.go", "package shared\nconst V = 2\n")
	crun("add", "shared.go")
	crun("commit", "-m", "Conflicting upstream edit")
	cbaseline := crun("rev-parse", "HEAD")
	crun("checkout", "task")
	beforeHead := crun("rev-parse", "HEAD")
	cws := &cuangit.TaskWorkspace{Path: conflictRoot, BaseCommit: cbaseline}
	if runner.reconcileManagedDeveloperBaseline(context.Background(), cws) {
		t.Fatal("expected conflicting baseline merge to return false")
	}
	if afterHead := crun("rev-parse", "HEAD"); afterHead != beforeHead {
		t.Fatalf("conflicting merge mutated HEAD: %s -> %s", beforeHead, afterHead)
	}
	if status := crun("status", "--porcelain"); status != "" {
		t.Fatalf("conflicting merge left dirty tree: %q", status)
	}
}
