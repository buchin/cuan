package gitintegrity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitIntegrityInspection(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s failed: %v, output: %s", strings.Join(args, " "), err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "-q")
	git("config", "user.name", "Test User")
	git("config", "user.email", "test@test.local")
	git("checkout", "-b", "main")

	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test Repo\n"), 0600)
	git("add", "README.md")
	git("commit", "-m", "initial commit")

	headSHA := git("rev-parse", "HEAD")

	report := Inspect(ctx, dir, headSHA)
	if report.Branch != "main" {
		t.Fatalf("expected main branch, got: %s", report.Branch)
	}
	if report.HeadSHA != headSHA {
		t.Fatalf("expected head SHA %s, got: %s", headSHA, report.HeadSHA)
	}
	if !report.ReleaseMatch {
		t.Fatalf("expected release match to be true")
	}

	summary := report.Summary()
	if !strings.Contains(summary, "Git & Deployment Integrity:") {
		t.Fatalf("expected header in summary: %s", summary)
	}
	if !strings.Contains(summary, "matches HEAD") {
		t.Fatalf("expected matches HEAD in summary: %s", summary)
	}

	mismatchReport := Inspect(ctx, dir, "old_release_sha_12345")
	if mismatchReport.ReleaseMatch {
		t.Fatalf("expected release match to be false")
	}
	mismatchSummary := mismatchReport.Summary()
	if !strings.Contains(mismatchSummary, "MISMATCH with HEAD") {
		t.Fatalf("expected mismatch indicator in summary: %s", mismatchSummary)
	}
	if !strings.Contains(mismatchSummary, "DEPLOYMENT INTEGRITY MISMATCH") {
		t.Fatalf("expected warning banner: %s", mismatchSummary)
	}

	git("checkout", "-b", "task/feature-x")
	os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("work in progress\n"), 0600)
	git("add", "feature.txt")
	git("commit", "-m", "wip feature")
	git("checkout", "main")

	unmergedReport := Inspect(ctx, dir, headSHA)
	if len(unmergedReport.UnmergedBranches) == 0 {
		t.Fatalf("expected unmerged branches, got none")
	}
	if unmergedReport.UnmergedBranches[0] != "task/feature-x" {
		t.Fatalf("expected task/feature-x unmerged, got: %v", unmergedReport.UnmergedBranches)
	}
	unmergedSummary := unmergedReport.Summary()
	if !strings.Contains(unmergedSummary, "Unmerged Task Branches (not in main): task/feature-x") {
		t.Fatalf("expected unmerged branch list in summary: %s", unmergedSummary)
	}
	if !strings.Contains(unmergedSummary, "UNMERGED WORK DETECTED") {
		t.Fatalf("expected unmerged work alert in summary: %s", unmergedSummary)
	}
}

func TestInspectStaleLocalCheckoutBehindUpstream(t *testing.T) {
	ctx := context.Background()
	origin := t.TempDir()
	dir := t.TempDir()

	run := func(cwd string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", cwd}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run(origin, "init", "--bare", "-b", "main")
	run(dir, "init", "-b", "main")
	run(dir, "config", "user.email", "test@example.com")
	run(dir, "config", "user.name", "Test User")
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("v1\n"), 0600)
	run(dir, "add", "README.md")
	run(dir, "commit", "-m", "v1")
	run(dir, "remote", "add", "origin", origin)
	run(dir, "push", "-u", "origin", "main")

	pusher := t.TempDir()
	run(pusher, "clone", origin, ".")
	run(pusher, "config", "user.email", "test@example.com")
	run(pusher, "config", "user.name", "Test User")
	os.WriteFile(filepath.Join(pusher, "README.md"), []byte("v2\n"), 0600)
	run(pusher, "add", "README.md")
	run(pusher, "commit", "-m", "v2")
	run(pusher, "push", "origin", "main")
	liveSHA := run(pusher, "rev-parse", "HEAD")

	run(dir, "fetch", "origin", "main")

	report := Inspect(ctx, dir, liveSHA)
	if report.BehindCount != 1 {
		t.Fatalf("expected BehindCount=1, got %d", report.BehindCount)
	}
	if report.ReleaseMatch {
		t.Fatalf("expected ReleaseMatch=false")
	}
	summary := report.Summary()
	if !strings.Contains(summary, "stale local workspace HEAD") {
		t.Fatalf("expected stale-local wording, got: %s", summary)
	}
	if strings.Contains(summary, "A build and deployment is needed") {
		t.Fatalf("must not tell operator to rebuild/deploy when local checkout is behind upstream: %s", summary)
	}
}
