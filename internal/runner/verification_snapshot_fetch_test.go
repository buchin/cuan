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

// A server-applied source commit exists only in the project repository, not
// in the disposable task workspace a verifier snapshots from. Preparing the
// snapshot must import the exact commit locally from the project repository
// instead of failing before any model work (production: verifier died in
// 0.3s with "verification source or target commit is unavailable").
func TestPrepareVerificationSnapshotFetchesCommitFromProjectRepository(t *testing.T) {
	ctx := context.Background()
	base := privateCompletionFixture(t)
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s in %s: %v (%s)", strings.Join(args, " "), dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	first := runGit(base, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(base, "applied.txt"), []byte("applied\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(base, "add", "applied.txt")
	runGit(base, "-c", "user.email=fixture@cuan.local", "-c", "user.name=fixture", "commit", "-q", "-m", "applied source")
	applied := runGit(base, "rev-parse", "HEAD")

	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", workspace, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	runGit(workspace, "fetch", "--no-tags", "--no-write-fetch-head", base, first)
	if out, err := exec.Command("git", "-C", workspace, "cat-file", "-e", applied+"^{commit}").CombinedOutput(); err == nil {
		t.Fatalf("workspace unexpectedly already has the applied commit (%s)", out)
	}

	client := cuangit.NewClient()
	destination := filepath.Join(t.TempDir(), "snapshot")
	path, err := prepareVerificationSnapshot(ctx, client, workspace, base, destination, applied)
	if err != nil {
		t.Fatal(err)
	}
	if path != destination {
		t.Fatalf("snapshot path = %q, want %q", path, destination)
	}
	if head := runGit(destination, "rev-parse", "HEAD"); head != applied {
		t.Fatalf("snapshot HEAD = %s, want applied commit %s", head, applied)
	}

	// A pruned workspace is no source at all: snapshot straight from the
	// project repository instead of failing preparation.
	missingDestination := filepath.Join(t.TempDir(), "snapshot-missing-workspace")
	path, err = prepareVerificationSnapshot(ctx, client, filepath.Join(t.TempDir(), "missing-workspace"), base, missingDestination, applied)
	if err != nil {
		t.Fatal(err)
	}
	if head := runGit(path, "rev-parse", "HEAD"); head != applied {
		t.Fatalf("project-repository snapshot HEAD = %s, want %s", head, applied)
	}
}
