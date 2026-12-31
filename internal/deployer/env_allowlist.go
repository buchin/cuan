package deployer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultMinimalPath = "/usr/local/bin:/usr/bin:/bin"

// allowedHostEnvKeys defines the minimal non-secret host environment variables
// permitted to pass through to deployment build and runtime processes.
var allowedHostEnvKeys = []string{
	"LANG",
	"LC_ALL",
	"TZ",
}

// isBlockedEnvKey returns true for environment variable names that can hijack
// dynamic linking, shell startup, or internal Cuan control/routing contracts.
func isBlockedEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	switch {
	case strings.HasPrefix(upper, "LD_"),
		strings.HasPrefix(upper, "DYLD_"),
		upper == "BASH_ENV",
		upper == "ENV",
		upper == "PROMPT_COMMAND",
		upper == "SHELLOPTS",
		upper == "BASHOPTS",
		upper == "IFS",
		upper == "CDPATH",
		upper == "GLIBC_TUNABLES",
		upper == "PATH",
		upper == "HOME",
		upper == "TMPDIR",
		upper == "TMP",
		upper == "TEMP":
		return true
	}
	return false
}

// isValidEnvKey enforces POSIX-style environment variable identifier syntax
// so keys cannot inject shell syntax or delimiter characters.
func isValidEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func safeHostPath() string {
	if p := strings.TrimSpace(os.Getenv("PATH")); p != "" {
		return p
	}
	return defaultMinimalPath
}

// isolatedWorkspaceDirs prepares isolated HOME and TMPDIR directories scoped to
// a deployment workspace so child processes do not inherit the Cuan service
// user's home directory or secrets (e.g. ~/.ssh, ~/.codex, ~/.env).
func isolatedWorkspaceDirs(appDir string) (homeDir, tmpDir string) {
	if strings.TrimSpace(appDir) == "" {
		return "", ""
	}
	cleanApp := filepath.Clean(appDir)
	// When appDir is <deployDir>/app, place home/tmp as siblings inside <deployDir>
	// so they stay outside the webroot while remaining scoped to the deployment.
	root := filepath.Dir(cleanApp)
	if filepath.Base(cleanApp) != "app" {
		root = filepath.Join(cleanApp, ".cuan-runtime")
	}
	homeDir = filepath.Join(root, "home")
	tmpDir = filepath.Join(root, "tmp")
	_ = os.MkdirAll(homeDir, 0o700)
	_ = os.MkdirAll(tmpDir, 0o700)
	return homeDir, tmpDir
}

// buildMinimalEnv constructs a strict allowlisted environment slice without
// inheriting os.Environ(). Only minimal host locale/PATH settings, isolated
// HOME/TMPDIR, and validated app-specific variables are included.
func buildMinimalEnv(appDir string, extra []string) []string {
	env := []string{
		"PATH=" + safeHostPath(),
	}

	hasLang := false
	for _, k := range allowedHostEnvKeys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
			if k == "LANG" {
				hasLang = true
			}
		}
	}
	if !hasLang {
		env = append(env, "LANG=C.UTF-8")
	}

	if homeDir, tmpDir := isolatedWorkspaceDirs(appDir); homeDir != "" && tmpDir != "" {
		env = append(env, "HOME="+homeDir, "TMPDIR="+tmpDir)
	}

	for _, entry := range extra {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !isValidEnvKey(k) || isBlockedEnvKey(k) || strings.ContainsRune(v, 0) {
			continue
		}
		env = append(env, k+"="+v)
	}

	return env
}

// buildDeploymentEnv builds a minimal allowlisted environment for LocalDriver
// child processes, adding PORT, HOST, and CUAN_PORT last so user-supplied
// variables cannot spoof runtime binding parameters.
func buildDeploymentEnv(appDir string, port int, envVars map[string]interface{}) []string {
	extra := make([]string, 0, len(envVars))
	for k, v := range envVars {
		if !isValidEnvKey(k) || isBlockedEnvKey(k) {
			continue
		}
		upper := strings.ToUpper(k)
		if upper == "PORT" || upper == "HOST" || upper == "CUAN_PORT" {
			continue
		}
		extra = append(extra, fmt.Sprintf("%s=%v", k, v))
	}

	env := buildMinimalEnv(appDir, extra)
	env = append(env,
		fmt.Sprintf("PORT=%d", port),
		"HOST=127.0.0.1",
		fmt.Sprintf("CUAN_PORT=%d", port),
	)
	return env
}
