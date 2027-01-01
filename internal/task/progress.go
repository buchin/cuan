package task

import "strings"

// This transport checkpoint is retained for recovery, never user progress.
const StagedReportProgress = "Result saved; output file delivery is pending."

// progressTextOf extracts the worker's first progress line from a stored
// agent_report message. The producer opens every message with the
// "Agent report: <state>" envelope, so the visible progress is the first
// non-blank line after it; legacy messages without the envelope keep their
// first line. The envelope itself is never user progress.
func progressTextOf(message string) string {
	lines := strings.Split(message, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) && agentReportEnvelope.MatchString(strings.TrimSpace(lines[start])) {
		start++
		for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
			start++
		}
	}
	if start >= len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[start])
}

// isStagedReportMessage matches the internal pending-delivery checkpoint both
// in its legacy bare form and inside the canonical "Agent report: progress"
// producer envelope.
func isStagedReportMessage(message string) bool {
	return strings.HasPrefix(progressTextOf(message), StagedReportProgress)
}
