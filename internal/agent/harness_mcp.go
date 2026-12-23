package agent

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var commandCodeSettingsMu sync.Mutex

// ResolveCuanMCPBinary finds the executable to launch `cuan mcp`, preferring PATH
// ("cuan") or standard server install locations, falling back to "cuan".
func ResolveCuanMCPBinary() string {
	// A detached project worker is a runner binary, which cannot serve MCP.
	// Prefer the maintained server entry point on managed deployments.
	const managedServer = "/opt/cuan/current/bin/cuan-server"
	if info, err := os.Stat(managedServer); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
		return managedServer
	}
	if p, err := exec.LookPath("cuan"); err == nil && strings.TrimSpace(p) != "" {
		return p
	}
	candidates := []string{
		"/usr/local/bin/cuan",
		"/opt/cuan/current/bin/cuan",
		"/home/ubuntu/.local/bin/cuan",
		"/home/dev/.local/bin/cuan",
	}
	for _, cand := range candidates {
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && (fi.Mode()&0111 != 0) {
			return cand
		}
	}
	return "cuan"
}

// EnsureHarnessMCPConfig configures the cuan-inspect MCP server inside homeDir
// in the native config format for harness (agy, commandcode, opencode, claude,
// codex, grok), preserving existing provider/settings fields.
func EnsureHarnessMCPConfig(harness, homeDir, command string, args []string, extraEnv map[string]string) error {
	return EnsureHarnessMCPConfigNamed(harness, homeDir, "cuan-inspect", command, args, extraEnv)
}

// EnsureHarnessMCPConfigNamed configures a named Cuan MCP server without
// overwriting another session's tools in the same harness profile.
func EnsureHarnessMCPConfigNamed(harness, homeDir, serverName, command string, args []string, extraEnv map[string]string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	serverName = strings.TrimSpace(serverName)
	if serverName == "" {
		serverName = "cuan-inspect"
	}
	if strings.TrimSpace(command) == "" {
		command = "cuan"
	}
	if len(args) == 0 {
		args = []string{"mcp"}
	}

	norm := strings.ToLower(strings.TrimSpace(harness))
	switch norm {
	case "", "agy", "antigravity", "gemini":
		dirs := []string{
			filepath.Join(homeDir, ".gemini", "config"),
			filepath.Join(homeDir, ".gemini", "antigravity-cli"),
			filepath.Join(homeDir, ".config", "antigravity"),
		}
		for _, dir := range dirs {
			if err := upsertMCPServersJSON(filepath.Join(dir, "mcp_config.json"), serverName, buildStdioEntry(command, args, extraEnv, false)); err != nil {
				return err
			}
		}
		return nil

	case "commandcode":
		ccDir := filepath.Join(homeDir, ".commandcode")
		if err := upsertMCPServersJSON(filepath.Join(ccDir, "mcp.json"), serverName, buildStdioEntry(command, args, extraEnv, true)); err != nil {
			return err
		}
		return ensureCommandCodeAllowRule(filepath.Join(ccDir, "settings.json"), "mcp__"+serverName+"__*")

	case HarnessOpenCode:
		return upsertOpenCodeMCPConfig(OpenCodeConfigPath(homeDir), serverName, command, args, extraEnv)

	case HarnessClaude, "anthropic":
		return upsertMCPServersJSON(filepath.Join(homeDir, ".claude.json"), serverName, buildStdioEntry(command, args, extraEnv, false))

	case HarnessCodex, "openai":
		return upsertCodexMCPConfig(filepath.Join(homeDir, ".codex", "config.toml"), serverName, command, args, extraEnv)

	case HarnessGrok, "xai":
		return upsertMCPServersJSON(filepath.Join(homeDir, ".grok", "mcp.json"), serverName, buildStdioEntry(command, args, extraEnv, false))

	default:
		return nil
	}
}

// WriteStdioMCPConfigFile writes a standalone {"mcpServers":{...}} JSON file
// (used for per-turn --mcp-config overlays such as Claude chat turns).
func WriteStdioMCPConfigFile(path, serverName, command string, args []string, extraEnv map[string]string) error {
	return upsertMCPServersJSON(path, serverName, buildStdioEntry(command, args, extraEnv, false))
}

