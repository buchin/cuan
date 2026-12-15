package terminal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The Git approvals are frozen into the Codex argv at launch, so the
// resolved argv is the only place that can prove a persistent session will
// be able to publish. These tests pin that proof.
func TestProjectTerminalGitLaunchApproved(t *testing.T) {
	var approved []string
	for _, tool := range projectTerminalGitTools {
		approved = append(approved, "-c", projectTerminalGitApprovalArg(tool))
	}
	gitOnly := append(append([]string{}, approved...), "-c", "developer_instructions="+strconv.Quote(projectTerminalGitInstructions))
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{
			name: "approvals granted",
			args: append(gitOnly, "-c", projectTerminalMCPApproveAllArg, "-c", projectTerminalNetworkAccessArg, "--add-dir", "/tmp/workspaces"),
			want: true,
		},
		{
			name: "approvals granted before writable roots existed",
			args: append(gitOnly, "-c", projectTerminalMCPApproveAllArg, "-c", projectTerminalNetworkAccessArg),
			want: false,
		},
		{
			name: "git approvals without terminal-wide MCP and network capability",
			args: gitOnly,
			want: false,
		},
		{name: "push-only launch", args: []string{projectTerminalGitApprovalArg("push_project_branch")}},
		{
			name: "legacy launch before approvals existed",
			args: []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"},
			want: false,
		},
		{
			name: "approvals for other tools only",
			args: []string{"-c", `mcp_servers.cuan-inspect.tools.get_project.approval_mode="approve"`},
			want: false,
		},
		{
			name: "empty argv",
			args: nil,
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := projectTerminalGitLaunchApproved(tc.args); got != tc.want {
				t.Fatalf("git launch approved = %v, want %v (args %v)", got, tc.want, tc.args)
			}
		})
	}
}

// Production 2026-12-14: an agent in the cuan terminal prepared a
// dev-based integration patch in a tool-created worktree, but the terminal
// could not access that worktree (Codex workspace-write only allowed its
// own checkout), so the result could not be committed or pushed. The
// launch must open the Cuan worktrees root and the main checkout.
func TestProjectTerminalWritableDirsCoverSiblingWorktreesAndMainCheckout(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main-checkout")
	worktree := filepath.Join(root, "terminal-workspaces", "abc123")
	for _, dir := range []string{main, worktree} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
	runGit(main, "init", "-b", "dev")
	runGit(main, "config", "user.email", "fixture@example.test")
	runGit(main, "config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(main, "README.md"), []byte("fixture\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(main, "add", "README.md")
	runGit(main, "commit", "-m", "initial")
	runGit(main, "worktree", "add", worktree, "-b", "cuan/terminal-fixture")

	dirs := projectTerminalWritableDirs(worktree)
	contains := func(want string) bool {
		for _, d := range dirs {
			if d == want {
				return true
			}
		}
		return false
	}
	resolvedRoot := root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		resolvedRoot = resolved
	}
	if !contains(filepath.Join(resolvedRoot, "terminal-workspaces")) {
		t.Fatalf("writable dirs %v missing worktrees root", dirs)
	}
	if !contains(filepath.Join(resolvedRoot, "main-checkout")) {
		t.Fatalf("writable dirs %v missing main checkout", dirs)
	}
	for _, d := range dirs {
		if d == worktree {
			t.Fatalf("writable dirs must not duplicate the workspace itself: %v", dirs)
		}
	}
}

func TestBuildProjectWorkerMetaRecordsGitCapability(t *testing.T) {
	payload := ProjectWorkerPayload{
		ProjectID: "proj-1",
		WorkDir:   "/tmp/work",
		AccountID: "acc-codex",
		Provider:  "codex",
	}
	withGit := buildProjectWorkerMeta(payload, "sess-1", true)
	if !withGit.GitEnabled {
		t.Fatal("worker meta lost the launch-time Git capability")
	}
	withoutGit := buildProjectWorkerMeta(payload, "sess-2", false)
	if withoutGit.GitEnabled {
		t.Fatal("worker meta claims Git approvals the launch never granted")
	}
}

func TestProjectSessionRecordsGitLaunchCapability(t *testing.T) {
	bin, home, workDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli := `#!/bin/sh
[ -t 0 ] && [ "$OPENAI_API_KEY" = "fixture-key" ] && [ -d "$CODEX_HOME" ] || exit 1
while read message; do printf 'processed: %s\n' "$message"; done
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(ManagerConfig{WorkspacesDir: workDir, DefaultShell: "/bin/sh"})
	t.Cleanup(func() { _ = manager.CloseAll() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	base := []string{"CUAN_AGENT_HARNESS=codex", "HOME=" + home, "OPENAI_API_KEY=fixture-key", "CUAN_AUTH_TOKEN=tok"}
	withGit, err := manager.GetOrCreateProjectSession(ctx, "git-capable", workDir, "", 80, 24,
		append(append([]string{}, base...), "CUAN_PROJECT_TERMINAL_GIT=1")...)
	if err != nil {
		t.Fatal(err)
	}
	if !withGit.LaunchGitEnabled() {
		t.Fatal("session launched with Git approvals does not record the capability")
	}

	withoutGit, err := manager.GetOrCreateProjectSession(ctx, "git-incapable", workDir, "", 80, 24, base...)
	if err != nil {
		t.Fatal(err)
	}
	if withoutGit.LaunchGitEnabled() {
		t.Fatal("session launched without Git approvals claims the capability")
	}
}
