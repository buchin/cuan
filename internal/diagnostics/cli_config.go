package diagnostics

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// RunConfigCLI handles `cuan config` subcommands.
func RunConfigCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, `Cuan Config CLI — View and configure Cuan CLI & MCP connection settings

Usage:
  cuan config show
  cuan config set <key> <value>

Keys:
  api_url       Cuan server URL (e.g. https://app.cuan.work)
  auth_token    Owner authentication token
  refresh_token Auto-renewal token saved by 'cuan login'

Example:
  cuan config set api_url https://app.cuan.work
  cuan config set auth_token YOUR_CUAN_TOKEN`)
		return 0
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	home, _ := os.UserHomeDir()
	configDir := filepath.Join(home, ".cuan")
	configFile := filepath.Join(configDir, "config.json")

	switch sub {
	case "show", "get":
		cfg := GetCuanConfig()
		fmt.Fprintf(out, "Cuan Configuration (%s):\n", configFile)
		fmt.Fprintf(out, "  API URL:    %s\n", cfg.BaseURL)
		maskedToken := "(not set)"
		if cfg.AuthToken != "" {
			if len(cfg.AuthToken) > 10 {
				maskedToken = cfg.AuthToken[:6] + "..." + cfg.AuthToken[len(cfg.AuthToken)-4:]
			} else {
				maskedToken = "******"
			}
		}
		fmt.Fprintf(out, "  Auth Token: %s\n", maskedToken)
		if cfg.RefreshToken != "" {
			maskedRefresh := "******"
			if len(cfg.RefreshToken) > 10 {
				maskedRefresh = cfg.RefreshToken[:6] + "..." + cfg.RefreshToken[len(cfg.RefreshToken)-4:]
			}
			fmt.Fprintf(out, "  Refresh Token: %s (auto-renews on expiry)\n", maskedRefresh)
		}
		return 0

	case "set":
		if err := taskSessionOwnerWriteError(); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		if len(args) < 3 {
			fmt.Fprintln(errOut, "Usage: cuan config set <key> <value>")
			return 2
		}
		key := strings.ToLower(strings.TrimSpace(args[1]))
		val := strings.TrimSpace(args[2])

		updates := map[string]string{}
		switch key {
		case "api_url", "url", "host":
			updates["api_url"] = strings.TrimRight(val, "/")
		case "auth_token", "token":
			updates["auth_token"] = val
		case "refresh_token":
			updates["refresh_token"] = val
		default:
			fmt.Fprintf(errOut, "Unknown config key: %s (allowed: api_url, auth_token, refresh_token)\n", key)
			return 2
		}

		if err := writeCuanConfigValues(updates); err != nil {
			fmt.Fprintf(errOut, "Error writing config to %s: %v\n", configFile, err)
			return 1
		}

		fmt.Fprintf(out, "Configuration updated: %s = %s\n", key, val)
		return 0

	default:
		fmt.Fprintf(errOut, "Unknown config subcommand: %s\n", sub)
		return 2
	}
}

// writeCuanConfigValues merges updates into ~/.cuan/config.json (mode 0600)
// and invalidates the cached config/client so the next command in this
// process sees the new values. Shared by `cuan config set` and `cuan login`.
func writeCuanConfigValues(updates map[string]string) error {
	home, _ := os.UserHomeDir()
	configDir := filepath.Join(home, ".cuan")
	configFile := filepath.Join(configDir, "config.json")

	if err := os.MkdirAll(configDir, 0700); err != nil {
		return err
	}
	curr := map[string]string{}
	if data, err := os.ReadFile(configFile); err == nil {
		_ = json.Unmarshal(data, &curr)
	}
	for key, value := range updates {
		curr[key] = value
	}
	outData, err := json.MarshalIndent(curr, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(configFile, outData, 0600); err != nil {
		return err
	}
	cachedCuanConfig = nil
	globalCuanClient = nil
	return nil
}
