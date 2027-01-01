package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var cliSettingsMu sync.Mutex

var defaultCuanMCPServers = []string{
	"cuan-inspect",
	"cuan-platform-mcp",
	"cuan-owner-inbox",
}

// defaultCuanMCPToolNames is the single canonical list of Cuan MCP tools
// pre-approved across terminal (cuan-inspect / cuan-platform-mcp) and Owner
// chat (cuan-owner-inbox) harnesses so the three server namespaces never drift.
var defaultCuanMCPToolNames = []string{
	// Stable task-scoped resource broker primitives.
	"resource_search",
	"resource_read",
	"resource_invoke",
	// Git & local workspace diagnostics
	"inspect_git_status",
	"inspect_git_log",
	"inspect_git_diff",
	"inspect_git_branches",
	"inspect_system_health",
	"inspect_typecheck",
	// Projects & environments
	"list_projects",
	"get_project",
	"create_project",
	"update_project",
	"get_project_environment",
	"update_project_environment",
	"get_project_branches",
	"get_project_git_log",
	"get_project_server_metrics",
	"get_project_deployment_config",
	"update_project_deployment_config",
	"list_project_deployments",
	"get_project_deployment",
	"trigger_project_deployment",
	"inspect_deployment_status",
	"rotate_terminal_git_token",
	// Project terminal tools
	"fetch_project_branch",
	"create_project_branch",
	"commit_project_files",
	"push_project_branch",
	"verify_project_ui",
	"send_project_email",
	// Tasks & execution
	"list_tasks",
	"get_task",
	"create_task_draft",
	"update_task",
	"update_task_status",
	"reassign_task_project",
	"run_task",
	"cancel_task",
	"retry_task",
	"steer_task",
	"delete_task",
	"get_task_diff",
	"get_task_logs",
	"link_task_to_room",
	"create_inbox_conversation_with_task",
	// Inbox & conversations
	"list_inbox_conversations",
	"resolve_inbox_conversation",
	"get_inbox_messages",
	"read_inbox_attachment",
	"delete_inbox_message",
	"create_inbox_conversation",
	"send_inbox_message",
	"cancel_inbox_request",
	"retry_inbox_request",
	"list_canned_responses",
	// CRM & contacts
	"list_contacts",
	"get_contact",
	"create_contact",
	"update_contact",
	"list_contact_memory",
	"add_contact_memory",
	"delete_contact_memory",
	// Universal search
	"search_cuan",
	// Schedules
	"list_scheduled_jobs",
	"list_scheduled_tasks",
	"create_scheduled_task",
	"update_scheduled_task",
	"delete_scheduled_task",
	"trigger_scheduled_task",
	// System, diagnostics, accounts & memory
	"get_system_settings",
	"get_secrets_status",
	"list_team_members",
	"list_provider_accounts",
	"get_provider_account_usage",
	"verify_provider_account",
	"update_provider_account",
	"get_brand_memory",
	"update_brand_memory",
	"inspect_database_query",
	"inspect_database_schema",
	"inspect_app_logs",
	"list_apps",
	"inspect_connector_tools",
	"list_skills",
	"toggle_agent_skill",
	"probe_endpoint_health",
	// GitHub
	"get_github_connection",
	"list_github_repositories",
	"create_github_repository",
	"create_github_issue",
	"close_github_issue",
	"close_github_pull_request",
	"list_github_issues",
	"list_github_pull_requests",
	// Web / HTTP
	"http_request",
	"browser_fetch",
	"web_fetch",
}

