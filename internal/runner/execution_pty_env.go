package runner

import (
	"fmt"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

func prepareCustomHarnessBrainEnv(harness string, brain *agent.ProviderAccount, env map[string]string) {
	if brain == nil || env == nil {
		return
	}
	home := strings.TrimSpace(env["HOME"])
	if home == "" {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" {
		return
	}
	// Read the key and endpoint from the brain itself, not from the per-provider
	// store: a provider may own several brains (a free gateway and a paid one), and
	// the store only remembers one. The account's own credential wins; a legacy
	// record without one still resolves through the store.
	apiKey, baseURL, brainModel, _ := brain.BYOKCredential()
	cfg := agent.DefaultAIProviderStore().GetConfig(provider)
	// A subscription brain keeps its credential in its own HOME and must not be
	// handed a store key that belongs to a different account.
	if apiKey == "" {
		return
	}
	if baseURL == "" {
		baseURL = cfg.BaseURL
	}
	model := brain.ExecutionModelID()
	if model == "" {
		model = brainModel
	}
	if model == "" {
		model = cfg.DefaultModel
	}
	customProviderID := ""
	if strings.EqualFold(harness, agent.HarnessOpenCode) {
		customProviderID = strings.ToLower(strings.TrimSpace(brain.Label))
	}
	if err := agent.PrepareHarnessCustomConfig(harness, home, apiKey, baseURL, model, 128000, customProviderID); err != nil {
		return
	}
	for _, item := range agent.HarnessCustomEnv(harness, apiKey, baseURL, model, home, 128000) {
		if key, value, ok := strings.Cut(item, "="); ok {
			env[key] = value
		}
	}
}

// prepareOpenCodeBrainEnv points the OpenCode CLI at the brain's own provider,
// endpoint and model. Without OPENCODE_CONFIG the CLI falls back to its built-in
// defaults instead of the user's endpoint, which is a silent misconfiguration.
func prepareOpenCodeBrainEnv(brain *agent.ProviderAccount, env map[string]string) {
	if brain == nil || env == nil {
		return
	}
	home := strings.TrimSpace(env["HOME"])
	if home == "" {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" {
		provider = agent.ProviderOpenCode
	}
	// Read the key and endpoint from the brain itself, not from the per-provider
	// store: a provider may own several brains (a free gateway and a paid one), and
	// the store only holds one. The account's own credential wins; a legacy record
	// without one still resolves through the store.
	apiKey, baseURL, model, _ := brain.BYOKCredential()
	if model == "" {
		model = brain.ExecutionModelID()
	}
	if apiKey == "" || baseURL == "" {
		return
	}
	customProviderID := strings.ToLower(strings.TrimSpace(brain.Label))
	if customProviderID == "" {
		customProviderID = agent.OpenCodeCustomProviderID
	}
	if err := agent.PrepareHarnessCustomConfig(agent.HarnessOpenCode, home, apiKey, baseURL, model, 128000, customProviderID); err != nil {
		return
	}
	for _, item := range agent.HarnessCustomEnv(agent.HarnessOpenCode, apiKey, baseURL, model, home, 128000) {
		if key, value, ok := strings.Cut(item, "="); ok {
			env[key] = value
		}
	}
}

// detectOpenCodeHarness resolves the installed OpenCode CLI used to run an
// OpenCode brain. It is a variable so routing tests can prove the fail-closed
// path without depending on what this host has installed.
var detectOpenCodeHarness = func() agent.HarnessBinaryStatus {
	return agent.DefaultBinaryManager().DetectHarness(agent.HarnessOpenCode)
}

// detectHarnessBinary resolves an installed harness CLI. It is a variable so
// routing tests can prove fail-closed paths without depending on host installs.
var detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
	return agent.DefaultBinaryManager().DetectHarness(harness)
}

// resolveHarnessBinary returns the installed path of a harness CLI, or "" when
// it is missing. Detection is shared so a brain never launches a binary that
// Cuan reports as unavailable.
func resolveHarnessBinary(harness string) string {
	status := detectHarnessBinary(harness)
	if !status.Installed {
		return ""
	}
	return strings.TrimSpace(status.Path)
}

func extractTaskMCPEnv(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	keys := []string{
		"CUAN_TASK_CAPABILITY_FILE",
		"CUAN_TASK_CAPABILITY_JSON",
		"CUAN_TASK_EXECUTABLE",
		"CUAN_TASK_ARTIFACTS_DIR",
		"CUAN_TASK_REPORT_FILE",
		"CUAN_AGENT_ID",
		"CUAN_API_URL",
		"CUAN_AUTH_TOKEN",
	}
	out := make(map[string]string)
	for _, k := range keys {
		if v := strings.TrimSpace(env[k]); v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func prepareCodexTaskEnv(brain *agent.ProviderAccount, env map[string]string) (string, string, error) {
	profile := strings.TrimSpace(env["HOME"])
	if profile == "" {
		return "", "", fmt.Errorf("Codex brain %q requires an isolated account profile", brain.ID)
	}
	home, err := agent.PrepareCodexHome(profile)
	if err != nil {
		return "", "", fmt.Errorf("prepare Codex profile: %w", err)
	}
	env["CODEX_HOME"] = home
	for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "CUSTOM_API_KEY", "SSH_AUTH_SOCK", "GIT_SSH_COMMAND"} {
		delete(env, key)
	}
	return brain.CodexAPIConnection()
}
