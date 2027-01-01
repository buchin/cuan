package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CodexModelArgs keeps Auto on the provider's default model.
func CodexModelArgs(model string) []string {
	model = strings.TrimSpace(model)
	if model == "" || model == "default" || model == "auto" {
		return nil
	}
	return []string{"--model", model}
}

// CodexReasoningEffort applies the account's choice only to its preferred
// model. Fallback models have their own supported effort and defaults.
func (a *ProviderAccount) CodexReasoningEffort(model string) string {
	if a.IsCodexSubscription() && model != "" && model == a.ModelID {
		return a.ReasoningEffort
	}
	return ""
}

func CodexReasoningArgs(effort string) []string {
	if effort == "" {
		return nil
	}
	return []string{"-c", "model_reasoning_effort=" + strconv.Quote(effort)}
}

// CodexMCPArgs binds MCP to this invocation. Capability values travel in
// the child environment, so concurrent sessions never write them into the
// shared account config or expose them in process arguments.
func CodexMCPArgs(command string, args []string, envKeys []string) []string {
	return CodexMCPServerArgs("cuan-inspect", command, args, envKeys)
}

// CodexMCPServerArgs binds a named MCP server to this invocation. Inbox chat
// uses a distinct name so an inherited task-scoped cuan-inspect server cannot
// shadow the Owner-authenticated Inbox toolset.
func CodexMCPServerArgs(serverName, command string, args []string, envKeys []string) []string {
	serverName = strings.TrimSpace(serverName)
	if serverName == "" {
		serverName = "cuan-inspect"
	}
	quoteList := func(values []string) string {
		quoted := make([]string, 0, len(values))
		for _, value := range values {
			quoted = append(quoted, strconv.Quote(value))
		}
		return "[" + strings.Join(quoted, ",") + "]"
	}
	keys := append([]string(nil), envKeys...)
	sort.Strings(keys)
	return []string{
		"-c", "mcp_servers." + serverName + ".command=" + strconv.Quote(command),
		"-c", "mcp_servers." + serverName + ".args=" + quoteList(args),
		"-c", "mcp_servers." + serverName + ".env_vars=" + quoteList(keys),
		"-c", "mcp_servers." + serverName + `.default_tools_approval_mode="approve"`,
	}
}

// CodexAPIConnection reads only credentials persisted on the selected account.
func (a *ProviderAccount) CodexAPIConnection() (key, endpoint string, err error) {
	if a == nil || a.EncryptedAPIKey == "" {
		return "", "", nil
	}
	key, err = DecryptCredential(a.EncryptedAPIKey)
	return key, strings.TrimRight(strings.TrimSpace(a.BaseURL), "/"), err
}

// CodexFileAuthArgs confines credential lookup to the selected CODEX_HOME.
func CodexFileAuthArgs() []string {
	return []string{"-c", `cli_auth_credentials_store="file"`}
}

// CodexInteractiveArgs lets Cuan's interactive terminals work inside their
// workspace without prompting for elevated commands. Disable paste burst so
// the separate Enter keypress submits browser input.
func CodexInteractiveArgs() []string {
	args := []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}
	args = append(args, CodexFileAuthArgs()...)
	return append(args, "-c", "tui.disable_paste_burst=true")
}

// CodexAutonomousArgs disables interactive TUI user-input prompts so
// headless background tasks never freeze waiting for someone in Terminal.
// Genuine PO questions must be reported via report_current_task (blocked).
func CodexAutonomousArgs() []string {
	return []string{
		"-c", "features.default_mode_request_user_input=false",
		"-c", "tools.experimental_request_user_input.enabled=false",
	}
}

// CodexWorkspaceTrustArgs scopes trust to this launch of a Cuan workspace.
// Leave consent to the user when trust also activates repository-controlled
// configuration. In particular, linked worktrees can load the main checkout.
func CodexWorkspaceTrustArgs(workspace string) []string {
	if !filepath.IsAbs(workspace) {
		return nil
	}
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil || workspace == string(filepath.Separator) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	cmd.Dir = workspace
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	metadata, err := cmd.Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(metadata)), "\n")
	if len(lines) != 2 {
		return nil
	}
	worktreeRoot := filepath.Clean(lines[0])
	checkout := filepath.Clean(filepath.Dir(lines[1]))
	rel, err := filepath.Rel(worktreeRoot, workspace)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	// Only repository configuration can affect this workspace's trust. Global
	// markers in a temporary root (for example /tmp/.codex) are unrelated to
	// the checked-out project and must not suppress the scoped decision.
	for dir := workspace; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".codex")); !os.IsNotExist(err) {
			return nil
		}
		if dir == worktreeRoot {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
	}
	if checkout != worktreeRoot {
		if _, err := os.Lstat(filepath.Join(checkout, ".codex")); !os.IsNotExist(err) {
			return nil
		}
	}
	return []string{"-c", "projects={" + strconv.Quote(workspace) + `={trust_level="trusted"}}`}
}

// CodexHome pins Codex to the selected account instead of the service's profile.
func CodexHome(profileHome string) string { return filepath.Join(profileHome, ".codex") }

// PrepareCodexHome creates the explicit profile directory expected by Codex.
func PrepareCodexHome(profileHome string) (string, error) {
	home := CodexHome(profileHome)
	return home, os.MkdirAll(home, 0700)
}

// CodexResponsesArgs selects an API-key route without invoking login.
func CodexResponsesArgs(endpoint string) []string {
	if endpoint == "" {
		endpoint = "https://api.openai.com/v1"
	}
	return []string{
		"-c", `model_provider="cuan_responses"`,
		"-c", `model_providers.cuan_responses.name="Cuan"`,
		"-c", `model_providers.cuan_responses.env_key="OPENAI_API_KEY"`,
		"-c", `model_providers.cuan_responses.wire_api="responses"`,
		"-c", `model_providers.cuan_responses.requires_openai_auth=false`,
		"-c", "model_providers.cuan_responses.base_url=" + strconv.Quote(endpoint),
	}
}
