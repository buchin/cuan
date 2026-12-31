package prompt

import (
	_ "embed"
	"strings"
)

//go:embed souls/sm.md
var rawSMSoul string

//go:embed souls/dev.md
var rawDevSoul string

//go:embed souls/verifier.md
var rawVerifierSoul string

// SMSoul returns the concise embedded Scrum Master persona guidance.
func SMSoul() string {
	return strings.TrimSpace(rawSMSoul)
}

// DevSoul returns the concise embedded developer persona guidance.
func DevSoul() string {
	return strings.TrimSpace(rawDevSoul)
}

// VerifierSoul returns the concise embedded independent verifier persona guidance.
func VerifierSoul() string {
	return strings.TrimSpace(rawVerifierSoul)
}
