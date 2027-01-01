package deploycoord

import (
	"fmt"
	"sort"
	"strings"

	"github.com/buchin/cuan/internal/project"
)

// BuildDeployEnv merges baseEnv with either pre-resolved ExtraEnv (global
// Secrets + encrypted project env + plaintext project env) or plaintext
// plainEnv fallback, keeping key ordering deterministic.
func BuildDeployEnv(baseEnv []string, extraEnv map[string]string, plainEnv string) []string {
	merged := make(map[string]string)
	if len(extraEnv) > 0 {
		for k, v := range extraEnv {
			merged[k] = v
		}
	} else if strings.TrimSpace(plainEnv) != "" {
		for k, v := range project.ParseEnvironment(plainEnv) {
			merged[k] = v
		}
	}
	if len(merged) == 0 {
		return baseEnv
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(baseEnv)+len(keys))
	out = append(out, baseEnv...)
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s=%s", k, merged[k]))
	}
	return out
}

// RedactSecrets replaces any known secret value (longest first) with [REDACTED]
// before persisting or returning deployment logs.
func RedactSecrets(raw string, secrets []string) string {
	if raw == "" || len(secrets) == 0 {
		return raw
	}
	out := raw
	for _, val := range secrets {
		if val != "" && strings.Contains(out, val) {
			out = strings.ReplaceAll(out, val, "[REDACTED]")
		}
	}
	return out
}