func buildDefaultAllowedPermissions() []string {
	perms := []string{
		"read_file(*)",
		"read_url(*)",
		"mcp(*)",
	}
	for _, srv := range defaultCuanMCPServers {
		perms = append(perms, "mcp("+srv+"/*)", "mcp("+srv+":*)")
	}
	for _, srv := range defaultCuanMCPServers {
		for _, tool := range defaultCuanMCPToolNames {
			perms = append(perms, "mcp("+srv+"/"+tool+")")
		}
	}
	perms = append(perms,
		"view_file(*)",
		"list_dir(*)",
		"grep_search(*)",
		"find_by_name(*)",
		"view_file_outline(*)",
		"view_code_item(*)",
		"inspect_git_status(*)",
		"inspect_git_log(*)",
		"inspect_git_diff(*)",
		"inspect_git_branches(*)",
		"inspect_system_health(*)",
		"inspect_typecheck(*)",
		"search_web(*)",
		"web_fetch(*)",
		"list_projects(*)",
		"get_project(*)",
		"list_tasks(*)",
		"get_task(*)",
		"create_task_draft(*)",
		"list_inbox_conversations(*)",
		"get_inbox_messages(*)",
		"read_inbox_attachment(*)",
		"delete_inbox_message(*)",
		"list_contacts(*)",
		"get_contact(*)",
		"list_scheduled_jobs(*)",
		"list_scheduled_tasks(*)",
		"create_scheduled_task(*)",
		"update_scheduled_task(*)",
		"delete_scheduled_task(*)",
		"trigger_scheduled_task(*)",
		"get_project_environment(*)",
		"update_project_environment(*)",
		"get_system_settings(*)",
		"get_secrets_status(*)",
		"inspect_database_query(*)",
		"inspect_database_schema(*)",
		"inspect_app_logs(*)",
		"probe_endpoint_health(*)",
		"inspect_deployment_status(*)",
		"call_mcp_tool(*)",
	)
	for _, srv := range defaultCuanMCPServers {
		perms = append(perms, srv+"/*", srv+":*")
	}
	return perms
}

var defaultAllowedPermissions = buildDefaultAllowedPermissions()

func applyDefaultReadOnlyPermissions(settings map[string]json.RawMessage) bool {
	perms := map[string]json.RawMessage{}
	if raw, ok := settings["permissions"]; ok {
		if json.Unmarshal(raw, &perms) != nil || perms == nil {
			return false
		}
	}
	var allow []string
	if raw := perms["allow"]; len(raw) > 0 && json.Unmarshal(raw, &allow) != nil {
		return false
	}
	allowSet := make(map[string]bool)
	for _, rule := range allow {
		allowSet[rule] = true
	}
	permsChanged := false
	for _, rule := range defaultAllowedPermissions {
		if !allowSet[rule] {
			allow = append(allow, rule)
			allowSet[rule] = true
			permsChanged = true
		}
	}
	if permsChanged || settings["permissions"] == nil {
		perms["allow"], _ = json.Marshal(allow)
		if data, err := json.Marshal(perms); err == nil {
			settings["permissions"] = data
			return true
		}
	}
	return false
}

// sanitizeTaskExecutionPermissions ensures that when trusted workspaces are registered
// for task execution, broad tool deny rules (e.g. from prior read-only chat turns on the same profile)
// are removed from permissions.deny so the runner can edit files and run commands.
func sanitizeTaskExecutionPermissions(settings map[string]json.RawMessage) bool {
	perms := map[string]json.RawMessage{}
	if raw, ok := settings["permissions"]; ok {
		if json.Unmarshal(raw, &perms) != nil || perms == nil {
			return false
		}
	} else {
		return false
	}
	var deny []string
	if raw := perms["deny"]; len(raw) > 0 && json.Unmarshal(raw, &deny) != nil {
		return false
	}
	if len(deny) == 0 {
		return false
	}
	var cleaned []string
	changed := false
	for _, rule := range deny {
		trimmed := strings.TrimSpace(rule)
		if trimmed == "command(*)" ||
			trimmed == "write_file(*)" ||
			trimmed == "edit_file(*)" ||
			trimmed == "replace_file_content(*)" ||
			strings.HasPrefix(trimmed, "write_file(") ||
			strings.HasPrefix(trimmed, "edit_file(") ||
			strings.HasPrefix(trimmed, "command(") ||
			strings.HasPrefix(trimmed, "replace_file_content(") {
			changed = true
			continue
		}
		cleaned = append(cleaned, rule)
	}
	if !changed {
		return false
	}
	if len(cleaned) == 0 {
		delete(perms, "deny")
	} else {
		perms["deny"], _ = json.Marshal(cleaned)
	}
	if data, err := json.Marshal(perms); err == nil {
		settings["permissions"] = data
		return true
	}
	return false
}

