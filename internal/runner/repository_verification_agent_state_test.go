package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
)

// A read-only audit fingerprints the worktree before and after the agent runs.
// The agent harness writes its own untracked state (.commandcode/, .agents/,
// .gemini/) into that same worktree while the audit is open, so counting those
// bytes makes an unchanged source read as mutated. Production failed exactly
// this check on the cloke verification attempt ("Read-only scope verification
// failed: repository state changed") while HEAD, tracked files and untracked
// project files were byte-identical; the only difference was
// .commandcode/taste/taste.md written by the harness mid-run.
func TestReadOnlyFingerprintIgnoresUntrackedAgentToolState(t *testing.T) {
	ctx := context.Background()
	root := documentationFixture(t)
	baseline, err := repositoryFingerprint(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".commandcode/taste", ".agents", ".gemini/config"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []struct{ path, body string }{
		{".commandcode/taste/taste.md", "# taste"},
		{".agents/notes.md", "harness"},
		{".gemini/config/mcp.json", "{}"},
	} {
		if err := os.WriteFile(filepath.Join(root, file.path), []byte(file.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	after, err := repositoryFingerprint(ctx, root)
	if err != nil || after != baseline {
		t.Fatalf("untracked agent harness state changed the audit fingerprint: %v", err)
	}
	result, evidence := verifyTaskRepository(ctx, root, "dev", executionpolicy.PublicationPolicy{ReadOnlyRepository: true}, baseline)
	if !result.Passed || !evidence.Unchanged() {
		t.Fatalf("read-only audit failed on the harness's own state: %+v", result)
	}

	// An untracked project file is still project work, and its content counts.
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte("findings"), 0o600); err != nil {
		t.Fatal(err)
	}
	withReport, err := repositoryFingerprint(ctx, root)
	if err != nil || withReport == baseline {
		t.Fatal("ignored an untracked project file")
	}
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte("revised findings"), 0o600); err != nil {
		t.Fatal(err)
	}
	revised, err := repositoryFingerprint(ctx, root)
	if err != nil || revised == withReport {
		t.Fatal("ignored a change to an untracked project file")
	}
	if err := os.Remove(filepath.Join(root, "report.md")); err != nil {
		t.Fatal(err)
	}

	// A tracked file inside the harness directory is real source at that commit.
	tracked := filepath.Join(".commandcode", "skills.md")
	if err := os.WriteFile(filepath.Join(root, tracked), []byte("committed"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", tracked}, {"commit", "-m", "track harness source"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %v %s", err, out)
		}
	}
	committed, err := repositoryFingerprint(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, tracked), []byte("modified source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if modified, err := repositoryFingerprint(ctx, root); err != nil || modified == committed {
		t.Fatal("ignored a tracked change inside the agent directory")
	}
}
