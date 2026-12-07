package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	codexCatalogFileName = "codex-model-catalog.json"
)

// ClaudeCustomAPIKeyMask returns the last 20 characters of the key used by Claude Code
// to recognize pre-approved custom API keys in .claude.json.
func ClaudeCustomAPIKeyMask(apiKey string) string {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return ""
	}
	runes := []rune(key)
	if len(runes) <= 20 {
		return key
	}
	return string(runes[len(runes)-20:])
}

// EnsureClaudeCustomConfig pre-approves the custom API key fingerprint in ~/.claude.json
// and ensures connectors are disabled so Claude Code doesn't stall on first run.
func EnsureClaudeCustomConfig(homeDir, apiKey string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	mask := ClaudeCustomAPIKeyMask(apiKey)
	if mask != "" {
		globalConfig := filepath.Join(homeDir, ".claude.json")
		if err := approveClaudeCustomKey(globalConfig, mask); err != nil {
			return fmt.Errorf("approve claude custom key: %w", err)
		}
	}

	claudeDir := filepath.Join(homeDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		return err
	}
	settingsPath := filepath.Join(claudeDir, "settings.json")
	return mergeJSONFile(settingsPath, map[string]any{
		"theme":                     "dark",
		"disableClaudeAiConnectors": true,
	})
}

func approveClaudeCustomKey(path, mask string) error {
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	obj := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}

	responses, _ := obj["customApiKeyResponses"].(map[string]any)
	if responses == nil {
		responses = map[string]any{}
	}
	approved, _ := responses["approved"].([]any)
	found := false
	for _, v := range approved {
		if s, ok := v.(string); ok && s == mask {
			found = true
			break
		}
	}
	if !found {
		approved = append(approved, mask)
	}
	responses["approved"] = approved
	obj["customApiKeyResponses"] = responses

	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func mergeJSONFile(path string, fields map[string]any) error {
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	obj := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}
	for k, v := range fields {
		obj[k] = v
	}
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// EnsureCodexCustomConfig materializes ~/.codex/config.toml and codex-model-catalog.json
// pointing Codex CLI to a custom API provider endpoint.
func EnsureCodexCustomConfig(homeDir, apiKey, baseURL, model string, contextWindow int) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	codexDir := filepath.Join(homeDir, ".codex")
	if err := os.MkdirAll(codexDir, 0700); err != nil {
		return err
	}

	if model == "" {
		model = "gpt-4o"
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	if contextWindow <= 0 {
		contextWindow = 128000
	}

	// Write model catalog JSON
	catalogPath := filepath.Join(codexDir, codexCatalogFileName)
	catalogEntry := map[string]any{
		"models": []map[string]any{
			{
				"id":                     model,
				"name":                   model,
				"context_window":         contextWindow,
				"max_output_tokens":      4096,
				"supports_vision":        true,
				"supports_function_call": true,
			},
		},
	}
	if data, err := json.MarshalIndent(catalogEntry, "", "  "); err == nil {
		_ = os.WriteFile(catalogPath, data, 0644)
	}

	configPath := filepath.Join(codexDir, "config.toml")
	tomlContent := fmt.Sprintf(`model = %s
model_provider = "custom_api"
model_context_window = %d
model_catalog_json = "./%s"

[model_providers.custom_api]
name = "Custom API"
base_url = %s
env_key = "CUSTOM_API_KEY"
wire_api = "responses"
`, strconv.Quote(model), contextWindow, codexCatalogFileName, strconv.Quote(baseURL))

	return os.WriteFile(configPath, []byte(tomlContent), 0644)
}