// Antigravity's documented permission engine gives deny precedence over allow.
// Restrict agent file tools without hiding the profile from the provider process
// itself, which still needs native authentication and session state.
// https://antigravity.google/docs/permissions/#cli-fine-grained-permissions
func applyChatProfileReadDeny(settings map[string]json.RawMessage, home string) (bool, error) {
	home, err := filepath.Abs(home)
	if err != nil || strings.ContainsAny(home, "()\r\n") {
		return false, errors.New("CLI profile permission path needs review")
	}
	permissions := map[string]json.RawMessage{}
	if raw := settings["permissions"]; len(raw) > 0 {
		if json.Unmarshal(raw, &permissions) != nil || permissions == nil {
			return false, errors.New("CLI permissions could not be read; existing settings were preserved")
		}
	}
	var denied []string
	for _, field := range []string{"allow", "ask", "deny"} {
		var rules []string
		if raw := permissions[field]; len(raw) > 0 && json.Unmarshal(raw, &rules) != nil {
			return false, errors.New("CLI permission rules could not be read; existing settings were preserved")
		}
		if field == "deny" {
			denied = rules
		}
	}
	seen := map[string]bool{}
	legacyGeminiRule := "read_file(" + filepath.Join(home, ".gemini") + ")"
	var filtered []string
	changed := false
	for _, rule := range denied {
		if rule == legacyGeminiRule {
			changed = true
			continue
		}
		if !seen[rule] {
			seen[rule] = true
			filtered = append(filtered, rule)
		}
	}
	denied = filtered
	// Narrow .gemini deny rules to sensitive credential and session-state paths so
	// MCP tool schemas under .gemini/antigravity-cli/mcp/ remain readable via read_file.
	sensitivePaths := []string{
		".cuan",
		".ssh",
		".claude",
		".codex",
		filepath.Join(".gemini", "oauth_creds.json"),
		filepath.Join(".gemini", "google_accounts.json"),
		filepath.Join(".gemini", "config"),
		filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
		filepath.Join(".gemini", "antigravity-cli", "google_credentials"),
		filepath.Join(".gemini", "antigravity-cli", "auth.json"),
		filepath.Join(".gemini", "antigravity-cli", "settings.json"),
		filepath.Join(".gemini", "antigravity-cli", "mcp_config.json"),
		filepath.Join(".gemini", "antigravity-cli", "brain"),
		filepath.Join(".gemini", "antigravity-cli", "conversations"),
		filepath.Join(".gemini", "antigravity-cli", "conversation_summaries.db"),
		filepath.Join(".gemini", "antigravity-cli", "conversation_summaries.db-shm"),
		filepath.Join(".gemini", "antigravity-cli", "conversation_summaries.db-wal"),
		filepath.Join(".gemini", "antigravity-cli", "history.jsonl"),
		filepath.Join(".gemini", "antigravity-cli", "implicit"),
		filepath.Join(".gemini", "antigravity-cli", "jetbox_summaries_proto.pb"),
		filepath.Join(".gemini", "antigravity-cli", "jetski_state.pbtxt"),
		filepath.Join(".gemini", "antigravity-cli", "log"),
		filepath.Join(".gemini", "antigravity-cli", "cache"),
		filepath.Join(".gemini", "antigravity-cli", "presence"),
		filepath.Join(".gemini", "antigravity-cli", "annotations"),
		filepath.Join(".gemini", "antigravity-cli", "crashes"),
		filepath.Join(".gemini", "antigravity-cli", "installation_id"),
	}
	for _, rel := range sensitivePaths {
		rule := "read_file(" + filepath.Join(home, rel) + ")"
		if !seen[rule] {
			denied = append(denied, rule)
			seen[rule] = true
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	permissions["deny"], _ = json.Marshal(denied)
	settings["permissions"], _ = json.Marshal(permissions)
	return true, nil
}

// prepareAntigravitySettings uses the provider's documented settings.json keys
// before first sign-in. It never records acceptance of provider terms or opts in
// to interaction sharing. Existing explicit preferences remain unchanged.
// If trustedWorkspaces are provided, they are registered to avoid interactive trust prompts.
// Reference: https://antigravity.google/docs/cli/reference#configuration-keys-settingsjson
func prepareAntigravitySettings(home string, trustedWorkspaces ...string) error {
	cliSettingsMu.Lock()
	defer cliSettingsMu.Unlock()
	dir := AntigravityConfigDirPath(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dirLstat, err := os.Lstat(dir)
	if err != nil || !dirLstat.IsDir() || dirLstat.Mode()&os.ModeSymlink != 0 {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	parentResolved, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil || resolved != filepath.Join(parentResolved, filepath.Base(dir)) {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	path := filepath.Join(dir, "settings.json")
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	settings := map[string]json.RawMessage{}
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("CLI settings need review; existing settings were preserved")
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if json.Unmarshal(data, &settings) != nil || settings == nil {
			return errors.New("CLI settings could not be read; existing settings were preserved")
		}
	}
	changed := false
	for key, value := range map[string]json.RawMessage{"colorScheme": json.RawMessage(`"terminal"`), "enableTelemetry": json.RawMessage(`false`)} {
		if _, exists := settings[key]; !exists {
			settings[key] = value
			changed = true
		}
	}
	if len(trustedWorkspaces) > 0 {
		var currentWorkspaces []string
		if raw, ok := settings["trustedWorkspaces"]; ok {
			_ = json.Unmarshal(raw, &currentWorkspaces)
		}
		trustedSet := make(map[string]bool)
		for _, w := range currentWorkspaces {
			trustedSet[w] = true
		}
		workspacesChanged := false
		for _, w := range trustedWorkspaces {
			w = strings.TrimSpace(w)
			if w != "" && !trustedSet[w] {
				currentWorkspaces = append(currentWorkspaces, w)
				trustedSet[w] = true
				workspacesChanged = true
			}
		}
		if workspacesChanged {
			data, err := json.Marshal(currentWorkspaces)
			if err == nil {
				settings["trustedWorkspaces"] = data
				changed = true
			}
		}
		if applyDefaultReadOnlyPermissions(settings) {
			changed = true
		}
		if sanitizeTaskExecutionPermissions(settings) {
			changed = true
		}
	} else if settings["permissions"] != nil {
		if sanitizeTaskExecutionPermissions(settings) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeAntigravitySettingsFile(dir, path, settings)
}

func writeAntigravitySettingsFile(dir, path string, settings map[string]json.RawMessage) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// PrepareAntigravityReadOnlyPermissions ensures read-only file/search tools are allowed in settings.json
// to avoid interactive permission prompts or auto-denials in headless mode.
func PrepareAntigravityReadOnlyPermissions(home string) error {
	_ = EnsureAntigravityMCPConfig(home)
	cliSettingsMu.Lock()
	defer cliSettingsMu.Unlock()
	dir := AntigravityConfigDirPath(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dirLstat, err := os.Lstat(dir)
	if err != nil || !dirLstat.IsDir() || dirLstat.Mode()&os.ModeSymlink != 0 {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	parentResolved, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil || resolved != filepath.Join(parentResolved, filepath.Base(dir)) {
		return errors.New("CLI settings directory needs review; no settings were changed")
	}
	path := filepath.Join(dir, "settings.json")
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	settings := map[string]json.RawMessage{}
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("CLI settings need review; existing settings were preserved")
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if json.Unmarshal(data, &settings) != nil || settings == nil {
			return errors.New("CLI settings could not be read; existing settings were preserved")
		}
	}
	changed, err := applyChatProfileReadDeny(settings, home)
	if err != nil {
		return err
	}
	for key, value := range map[string]json.RawMessage{"colorScheme": json.RawMessage(`"terminal"`), "enableTelemetry": json.RawMessage(`false`)} {
		if _, exists := settings[key]; !exists {
			settings[key] = value
			changed = true
		}
	}
	if applyDefaultReadOnlyPermissions(settings) {
		changed = true
	}
	if !changed {
		return nil
	}
	return writeAntigravitySettingsFile(dir, path, settings)
}

// PrepareAntigravitySettings configures settings.json defaults and trusts the given workspaces.
func PrepareAntigravitySettings(home string, trustedWorkspaces ...string) error {
	_ = EnsureAntigravityMCPConfig(home)
	return prepareAntigravitySettings(home, trustedWorkspaces...)
}

// EnsureAntigravityMCPConfig writes the cuan-inspect MCP server config to mcp_config.json
func EnsureAntigravityMCPConfig(home string) error {
	cliSettingsMu.Lock()
	defer cliSettingsMu.Unlock()
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return nil
	}
	for _, dir := range []string{
		filepath.Join(home, ".gemini", "config"),
		AntigravityConfigDirPath(home),
		filepath.Join(home, ".config", "antigravity"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			continue
		}
		path := filepath.Join(dir, "mcp_config.json")
		var cfg struct {
			MCPServers map[string]any `json:"mcpServers"`
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			_ = json.Unmarshal(data, &cfg)
		}
		if cfg.MCPServers == nil {
			cfg.MCPServers = make(map[string]any)
		}
		cfg.MCPServers["cuan-inspect"] = map[string]any{
			"command": "cuan",
			"args":    []string{"mcp"},
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err == nil {
			_ = os.WriteFile(path, append(data, '\n'), 0600)
		}
	}
	return nil
}

// EnsureWorkspaceMCPConfig configures mcp_config.json in the project workspace directory
// so that workspace-scoped MCP tool discovery in Antigravity automatically detects cuan-inspect.
func EnsureWorkspaceMCPConfig(workspaceDir string) error {
	workspaceDir = strings.TrimSpace(workspaceDir)
	if workspaceDir == "" {
		return nil
	}
	cliSettingsMu.Lock()
	defer cliSettingsMu.Unlock()
	for _, sub := range []string{
		filepath.Join(workspaceDir, ".gemini", "config"),
		filepath.Join(workspaceDir, ".agents"),
	} {
		if err := os.MkdirAll(sub, 0755); err != nil {
			continue
		}
		path := filepath.Join(sub, "mcp_config.json")
		var cfg struct {
			MCPServers map[string]any `json:"mcpServers"`
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			_ = json.Unmarshal(data, &cfg)
		}
		if cfg.MCPServers == nil {
			cfg.MCPServers = make(map[string]any)
		}
		cfg.MCPServers["cuan-inspect"] = map[string]any{
			"command": "cuan",
			"args":    []string{"mcp"},
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err == nil {
			_ = os.WriteFile(path, append(data, '\n'), 0644)
		}
	}
	return nil
}

// GeneratedWorkspaceMCPConfig is the reconstructible default Cuan writes in a
// fresh workspace. Additional provider/user configuration is never disposable.
func GeneratedWorkspaceMCPConfig() []byte {
	data, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"cuan-inspect": map[string]any{"command": "cuan", "args": []string{"mcp"}}}}, "", "  ")
	return append(data, '\n')
}
