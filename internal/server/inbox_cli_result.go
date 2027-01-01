package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

// inboxAgyResult is the native CLI's final JSON envelope. Only Status and
// Response are ever user-visible; the remaining fields exist to classify why a
// turn did not produce an answer.
type inboxAgyResult struct {
	Status        string            `json:"status"`
	Response      string            `json:"response"`
	Error         json.RawMessage   `json:"error"`
	Message       string            `json:"message"`
	Reason        string            `json:"reason"`
	ShortError    string            `json:"short_error"`
	DeniedActions []json.RawMessage `json:"denied_actions"`
}

// providerTurnDeadlineExceeded reports that the provider ended its own turn on a
// deadline while Cuan's context was still alive. That is a slow-account signal,
// not a Cuan cancellation, so it must stay retryable.
func providerTurnDeadlineExceeded(result inboxAgyResult, diagnostic string) bool {
	lower := strings.ToLower(result.Status + " " + result.Reason + " " + result.ShortError + " " + diagnostic)
	for _, marker := range []string{"print_timeout", "deadline_exceeded", "print timeout", "deadline exceeded"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// Only the final response of a successful CLI result is user-visible. Never
// publish JSON envelopes, stderr, reasoning, authentication material or partial
// responses from failed turns. Exit zero alone does not establish success.
func decodeInboxAgyResult(raw, stderr string, finishPayload ...string) (string, string, string) {
	fallbackPayload := ""
	if len(finishPayload) > 0 && strings.TrimSpace(finishPayload[0]) != "" && json.Valid([]byte(finishPayload[0])) {
		fallbackPayload = strings.TrimSpace(finishPayload[0])
	}
	var result inboxAgyResult
	if strings.TrimSpace(raw) == "" {
		if fallbackPayload != "" {
			return fallbackPayload, "", "success"
		}
		return "", safeInboxProviderFailure(nil, stderr), "empty_output"
	}
	if json.Unmarshal([]byte(raw), &result) != nil {
		if fallbackPayload != "" {
			return fallbackPayload, "", "success"
		}
		return "", "Could not read the agent's result. Your message is saved. Check the agent connection. This message will not be resent automatically.", "invalid_result"
	}
	if strings.ToUpper(strings.TrimSpace(result.Status)) != "SUCCESS" {
		diagnostic := result.Status + "\n" + string(result.Error) + "\n" + result.Message + "\n" + stderr
		if fallbackPayload != "" && (providerTurnDeadlineExceeded(result, diagnostic) || strings.Contains(strings.ToLower(result.Status), "timeout") || strings.Contains(strings.ToLower(stderr), "timeout") || strings.ToUpper(strings.TrimSpace(result.Status)) == "ERROR") {
			return fallbackPayload, "", "success"
		}
		// agy reports its own print timeout as DEADLINE_EXCEEDED with partial
		// output, which is distinct from Cuan cancelling the turn. Treat it as a
		// retryable provider wait so another account/model can answer instead of
		// discarding the user's turn on the first slow response.
		if providerTurnDeadlineExceeded(result, diagnostic) {
			return "", safeInboxProviderFailure(context.DeadlineExceeded, ""), "provider_timeout"
		}
		if strings.Contains(strings.ToLower(result.Status), "timeout") || strings.Contains(strings.ToLower(stderr), "timeout") {
			return "", safeInboxProviderFailure(context.DeadlineExceeded, ""), "provider_timeout"
		}
		return "", safeInboxProviderFailure(nil, diagnostic), "provider_failure"
	}
	if strings.Contains(strings.ToLower(stderr), "timeout") {
		if fallbackPayload != "" {
			return fallbackPayload, "", "success"
		}
		return "", safeInboxProviderFailure(context.DeadlineExceeded, stderr), "provider_timeout"
	}
	if len(result.DeniedActions) > 0 {
		return "", "The tool permission was denied, so the reply was not accepted as a completed result. Your message is saved. No work was restarted automatically.", "tool_permission_denied"
	}
	reply := strings.TrimSpace(result.Response)
	if reply == "" {
		if fallbackPayload != "" {
			return fallbackPayload, "", "success"
		}
		if strings.TrimSpace(stderr) != "" {
			return "", safeInboxProviderFailure(nil, stderr), "empty_response"
		}
		return "", "The agent returned no reply. Your message is saved. You can try again with a new message. This message will not be resent automatically.", "empty_response"
	}
	return reply, "", "success"
}

// Tool-free turns have no project checkout. Do not launch their native provider
// from its authentication/session HOME or leave headless workspace trust pending.
func prepareInboxReplyWorkspace(home string) (string, error) {
	dir := filepath.Join(home, ".cuan-chat-workspace")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("reply workspace must not be a symlink")
	}
	canonicalHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if canonicalDir != filepath.Join(canonicalHome, ".cuan-chat-workspace") {
		return "", fmt.Errorf("reply workspace must not be a symlink")
	}
	if err := agent.PrepareAntigravitySettings(home, canonicalDir); err != nil {
		return "", err
	}
	return canonicalDir, nil
}