// EnsureGrokCustomConfig materializes ~/.grok/config.toml pointing Grok CLI
// to a custom API provider endpoint.
func EnsureGrokCustomConfig(homeDir, apiKey, baseURL, model string, contextWindow int) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	if model == "" {
		model = "grok-4.7"
	}
	if baseURL == "" {
		baseURL = "https://api.x.ai/v1"
	}
	if contextWindow <= 0 {
		contextWindow = 131072
	}

	apiBackend := "responses"
	if strings.Contains(strings.ToLower(baseURL), "openai") || strings.Contains(strings.ToLower(baseURL), "chat") {
		apiBackend = "chat_completions"
	}

	tomlContent := fmt.Sprintf(`[models]
default = "custom"

[model."custom"]
model = %s
base_url = %s
name = "Custom API"
env_key = "CUSTOM_API_KEY"
api_backend = %s
context_window = %d
`, strconv.Quote(model), strconv.Quote(baseURL), strconv.Quote(apiBackend), contextWindow)

	// Write to both ~/.grok and <home>/grok for directory compatibility
	dirs := []string{filepath.Join(homeDir, ".grok"), filepath.Join(homeDir, "grok")}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tomlContent), 0644); err != nil {
			return err
		}
	}
	return nil
}

// PrepareHarnessCustomConfig prepares filesystem files needed by a harness when running in custom API mode.
func PrepareHarnessCustomConfig(harness, homeDir, apiKey, baseURL, modelID string, contextWindow int) error {
	norm := strings.ToLower(strings.TrimSpace(harness))
	switch norm {
	case HarnessClaude:
		return EnsureClaudeCustomConfig(homeDir, apiKey)
	case HarnessCodex:
		return EnsureCodexCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow)
	case HarnessGrok:
		return EnsureGrokCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow)
	case HarnessOpenCode:
		return EnsureOpenCodeCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow)
	default:
		return nil
	}
}

// OpenCodeConfigPath is the single definition of where an OpenCode brain's
// config lives. Both the writer and the launcher must use it, or the CLI falls
// back to its own default provider and model.
func OpenCodeConfigPath(homeDir string) string {
	return filepath.Join(strings.TrimSpace(homeDir), ".config", "opencode", "opencode.json")
}

// openCodeCLIConfigEnv is the variable OpenCode deep-merges over its cli.json,
// which owns terminal UI preferences such as tabs. Provider settings live in
// opencode.json; a top-level "tabs" key there is ignored.
const openCodeCLIConfigEnv = "OPENCODE_CLI_CONFIG_CONTENT"

// OpenCodeSingleSessionEnv turns off OpenCode's session tab strip for the one
// process Cuan is about to launch.
//
// Cuan's terminal pane is a single conversation and Cuan is already the outer
// session manager. OpenCode enables tabs by default unless it detects an
// embedded harness, so every Cuan launch restored the sessions persisted under
// the project directory in tabs.json and the strip grew on each relaunch. A
// process-scoped override fixes the launch path without changing what a user
// sees when they run the CLI by hand, and session history stays reachable
// through OpenCode's own session picker.
func OpenCodeSingleSessionEnv(env []string) []string {
	existing := ""
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && name == openCodeCLIConfigEnv {
			existing = value
		}
	}

	cfg := map[string]any{}
	if strings.TrimSpace(existing) != "" {
		parsed := map[string]any{}
		if err := json.Unmarshal([]byte(existing), &parsed); err != nil {
			// The value belongs to the user; replacing something we cannot parse
			// would silently drop their settings. OpenCode reports the error.
			return env
		}
		if parsed != nil {
			cfg = parsed
		}
	}

	tabs, _ := cfg["tabs"].(map[string]any)
	if tabs == nil {
		tabs = map[string]any{}
	}
	// "mode" is canonical; a leftover "enabled" would contradict it.
	delete(tabs, "enabled")
	tabs["mode"] = "off"
	cfg["tabs"] = tabs

	raw, err := json.Marshal(cfg)
	if err != nil {
		return env
	}

	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if name, _, ok := strings.Cut(entry, "="); ok && name == openCodeCLIConfigEnv {
			continue
		}
		out = append(out, entry)
	}
	return append(out, openCodeCLIConfigEnv+"="+string(raw))
}

