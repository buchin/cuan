package project

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/git"
)

func TestTerminalDestinationBranchDefaultsToProjectBranch(t *testing.T) {
	for _, tc := range []struct {
		name, requested, configured, want string
		wantErr                           bool
	}{
		{name: "omitted destination", configured: "dev", want: "dev"},
		{name: "explicit destination", requested: "release", configured: "dev", want: "release"},
		{name: "missing project default", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := terminalDestinationBranch(tc.requested, tc.configured)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("terminalDestinationBranch(%q, %q) = %q, %v; want %q, err=%t", tc.requested, tc.configured, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestTaskPushForbiddenBeforeRepositoryOrCredentials(t *testing.T) {
	s := &Service{}
	if _, err := s.PushTaskBranch(context.Background(), "task", "project", "Jangan push atau deploy."); err == nil {
		t.Fatal("forbidden push reached repository access")
	}
}

func TestPushTaskBranchWithDetailsReturnsBranchAndRef(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	repoDir := t.TempDir()
	cmd := exec.Command("git", "init", "--initial-branch=main", repoDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", repoDir, "add", "README.md"},
		{"-C", repoDir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "Init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	wantSHAOut, err := exec.Command("git", "-C", repoDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	wantSHA := strings.TrimSpace(string(wantSHAOut))

	p := &Project{
		ID:            "proj_local",
		Name:          "demo",
		DefaultBranch: "main",
		RepoURL:       "file://" + repoDir,
		LocalPath:     repoDir,
	}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s := NewService(store, git.NewClient(), "fixture", t.TempDir())
	res, err := s.PushTaskBranchWithDetails(ctx, "task_1", p.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.CommitSHA != wantSHA || res.Branch != "main" || res.RemoteRef != "refs/heads/main" || res.RepoURL != "file://"+repoDir {
		t.Fatalf("unexpected push details: %+v wantSHA=%q", res, wantSHA)
	}
}
