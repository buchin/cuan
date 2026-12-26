package terminal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

func TestProjectTerminalUsesAutomaticallyAssignedCodexProfile(t *testing.T) {
	bin := t.TempDir()
	expectedBinary := writeFakeCLI(t, bin, "codex")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	home := t.TempDir()
	executable, args, env := ResolveProjectTerminalExecutable(t.TempDir(), "", []string{
		"CUAN_AGENT_HARNESS=openai",
		"CUAN_AGENT_MODEL=chosen-model",
		"CUAN_CODEX_REASONING_EFFORT=medium",
		"HOME=" + home,
		"CODEX_HOME=/other-account",
		"OPENAI_API_KEY=fixture-key",
		"CUAN_AUTH_TOKEN=fixture-mcp-token",
		"CUAN_PROJECT_TERMINAL_ID=fixture-project",
		"CUAN_PROJECT_TERMINAL_GIT=1",
	})
	if executable != expectedBinary || !strings.Contains(strings.Join(args, " "), `--model chosen-model -c model_reasoning_effort="medium"`) {
		t.Fatalf("expected interactive Codex on assigned model, got %q %v", executable, args)
	}
	if !slices.Contains(env, "CODEX_HOME="+agent.CodexHome(home)) || slices.Contains(env, "CODEX_HOME=/other-account") {
		t.Fatalf("incorrect Codex home: %v", env)
	}
	for _, tool := range []string{"create_project_branch", "commit_project_files", "push_project_branch", "fetch_project_branch", "get_github_connection"} {
		if !slices.Contains(args, "mcp_servers.cuan-inspect.tools."+tool+".approval_mode=\"approve\"") {
			t.Fatalf("authorized project tool %s would prompt in a non-prompting session", tool)
		}
	}
	if !slices.Contains(args, projectTerminalMCPApproveAllArg) {
		t.Fatalf("non-Git cuan-inspect tools would prompt in a non-prompting session: %v", args)
	}
	if !slices.Contains(args, projectTerminalNetworkAccessArg) {
		t.Fatalf("sandbox network stayed disabled for the Owner terminal: %v", args)
	}
	delegated := codexProjectTerminalEnv(env)
	if delegated["OPENAI_API_KEY"] != "fixture-key" || delegated["CUAN_AUTH_TOKEN"] != "fixture-mcp-token" {
		t.Fatal("project credentials would be filtered by the PTY")
	}
	if _, err := os.Stat(filepath.Join(agent.CodexHome(home), "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("launch must not persist the MCP token: %v", err)
	}
}

// Without the server-granted Git flag the terminal must stay in the locked
// down launch: no sandbox network, no writable sibling worktree roots, and no
// per-tool Git approvals. Cuan's MCP server enforces authorization server-side,
// so agent.CodexMCPServerArgs may pre-approve cuan-inspect under never-prompt.
func TestCodexProjectTerminalWithoutGitFlagStaysLockedDown(t *testing.T) {
	bin := t.TempDir()
	writeFakeCLI(t, bin, "codex")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	home := t.TempDir()
	_, args, _ := ResolveProjectTerminalExecutable(t.TempDir(), "", []string{
		"CUAN_AGENT_HARNESS=codex",
		"HOME=" + home,
		"OPENAI_API_KEY=fixture-key",
		"CUAN_AUTH_TOKEN=fixture-mcp-token",
		"CUAN_PROJECT_TERMINAL_ID=fixture-project",
		"CUAN_PROJECT_TERMINAL_GIT=0",
	})
	if slices.Contains(args, projectTerminalNetworkAccessArg) {
		t.Fatalf("sandbox network opened in a locked-down launch: %v", args)
	}
	if slices.Contains(args, "--add-dir") {
		t.Fatalf("writable sibling worktree roots leaked into a locked-down launch: %v", args)
	}
	for _, tool := range projectTerminalGitTools {
		if slices.Contains(args, projectTerminalGitApprovalArg(tool)) {
			t.Fatalf("Git tool approval %s leaked into a locked-down launch: %v", tool, args)
		}
	}
	if projectTerminalGitLaunchApproved(args) {
		t.Fatalf("locked-down launch reads as capability-complete: %v", args)
	}
}

func TestCodexProjectTerminalKeepsInteractiveSessionOnReconnect(t *testing.T) {
	bin, home, workDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli := `#!/bin/sh
[ -t 0 ] && [ "$OPENAI_API_KEY" = "fixture-key" ] && [ -d "$CODEX_HOME" ] || exit 1
[ "$1" = "--sandbox" ] && [ "$2" = "workspace-write" ] &&
[ "$3" = "--ask-for-approval" ] && [ "$4" = "never" ] || exit 1
while read message; do printf 'processed: %s\n' "$message"; done
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(ManagerConfig{WorkspacesDir: workDir, DefaultShell: "/bin/sh"})
	t.Cleanup(func() { _ = manager.CloseAll() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	env := []string{"CUAN_AGENT_HARNESS=codex", "HOME=" + home, "OPENAI_API_KEY=fixture-key"}
	session, err := manager.GetOrCreateProjectSession(ctx, "codex-reconnect", workDir, "", 80, 24, env...)
	if err != nil {
		t.Fatal(err)
	}
	send := func(client, input string) []byte {
		t.Helper()
		sub, history, err := session.Subscribe(client, ModeInteractive)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Unsubscribe(client)
		if _, err := session.WriteInput(client, []byte(input+"\n")); err != nil {
			t.Fatal(err)
		}
		var output strings.Builder
		for !strings.Contains(output.String(), "processed: "+input) {
			select {
			case chunk := <-sub.SendChan:
				output.Write(chunk)
			case <-ctx.Done():
				t.Fatalf("Codex PTY did not process %q: %s", input, output.String())
			}
		}
		return history
	}
	send("client-1", "initial turn")
	reconnected, err := manager.GetOrCreateProjectSession(ctx, "codex-reconnect", workDir, "", 80, 24, env...)
	if err != nil || reconnected != session {
		t.Fatalf("project terminal started a different process: %v", err)
	}
	if history := send("client-2", "follow-up"); !strings.Contains(string(history), "processed: initial turn") {
		t.Fatalf("reconnect lost Codex terminal output: %s", history)
	}
}

func TestProjectTerminalBrowserEnvironmentUsesPlatformPaths(t *testing.T) {
	input := []string{
		"HOME=/private-ai-profile",
		"CUAN_BROWSER_MODULE=/untrusted-project-module",
		"PLAYWRIGHT_BROWSERS_PATH=/private-ai-profile/browser-cache",
	}
	env := projectTerminalBrowserEnvironment(input, map[string]string{
		"CUAN_BROWSER_MODULE":      "/platform/playwright-core",
		"PLAYWRIGHT_BROWSERS_PATH": "/platform/ms-playwright",
	})
	env = SanitizeEnvironment(env, "project-term-fixture", t.TempDir())
	for _, want := range []string{
		"HOME=/private-ai-profile",
		"CUAN_BROWSER_MODULE=/platform/playwright-core",
		"PLAYWRIGHT_BROWSERS_PATH=/platform/ms-playwright",
	} {
		if !slices.Contains(env, want) {
			t.Fatalf("missing PTY environment entry %q", want)
		}
	}
	for _, entry := range env {
		if strings.Contains(entry, "untrusted-project-module") || strings.Contains(entry, "private-ai-profile/browser-cache") {
			t.Fatal("project replaced a platform browser path")
		}
	}
}