// EnsureOpenCodeCustomConfig writes OpenCode's JSON config so the CLI talks to
// the user's own OpenAI-compatible endpoint instead of a hardcoded provider.
// XDG_CONFIG_HOME is redirected by AntigravityProfileEnvironment, so the file
// must live under homeDir, never under the service's own config directory.
func EnsureOpenCodeCustomConfig(homeDir, apiKey, baseURL, model string, contextWindow int) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil
	}
	if model == "" || model == "default" {
		model = "deepseek-flash"
	}
	if contextWindow <= 0 {
		contextWindow = 128000
	}

	cfgPath := OpenCodeConfigPath(homeDir)
	obj := map[string]any{}
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}
	providers, _ := obj["provider"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
	}
	providers["cuan"] = map[string]any{
		"npm":  "@ai-sdk/openai-compatible",
		"name": "Cuan Endpoint",
		"options": map[string]any{
			"baseURL": baseURL,
			"apiKey":  apiKey,
		},
		"models": map[string]any{
			model: map[string]any{
				"name": model,
				"limit": map[string]any{
					"context": contextWindow,
					"output":  8192,
				},
			},
		},
	}
	obj["provider"] = providers
	obj["model"] = "cuan/" + model

	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		return err
	}
	return os.WriteFile(cfgPath, data, 0600)
}

// HarnessCustomEnv returns environment variables for running a harness in custom API mode.
func HarnessCustomEnv(harness, apiKey, baseURL, modelID, homeDir string, contextWindow int) []string {
	norm := strings.ToLower(strings.TrimSpace(harness))
	apiKey = strings.TrimSpace(apiKey)
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	modelID = strings.TrimSpace(modelID)

	switch norm {
	case HarnessClaude:
		base := baseURL
		if base == "" {
			base = "https://api.anthropic.com"
		}
		model := modelID
		if model == "" {
			model = "claude-3-7-sonnet-20250219"
		}
		env := []string{
			"ANTHROPIC_BASE_URL=" + base,
			"ANTHROPIC_API_KEY=" + apiKey,
			"ANTHROPIC_AUTH_TOKEN=" + apiKey,
			"ANTHROPIC_MODEL=" + model,
			"ANTHROPIC_DEFAULT_SONNET_MODEL=" + model,
			"ANTHROPIC_DEFAULT_OPUS_MODEL=" + model,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model,
			"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		}
		if contextWindow > 0 {
			env = append(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS="+strconv.Itoa(contextWindow))
		}
		return env

	case HarnessCodex:
		// A custom endpoint must be passed through: the Codex CLI honours
		// OPENAI_BASE_URL, and dropping it silently sent a BYOK brain's requests to
		// OpenAI's own endpoint with a key that does not belong there.
		env := []string{
			"CUSTOM_API_KEY=" + apiKey,
			"OPENAI_API_KEY=" + apiKey,
		}
		if baseURL != "" {
			env = append(env, "OPENAI_BASE_URL="+baseURL)
		}
		return env

	case HarnessGrok:
		// GROK_HOME is explicit for the same reason fural sets it: the CLI reads its
		// config from there, and a task must not fall back to the service's own
		// ~/.grok. CUSTOM_API_KEY is the env_key the config.toml names.
		env := []string{
			"CUSTOM_API_KEY=" + apiKey,
			"XAI_API_KEY=" + apiKey,
		}
		if homeDir != "" {
			env = append(env, "GROK_HOME="+filepath.Join(homeDir, ".grok"))
		}
		return env

	case HarnessOpenCode:
		// OpenCode has no OPENCODE_* variables. It reads the provider, model and
		// endpoint from its JSON config, so the one variable that matters is the
		// explicit config path; OPENAI_* stay for the openai-compatible SDK it
		// loads. A provider-qualified model (cuan/<id>) is the only value that
		// selects the user's own endpoint instead of OpenCode's free default.
		env := []string{"OPENCODE_CONFIG=" + OpenCodeConfigPath(homeDir)}
		if apiKey != "" {
			env = append(env, "OPENAI_API_KEY="+apiKey)
		}
		if baseURL != "" {
			env = append(env, "OPENAI_BASE_URL="+baseURL)
		}
		return env

	case HarnessAGY, "google", "antigravity":
		env := []string{"GEMINI_API_KEY=" + apiKey}
		if baseURL != "" && baseURL != "https://generativelanguage.googleapis.com" {
			env = append(env, "GOOGLE_GEMINI_BASE_URL="+baseURL)
		}
		return env

	case "commandcode":
		return []string{"COMMAND_CODE_API_KEY=" + apiKey}

	default:
		return nil
	}
}