func buildStdioEntry(command string, args []string, extraEnv map[string]string, withTransport bool) map[string]any {
	entry := map[string]any{
		"command": command,
		"args":    append([]string{}, args...),
	}
	if withTransport {
		entry["transport"] = "stdio"
		entry["enabled"] = true
	}
	if len(extraEnv) > 0 {
		envCopy := make(map[string]string, len(extraEnv))
		for k, v := range extraEnv {
			if strings.TrimSpace(k) != "" {
				envCopy[k] = v
			}
		}
		if len(envCopy) > 0 {
			entry["env"] = envCopy
		}
	}
	return entry
}

func upsertMCPServersJSON(path, serverName string, entry map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	obj := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}
	servers, _ := obj["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[serverName] = entry
	obj["mcpServers"] = servers

	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func ensureCommandCodeAllowRule(settingsPath, rule string) error {
	commandCodeSettingsMu.Lock()
	defer commandCodeSettingsMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(settingsPath), 0700); err != nil {
		return err
	}
	obj, err := readCommandCodeSettings(settingsPath)
	if err != nil {
		return err
	}
	perms, _ := obj["permissions"].(map[string]any)
	if perms == nil {
		if _, exists := obj["permissions"]; exists {
			return errors.New("CommandCode settings permissions must be an object")
		}
		perms = map[string]any{}
	}
	var allowList []string
	hasRule := false
	if rawAllow, exists := perms["allow"]; exists {
		items, ok := rawAllow.([]any)
		if !ok {
			return errors.New("CommandCode settings permissions.allow must be an array")
		}
		for _, item := range items {
			if s, ok := item.(string); ok {
				allowList = append(allowList, s)
				if s == rule {
					hasRule = true
				}
			}
		}
	}
	if !hasRule {
		allowList = append(allowList, rule)
	} else {
		return nil
	}
	perms["allow"] = allowList
	obj["permissions"] = perms
	return writeCommandCodeSettings(settingsPath, obj)
}

func upsertOpenCodeMCPConfig(cfgPath, serverName, command string, args []string, extraEnv map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		return err
	}
	obj := map[string]any{}
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}
	mcpObj, _ := obj["mcp"].(map[string]any)
	if mcpObj == nil {
		mcpObj = map[string]any{}
	}
	servers, _ := mcpObj["servers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	cmdSlice := make([]string, 0, 1+len(args))
	cmdSlice = append(cmdSlice, command)
	cmdSlice = append(cmdSlice, args...)

	srvEntry := map[string]any{
		"type":    "local",
		"command": cmdSlice,
	}
	if len(extraEnv) > 0 {
		envCopy := make(map[string]string, len(extraEnv))
		for k, v := range extraEnv {
			if strings.TrimSpace(k) != "" {
				envCopy[k] = v
			}
		}
		if len(envCopy) > 0 {
			srvEntry["environment"] = envCopy
		}
	}
	servers[serverName] = srvEntry
	mcpObj["servers"] = servers
	obj["mcp"] = mcpObj

	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, append(data, '\n'), 0600)
}

func upsertCodexMCPConfig(cfgPath, serverName, command string, args []string, extraEnv map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		return err
	}
	existing := ""
	if raw, err := os.ReadFile(cfgPath); err == nil {
		existing = string(raw)
	}

	sectionHeader := "[mcp_servers." + serverName + "]"
	envSectionHeader := "[mcp_servers." + serverName + ".env]"

	var kept []string
	skipping := false
	for _, line := range strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if trimmed == sectionHeader || trimmed == envSectionHeader {
				skipping = true
				continue
			}
			skipping = false
		}
		if !skipping {
			kept = append(kept, line)
		}
	}

	body := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if body != "" {
		body += "\n\n"
	}

	var b strings.Builder
	b.WriteString(body)
	b.WriteString(sectionHeader)
	b.WriteString("\ncommand = ")
	b.WriteString(strconv.Quote(command))
	b.WriteString("\nargs = [")
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Quote(a))
	}
	b.WriteString("]\n")
	if len(extraEnv) > 0 {
		keys := make([]string, 0, len(extraEnv))
		for k := range extraEnv {
			if strings.TrimSpace(k) != "" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			b.WriteString(envSectionHeader)
			b.WriteString("\n")
			for _, k := range keys {
				b.WriteString(k)
				b.WriteString(" = ")
				b.WriteString(strconv.Quote(extraEnv[k]))
				b.WriteString("\n")
			}
		}
	}
	return os.WriteFile(cfgPath, []byte(b.String()), 0600)
}
