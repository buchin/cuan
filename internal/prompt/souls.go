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

//go:embed souls/repair.md
var rawRepairSoul string

//go:embed souls/dev_targeted_checks.md
var rawDevTargetedChecks string

//go:embed souls/review_evaluation.md
var rawReviewEvaluation string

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

// RepairSoul returns the concise embedded same-attempt repair round guidance.
func RepairSoul() string {
	return strings.TrimSpace(rawRepairSoul)
}

// DevTargetedChecks returns the concise developer pre-report check guidance.
func DevTargetedChecks() string {
	return strings.TrimSpace(rawDevTargetedChecks)
}

// ReviewEvaluationInstruction returns the embedded review evaluation rubric.
func ReviewEvaluationInstruction() string {
	return strings.TrimSpace(rawReviewEvaluation)
}
