package deploycoord

import (
	"strings"
	"testing"
)

func TestBuildDeployEnvAndRedactSecrets(t *testing.T) {
	base := []string{"PATH=/usr/bin"}
	env := BuildDeployEnv(base, map[string]string{
		"NEW_VPS_HOST": "43.133.148.60",
		"NEW_VPS_PASS": "secret-pass-value",
	}, "FALLBACK=should-not-win")
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "PATH=/usr/bin") ||
		!strings.Contains(joined, "NEW_VPS_HOST=43.133.148.60") ||
		!strings.Contains(joined, "NEW_VPS_PASS=secret-pass-value") ||
		strings.Contains(joined, "FALLBACK=") {
		t.Fatalf("unexpected merged env: %s", joined)
	}

	fb := BuildDeployEnv(base, nil, "PLAIN_ONLY=ok")
	if !strings.Contains(strings.Join(fb, "\n"), "PLAIN_ONLY=ok") {
		t.Fatalf("expected plaintext fallback env, got: %v", fb)
	}

	redacted := RedactSecrets("connecting with secret-pass-value done", []string{"secret-pass-value", "pass"})
	if strings.Contains(redacted, "secret-pass-value") || !strings.Contains(redacted, "[REDACTED]") {
		t.Fatalf("expected secret redacted, got: %s", redacted)
	}
}
