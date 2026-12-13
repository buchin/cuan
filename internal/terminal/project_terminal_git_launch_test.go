package terminal

import (
	"context"
	"os"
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
			args: append(gitOnly, "-c", projectTerminalMCPApproveAllArg, "-c", projectTerminalNetworkAccessArg),
			want: true,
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
