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
// customProviderID names the user's own OpenAI-compatible provider for harnesses
// whose config registers one per brain (OpenCode). An empty value keeps the
// harness's default provider id.
func PrepareHarnessCustomConfig(harness, homeDir, apiKey, baseURL, modelID string, contextWindow int, customProviderID string) error {
	norm := strings.ToLower(strings.TrimSpace(harness))
	switch norm {
	case HarnessClaude:
		return EnsureClaudeCustomConfig(homeDir, apiKey)
	case HarnessCodex:
		return EnsureCodexCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow)
	case HarnessGrok:
		return EnsureGrokCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow)
	case HarnessOpenCode:
		return EnsureOpenCodeCustomConfig(homeDir, apiKey, baseURL, modelID, contextWindow, customProviderID)
	default:
		return nil
	}
}

// OpenCodeCustomProviderID is the provider id registered when a BYOK OpenCode
// brain has no name of its own. Each brain should carry its own id: one profile
// can hold several custom endpoints, and a single shared "cuan" provider made
// the second brain overwrite the first.
const OpenCodeCustomProviderID = "cuan"

// openCodeBuiltInProviderIDs are provider ids the OpenCode CLI ships itself.
// Registering a custom endpoint under one of these ids does not override the
// built-in provider: the CLI merges the entry into the built-in catalog and
// keeps routing to the built-in endpoint. A brain labelled "OpenCode" whose
// model is "openrouter/free" therefore failed upstream as unavailable, even
// though the identical model works under any non-reserved id. Verified against
// the installed CLI (2.4.3): `opencode models` lists these prefixes itself.
var openCodeBuiltInProviderIDs = map[string]bool{
	"opencode":   true,
	"openai":     true,
	"anthropic":  true,
	"openrouter": true,
	"google":     true,
	"xai":        true,
	"groq":       true,
	"mistral":    true,
	"deepseek":   true,
	"cohere":     true,
}

// normalizeOpenCodeProviderID reduces a brain label to the raw id it spells.
// Callers that rewrite an existing config need the raw form to recognize a
// stale entry written under it before OpenCodeCustomProviderIDFor prefixed it.
func normalizeOpenCodeProviderID(label string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(label)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == ' ' || r == '.' || r == '@' || r == '/':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		return OpenCodeCustomProviderID
	}
	return id
}

// OpenCodeCustomProviderIDFor normalizes a brain label into a provider id the
// OpenCode config accepts. Labels are free-form ("@pin5", "Kiro Router"), so
// everything outside letters, digits, dash and underscore collapses to a dash.
// A label that normalizes to a built-in provider id ("OpenCode", "OpenRouter")
// is prefixed rather than used verbatim, so the custom entry can never be
// merged into the CLI's own catalog entry for that provider.
func OpenCodeCustomProviderIDFor(label string) string {
	id := normalizeOpenCodeProviderID(label)
	if openCodeBuiltInProviderIDs[id] {
		return "cuan-" + id
	}
	return id
}

// OpenCodeConfigPath is the single definition of where an OpenCode brain's
// config lives. Both the writer and the launcher must use it, or the CLI falls
// back to its own default provider and model.
func OpenCodeConfigPath(homeDir string) string {
	return filepath.Join(strings.TrimSpace(homeDir), ".config", "opencode", "opencode.json")
}

// isOpenCodeHostedModel reports whether model is served by OpenCode CLI's own
// built-in "opencode" provider rather than a custom endpoint.
func isOpenCodeHostedModel(model string) bool {
	m := strings.TrimSpace(model)
	return strings.HasPrefix(m, "opencode/") || m == "subq-savant-1.4-free"
}

// EnsureOpenCodeCustomConfig writes OpenCode's JSON config so the CLI talks to
// the user's own OpenAI-compatible endpoint instead of a hardcoded provider.
// XDG_CONFIG_HOME is redirected by AntigravityProfileEnvironment, so the file
// must live under homeDir, never under the service's own config directory.
//
// The file must use the config-file encoding the CLI actually reads
// (Config.ProviderEncoded): "package" for the provider package and "settings"
// for baseURL/apiKey, with the model qualified as "<provider>/<model>". The
// internal decoded shape ("npm" plus "options") is rejected by the installed
// CLI 2.4.3 with "Unsupported package", and a singular "provider" key plus an
// unqualified model left the brain on the CLI's built-in default. Both were
// verified by running the binary, not just by matching the published schema:
// the encoded shape reaches the endpoint (a dummy key is refused there),
// while the decoded shape never leaves provider resolution. A model id may
// itself contain a slash (OpenRouter ids such as "openrouter/free"); the
// reference still splits at the first slash, so the provider id must come
// first and must not be a built-in id (see OpenCodeCustomProviderIDFor).
func EnsureOpenCodeCustomConfig(homeDir, apiKey, baseURL, model string, contextWindow int, customProviderID string) error {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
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
	if isOpenCodeHostedModel(model) {
		if strings.HasPrefix(model, "opencode/") {
			obj["model"] = model
		} else {
			obj["model"] = "opencode/" + model
		}
	} else {
		if baseURL == "" {
			return nil
		}
		providerID := OpenCodeCustomProviderIDFor(customProviderID)
		providers, _ := obj["providers"].(map[string]any)
		if providers == nil {
			providers = map[string]any{}
		}
		// An earlier writer registered this brain under the raw label even
		// when that id is built into the CLI. That stale entry merges into
		// the built-in catalog and keeps haunting the model list, so drop
		// it — but only the decoded shape this writer used to emit ("npm"
		// key), never a user's own hand-written entry.
		if rawID := normalizeOpenCodeProviderID(customProviderID); rawID != providerID {
			if legacy, ok := providers[rawID].(map[string]any); ok {
				if _, stale := legacy["npm"]; stale {
					delete(providers, rawID)
				}
			}
		}
		settings := map[string]any{"baseURL": baseURL}
		if strings.TrimSpace(apiKey) != "" {
			settings["apiKey"] = apiKey
		}
		providers[providerID] = map[string]any{
			"name":     providerID,
			"package":  "@opencode/ai/providers/openai-compatible",
			"settings": settings,
			// The key also arrives as OPENAI_API_KEY via HarnessCustomEnv
			// on every launch path; naming the variable here keeps the
			// config self-describing, matching hand-written configs.
			"env": []string{"OPENAI_API_KEY"},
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
		obj["providers"] = providers
		obj["model"] = providerID + "/" + model
	}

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
