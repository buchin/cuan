package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
)

func TestVerificationSourceRequiresExactCleanCommit(t *testing.T) {
	root := documentationFixture(t)
	ctx := context.Background()
	head, err := fingerprintGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.TrimSpace(string(head))
	if err := verifySourceRepository(ctx, root, commit); err != nil {
		t.Fatal(err)
	}
	if err := verifySourceRepository(ctx, root, strings.Repeat("0", 40)); err == nil {
		t.Fatal("accepted wrong commit")
	}
	if err := os.WriteFile(filepath.Join(root, "saved-work.txt"), []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifySourceRepository(ctx, root, commit); err == nil {
		t.Fatal("accepted dirty source")
	}
	if data, err := os.ReadFile(filepath.Join(root, "saved-work.txt")); err != nil || string(data) != "preserve me" {
		t.Fatal("modified saved work")
	}
}
func TestVerificationDeadlineNeverExtendsExecution(t *testing.T) {
	t.Setenv("CUAN_VERIFICATION_TIMEOUT", "")
	start := time.Now()
	for _, c := range []struct {
		existing time.Duration
		enabled  bool
		want     time.Duration
	}{{time.Hour, true, 45 * time.Minute}, {time.Minute, true, time.Minute}, {time.Hour, false, time.Hour}} {
		if got := verificationDeadline(start.Add(c.existing), start, c.enabled); !got.Equal(start.Add(c.want)) {
			t.Fatalf("deadline %v", got)
		}
	}
}

func TestVerificationBudgetFollowsObservationHistory(t *testing.T) {
	// Every observed verification failure stopped at 24.5 minutes, the old
	// ceiling, while successful verifications reached 24.1. The budget must stay
	// above that band and remain bounded by the attempt's own deadline.
	t.Setenv("CUAN_VERIFICATION_TIMEOUT", "")
	if budget := verificationBudget(); budget <= 25*time.Minute {
		t.Fatalf("verification budget %v does not clear the observed 24.5 minute failures", budget)
	}
	t.Setenv("CUAN_VERIFICATION_TIMEOUT", "90m")
	if budget := verificationBudget(); budget != 90*time.Minute {
		t.Fatalf("explicit override ignored: %v", budget)
	}
	t.Setenv("CUAN_VERIFICATION_TIMEOUT", "not-a-duration")
	if budget := verificationBudget(); budget != 45*time.Minute {
		t.Fatalf("invalid override fell through to %v", budget)
	}
}

func TestVerificationRejectsIgnoredSharedBuildWithoutChangingIt(t *testing.T) {
	root := documentationFixture(t)
	head, err := fingerprintGit(context.Background(), root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("web/dist\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shared := t.TempDir()
	if err := os.WriteFile(filepath.Join(shared, "index.html"), []byte("LIVE_RELEASE"), 0600); err != nil {
		t.Fatal(err)
	}
	baseline, err := repositoryFingerprint(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(root, "web", "dist")); err != nil {
		t.Fatal(err)
	}
	if err := verifySourceRepository(context.Background(), root, strings.TrimSpace(string(head))); err == nil {
		t.Fatal("clean Git status hid a shared build output")
	}
	result, _ := verifyTaskRepository(context.Background(), root, "dev", executionpolicy.PublicationPolicy{ReadOnlyRepository: true}, baseline)
	if result.Passed {
		t.Fatal("final read-only verification accepted a newly added ignored shared output")
	}
	if data, err := os.ReadFile(filepath.Join(shared, "index.html")); err != nil || string(data) != "LIVE_RELEASE" {
		t.Fatal("verification modified the shared build", err)
	}
}
