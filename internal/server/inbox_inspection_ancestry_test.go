package server

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// The claim-time exact-commit snapshot can only be prepared when the running
// target contains the inspection source. Production reserved launch_bcd96f5d
// for a source that was never an ancestor of the target; the snapshot then
// failed after the launch was recorded and left an unrecoverable stop. Prove
// the same ancestry before reserving, but never turn an unreadable repository
// into proof of non-containment.
func TestInspectionTargetContainmentGate(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(name string) string {
		t.Helper()
		if err := os.WriteFile(root+"/"+name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		run("add", name)
		run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", name)
		return run("rev-parse", "HEAD")
	}
	run("init", "--initial-branch=main")
	base := commit("base.txt")
	target := commit("target.txt")
	run("checkout", "-b", "side", base)
	side := commit("side.txt")
	run("checkout", "main")

	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "p", Name: "Fixture", RepoURL: "https://example.invalid/fixture", LocalPath: root, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{projectSvc: project.NewService(projects, git.NewClient(), "fixture", t.TempDir())}

	if !releaseObjectID.MatchString(base) || !releaseObjectID.MatchString(target) || !releaseObjectID.MatchString(side) {
		t.Fatalf("fixture commits must be full object IDs: %q %q %q", base, target, side)
	}
	if contained, proven := s.inspectionTargetContainsSource(ctx, "p", base, target); !proven || !contained {
		t.Fatalf("ancestor was not proven: contained=%v proven=%v", contained, proven)
	}
	if contained, proven := s.inspectionTargetContainsSource(ctx, "p", side, target); !proven || contained {
		t.Fatalf("unrelated source was accepted: contained=%v proven=%v", contained, proven)
	}
	// A repository the server cannot read must not deny a valid inspection; the
	// claim-time snapshot remains the authority.
	if contained, proven := s.inspectionTargetContainsSource(ctx, "missing", base, target); !contained || proven {
		t.Fatalf("unreadable repository did not fail open: contained=%v proven=%v", contained, proven)
	}
	// Equal source and target need no ancestry proof.
	if contained, proven := s.inspectionTargetContainsSource(ctx, "p", target, target); !contained || proven {
		t.Fatalf("equal identities were not trivially contained: contained=%v proven=%v", contained, proven)
	}
}

// A refusal before attempt reservation must survive as a recognized preparation
// stop, never as owner-visible raw repository text. Earlier releases persisted
// the sentinel message itself; it names the same impossible pair, so recovery
// may revalidate it once instead of leaving an unreadable permanent stop.
func TestInspectionSnapshotFailureContract(t *testing.T) {
	if task.InspectionLegacySnapshotPreparationError != git.ErrVerificationTargetLacksSource.Error() {
		t.Fatalf("legacy persisted reason diverged from the repository sentinel: %q", task.InspectionLegacySnapshotPreparationError)
	}
	for _, reason := range []string{
		task.InspectionPublicationPreparationError,
		task.InspectionScopePreparationError,
		task.InspectionPredecessorPreparationError,
		task.InspectionSnapshotPreparationError,
		task.InspectionLegacySnapshotPreparationError,
	} {
		if !task.IsInspectionPreparationStop("stopped", reason) {
			t.Fatalf("preparation stop was not recognized: %q", reason)
		}
		if task.IsInspectionPreparationStop("started", reason) {
			t.Fatalf("an active launch was treated as a preparation stop: %q", reason)
		}
	}
	if task.IsInspectionPreparationStop("stopped", "The saved task scope has changed; check the current instructions before continuing.") {
		t.Fatal("an unrelated stop reason was admitted as preparation recovery")
	}
	state, reason, ok := queuedLaunchPreparationStop("inspection_snapshot_unavailable")
	if !ok || state != "stopped" || reason != task.InspectionSnapshotPreparationError {
		t.Fatalf("snapshot refusal was not persisted as a preparation stop: %q %q %v", state, reason, ok)
	}
	if _, _, ok := queuedLaunchPreparationStop("inspection_unavailable"); ok {
		t.Fatal("an unclassified inspection error was silently reclassified")
	}
}
