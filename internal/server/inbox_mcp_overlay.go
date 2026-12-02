package server

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

// prepareInboxNonAgyMCPOverlay creates a per-turn isolated MCP configuration overlay
// for non-AGY chat harnesses so an authenticated `cuan mcp --inbox-chat <session>`
// server is available during the turn without mutating the brain's persistent home.
func prepareInboxNonAgyMCPOverlay(binary, home, chatSession string, env, args []string) (func(), []string, []string, error) {
	noop := func() {}
	if binary == "" || binary == "agy" || binary == "antigravity" || strings.TrimSpace(chatSession) == "" {
		return noop, env, args, nil
	}

	overlayDir, err := os.MkdirTemp("", "cuan-inbox-mcp-*")
	if err != nil {
		return noop, env, args, err
	}
	cleanup := func() { _ = os.RemoveAll(overlayDir) }

	cuanBin := agent.ResolveCuanMCPBinary()
	mcpArgs := []string{"mcp", "--inbox-chat", chatSession}
	nextEnv := append([]string{}, env...)
	nextArgs := append([]string{}, args...)

	switch binary {
	case "commandcode":
		ccOverlayHome := filepath.Join(overlayDir, "home")
		srcCC := filepath.Join(home, ".commandcode")
		dstCC := filepath.Join(ccOverlayHome, ".commandcode")
		if err := copyCommandCodeOverlayDir(srcCC, dstCC); err != nil {
			cleanup()
			return noop, env, args, err
		}
		if err := agent.EnsureHarnessMCPConfig("commandcode", ccOverlayHome, cuanBin, mcpArgs, nil); err != nil {
			cleanup()
			return noop, env, args, err
		}
		nextEnv = overrideEnvProfileHome(nextEnv, ccOverlayHome)

	case "opencode":
		srcCfg := agent.OpenCodeConfigPath(home)
		dstCfg := agent.OpenCodeConfigPath(overlayDir)
		if err := copyOptionalFile(srcCfg, dstCfg, 0600); err != nil {
			cleanup()
			return noop, env, args, err
		}
		if err := agent.EnsureHarnessMCPConfig(agent.HarnessOpenCode, overlayDir, cuanBin, mcpArgs, nil); err != nil {
			cleanup()
			return noop, env, args, err
		}
		nextEnv = upsertEnvVar(nextEnv, "OPENCODE_CONFIG", dstCfg)

	case "claude":
		mcpFile := filepath.Join(overlayDir, "claude_mcp.json")
		if err := agent.WriteStdioMCPConfigFile(mcpFile, "cuan-inspect", cuanBin, mcpArgs, nil); err != nil {
			cleanup()
			return noop, env, args, err
		}
		nextArgs = append(nextArgs, "--mcp-config", mcpFile, "--strict-mcp-config")

	case "codex":
		if err := copyDirContents(filepath.Join(home, ".codex"), filepath.Join(overlayDir, ".codex")); err != nil {
			cleanup()
			return noop, env, args, err
		}
		if err := agent.EnsureHarnessMCPConfig(agent.HarnessCodex, overlayDir, cuanBin, mcpArgs, nil); err != nil {
			cleanup()
			return noop, env, args, err
		}
		nextEnv = upsertEnvVar(nextEnv, "CODEX_HOME", filepath.Join(overlayDir, ".codex"))

	case "grok":
		if err := copyDirContents(filepath.Join(home, ".grok"), filepath.Join(overlayDir, ".grok")); err != nil {
			cleanup()
			return noop, env, args, err
		}
		if err := agent.EnsureHarnessMCPConfig(agent.HarnessGrok, overlayDir, cuanBin, mcpArgs, nil); err != nil {
			cleanup()
			return noop, env, args, err
		}
		nextEnv = overrideEnvProfileHome(nextEnv, overlayDir)

	default:
		cleanup()
		return noop, env, args, fmt.Errorf("unsupported chat MCP overlay harness: %s", binary)
	}

	return cleanup, nextEnv, nextArgs, nil
}

func copyCommandCodeOverlayDir(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		// Never copy previous MCP config; permissions settings.json is copied then merged.
		if name == "mcp.json" {
			continue
		}
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)
		if name == "cache" && entry.IsDir() {
			if err := os.Symlink(srcPath, dstPath); err == nil {
				continue
			}
		}
		if entry.IsDir() {
			if err := copyDirContents(srcPath, dstPath); err != nil {
				return err
			}
		} else {
			if err := copyOptionalFile(srcPath, dstPath, 0600); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyDirContents(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		if entry.IsDir() {
			if err := copyDirContents(srcPath, dstPath); err != nil {
				return err
			}
		} else {
			if err := copyOptionalFile(srcPath, dstPath, 0600); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyOptionalFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func upsertEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, item)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func overrideEnvProfileHome(env []string, newHome string) []string {
	out := upsertEnvVar(env, "HOME", newHome)
	out = upsertEnvVar(out, "XDG_CONFIG_HOME", filepath.Join(newHome, ".config"))
	out = upsertEnvVar(out, "XDG_DATA_HOME", filepath.Join(newHome, ".local", "share"))
	out = upsertEnvVar(out, "XDG_STATE_HOME", filepath.Join(newHome, ".local", "state"))
	out = upsertEnvVar(out, "XDG_CACHE_HOME", filepath.Join(newHome, ".cache"))
	return out
}
