package git

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Agent tooling writes its own state (.commandcode/, .agents/, .gemini/) inside
// whatever directory it runs in. A verification snapshot pinned at a commit whose
// .gitignore predates those entries would read as "changed" forever, permanently
// failing every read-only audit that uses it (production: a review task retried
// six times in 0.3s each because .commandcode/taste/taste.md appeared).
//
// Only *untracked* agent state may be ignored: a tracked .commandcode/skills
// file is real source at that commit, so changing or deleting it must fail.
func TestSnapshotHasForeignChanges(t *testing.T) {
	for _, tc := range []struct {
		name      string
		porcelain string
		want      bool
	}{
		{name: "clean snapshot", porcelain: "", want: false},
		{
			name:      "untracked agent taste state is not a source change",
			porcelain: "?? .commandcode/taste/taste.md\x00",
			want:      false,
		},
		{
			name:      "untracked agent skill state is not a source change",
			porcelain: "?? .gemini/settings.json\x00?? .agents/notes.md\x00",
			want:      false,
		},
		{
			name:      "tracked agent file modification is a real change",
			porcelain: " M .commandcode/skills/storyselling-email/SKILL.md\x00",
			want:      true,
		},
		{
			name:      "tracked agent file deletion is a real change",
			porcelain: " D .commandcode/skills/storyselling-email/SKILL.md\x00",
			want:      true,
		},
		{
			name:      "ordinary untracked file is a real change",
			porcelain: "?? scratch.txt\x00",
			want:      true,
		},
		{
			name:      "newline porcelain ignores untracked agent state",
			porcelain: "?? .agents/\n?? .gemini/config/\n?? .wrangler/state/\n",
			want:      false,
		},
		{
			name:      "newline porcelain keeps a real source change",
			porcelain: "?? .agents/\n M internal/server/inbox.go\n",
			want:      true,
		},
		{
			name:      "modified source is a real change",
			porcelain: " M internal/server/inbox.go\x00",
			want:      true,
		},
		{
			name:      "mixed agent noise and real change stays dirty",
			porcelain: "?? .commandcode/taste/taste.md\x00 M internal/server/inbox.go\x00",
			want:      true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := snapshotHasForeignChanges([]byte(tc.porcelain)); got != tc.want {
				t.Fatalf("snapshotHasForeignChanges=%v want %v (porcelain=%q)", got, tc.want, tc.porcelain)
			}
		})
	}
}

// End-to-end: validateVerificationSnapshot must accept a real snapshot whose
// only dirt is untracked agent tool state, and must still reject one with a
// tracked source change. This is the wiring assertion the unit table cannot make.
func TestValidateVerificationSnapshotIgnoresUntrackedAgentState(t *testing.T) {
	root := t.TempDir()
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run(root, "init", "-q", ".")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(root, "add", ".")
	run(root, "commit", "-qm", "init")

	c := NewClient()
	head, err := c.SnapshotHead(t.Context(), root)
	if err != nil {
		t.Fatalf("SnapshotHead: %v", err)
	}

	// Record the binding the validator expects, then dirty the tree with agent state.
	binding := verificationSnapshotBinding{Source: root, SourceCommit: head, TargetCommit: head}
	raw, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "cuan-verification.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".commandcode", "taste"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".commandcode", "taste", "taste.md"), []byte("# taste"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := c.validateVerificationSnapshot(t.Context(), root, binding); err != nil {
		t.Fatalf("untracked agent state must not invalidate the snapshot: %v", err)
	}

	// A real source change must still be rejected.
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.validateVerificationSnapshot(t.Context(), root, binding); err == nil {
		t.Fatal("a modified tracked file must still invalidate the snapshot")
	}
}

// TestWorktreeHasForeignChangesIgnoresAgentState pins the gate every publisher
// uses. Production: a verified attempt failed auto-deploy compliance only
// because the agent's own harness wrote untracked .agents/, .commandcode/ and
// .gemini/ config into the workspace; the committed source was clean.
func TestWorktreeHasForeignChangesIgnoresAgentState(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", ".")
	if err := os.WriteFile(filepath.Join(root, "cloke.php"), []byte("<?php"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "init")

	c := NewClient()
	dirty, err := c.WorktreeHasForeignChanges(t.Context(), root)
	if err != nil || dirty {
		t.Fatalf("clean committed tree: dirty=%v err=%v", dirty, err)
	}

	for _, dir := range []string{".agents", ".commandcode/taste", ".gemini/config"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "state.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirty, err = c.WorktreeHasForeignChanges(t.Context(), root)
	if err != nil {
		t.Fatalf("inspect tree with agent state: %v", err)
	}
	if dirty {
		t.Fatal("untracked agent harness state must not read as unfinished source work")
	}

	if err := os.WriteFile(filepath.Join(root, "scratch.txt"), []byte("real work"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirty, err = c.WorktreeHasForeignChanges(t.Context(), root)
	if err != nil || !dirty {
		t.Fatalf("ordinary untracked file must still read dirty: dirty=%v err=%v", dirty, err)
	}
}
