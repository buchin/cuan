package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/server/inboxmcp"
	"github.com/buchin/cuan/internal/server/inboxresponse"
	"github.com/buchin/cuan/internal/server/inboxruntime"
	"github.com/buchin/cuan/internal/server/inboxsandbox"
	"github.com/buchin/cuan/internal/server/inboxtool"
	"github.com/buchin/cuan/internal/server/inboxvisibility"
	"golang.org/x/sys/unix"
)

const inboxRuntimeLineLimit = inboxruntime.LineLimit

type (
	streamReplyExtractor    = inboxresponse.StreamReplyExtractor
	inboxRuntimeStream      = inboxruntime.Stream
	inboxToolDetailRecorder = inboxtool.Recorder
)

func newStreamReplyExtractor() *streamReplyExtractor {
	return inboxresponse.NewStreamReplyExtractor()
}

func prepareInboxNonAgyMCPOverlay(binary, home, chatSession string, env, args []string) (func(), []string, []string, error) {
	return inboxmcp.PrepareNonAgyOverlay(binary, home, chatSession, env, args)
}

func upsertEnvVar(env []string, key, value string) []string {
	return inboxmcp.UpsertEnvVar(env, key, value)
}

func cleanInboxToolName(tool string) string { return inboxruntime.CleanToolName(tool) }
func isSafeInboxTool(tool string) bool      { return inboxruntime.IsSafeTool(tool) }
func isInspectionTool(tool string) bool     { return inboxruntime.IsInspectionTool(tool) }

// Storage and execution must agree on the same request lifetime. Never renew a
// claimed request by deriving a later local deadline from a new process start.
func inboxRequestExecutionDeadline(now, durable time.Time, maximum time.Duration) time.Time {
	deadline := now.Add(maximum)
	if !durable.IsZero() && durable.Before(deadline) {
		return durable
	}
	return deadline
}

func newInboxToolDetailRecorder(workspace string) *inboxToolDetailRecorder {
	return inboxtool.NewRecorder(workspace, cleanInboxToolName, isSafeInboxTool)
}

func visibleInboxToolText(kind, text string) string {
	return inboxtool.VisibleToolText(kind, text)
}

func visibleInboxSteps(steps []db.InboxStep) []db.InboxStep {
	return inboxtool.VisibleSteps(steps)
}

func ownerVisibleInboxRequest(request db.InboxRequest) db.InboxRequest {
	return inboxtool.OwnerVisibleRequest(request)
}

func internalInboxReviewInput(m db.ProjectMessage) bool {
	return inboxvisibility.InternalReviewInput(m)
}

func isSystemLifecycleNotice(m db.ProjectMessage) bool {
	return inboxvisibility.IsSystemLifecycleNotice(m)
}

func hasOnlySystemLifecycleNotices(messages []db.ProjectMessage) bool {
	return inboxvisibility.HasOnlySystemLifecycleNotices(messages)
}

func isTransientSystemUpdateNotice(m db.ProjectMessage) bool {
	return inboxvisibility.IsTransientSystemUpdateNotice(m)
}

func visibleInboxMessages(messages []db.ProjectMessage) []db.ProjectMessage {
	return inboxvisibility.VisibleMessages(messages)
}

func clientPreviewMessage(messages []db.ProjectMessage) *db.ProjectMessage {
	return inboxvisibility.ClientPreviewMessage(messages)
}

const inboxSandboxChatSessionPath = inboxsandbox.ChatSessionPath

func inboxSandboxArgs(binary, home, workspace string, attachments []string, crmSnapshots ...string) ([]string, error) {
	return inboxsandbox.Args(binary, home, workspace, attachments, crmSnapshots...)
}

func inboxSandboxArgsWithChat(binary, home, workspace string, attachments []string, crmSnapshot, chatSession string) ([]string, error) {
	return inboxsandbox.ArgsWithChat(binary, home, workspace, attachments, crmSnapshot, chatSession)
}

type inboxSandboxCommandOptions = inboxsandbox.CommandOptions

func sandboxInboxCommand(opts inboxSandboxCommandOptions) (string, []string, error) {
	return inboxsandbox.CommandWithOptions(opts)
}

func prepareInboxChatMCPBoundary(home string) (string, error) {
	return inboxsandbox.PrepareChatMCPBoundary(home)
}

func prepareInboxMCPBoundary(home string, crm ...bool) (string, error) {
	return inboxsandbox.PrepareMCPBoundary(home, crm...)
}

func findTrueBinary() string {
	return inboxsandbox.FindTrueBinary()
}

const (
	inboxMCPTaskCheckpointKind   = inboxmcp.TaskCheckpointKind
	inboxMCPTaskCheckpointPrefix = inboxmcp.TaskCheckpointPrefix
)

type inboxMCPTaskCheckpoint = inboxmcp.TaskCheckpoint
type inboxMCPTaskCheckpointScope = inboxmcp.TaskCheckpointScope

func inboxMCPTaskArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	return inboxmcp.ArgumentsHash(agentID, projectID, toolName, arguments)
}

func findInboxMCPTaskCheckpoint(ctx context.Context, repository db.InboxRequestRepository, scope inboxMCPTaskCheckpointScope) (*inboxmcp.TaskCandidate, error) {
	return inboxmcp.FindTaskCheckpoint(ctx, repository, scope)
}

func appendInboxMCPTaskCheckpoint(store db.InboxLifecycleRepository, scope inboxMCPTaskCheckpointScope, update mcp.TaskCheckpoint) error {
	return inboxmcp.AppendTaskCheckpoint(store, scope, update)
}

func sameMCPInputResponses(left, right map[string]any) bool {
	return inboxmcp.SameInputResponses(left, right)
}

// The release activator holds the exclusive side while waiting for running
// requests and restarting. Keep the shared side only for the durable claim;
// active conversations may finish while new requests remain safely queued.
func (s *Server) claimInboxForDispatch(ctx context.Context, store db.InboxLifecycleRepository, room, request string) (db.InboxRequest, bool, error) {
	s.inboxAdmission.RLock()
	defer s.inboxAdmission.RUnlock()
	if !s.executesInbox() || s.inboxStopping.Load() {
		return db.InboxRequest{}, false, nil
	}
	if s.cfg == nil || s.cfg.WorkspacesDir == "" {
		return store.ClaimInboxRequest(ctx, room, request)
	}
	directory := filepath.Dir(filepath.Clean(s.cfg.WorkspacesDir))
	if err := os.MkdirAll(directory, 0700); err != nil {
		return db.InboxRequest{}, false, err
	}
	file, err := os.OpenFile(filepath.Join(directory, "inbox-admission.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0660)
	if err != nil {
		return db.InboxRequest{}, false, err
	}
	defer file.Close()
	if err = unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		return db.InboxRequest{}, false, err
	}
	defer unix.Flock(int(file.Fd()), unix.LOCK_UN)
	return store.ClaimInboxRequest(ctx, room, request)
}

type inboxRequestFailedAccountsKey struct{}

type inboxRequestFailedAccounts struct {
	mu       sync.Mutex
	accounts map[string]bool
}

func withInboxRequestFailedAccounts(ctx context.Context) context.Context {
	if _, ok := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); ok {
		return ctx
	}
	return context.WithValue(ctx, inboxRequestFailedAccountsKey{}, &inboxRequestFailedAccounts{accounts: map[string]bool{}})
}

func markInboxRequestFailedAccount(ctx context.Context, accountID string) {
	if accountID == "" {
		return
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		state.accounts[accountID] = true
		state.mu.Unlock()
	}
}

func isInboxRequestFailedAccount(ctx context.Context, accountID string) bool {
	if accountID == "" {
		return false
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		failed := state.accounts[accountID]
		state.mu.Unlock()
		return failed
	}
	return false
}

// formatAttemptTerminalLogs retrieves the last N log lines for a task attempt
// to provide deep failure diagnostic context to the Scrum Master.
func (s *Server) formatAttemptTerminalLogs(ctx context.Context, attemptID string, maxLines int) string {
	if s == nil || s.taskSvc == nil || attemptID == "" {
		return ""
	}
	if maxLines <= 0 {
		maxLines = 50
	}
	if maxLines > 500 {
		maxLines = 500
	}
	logs, err := s.taskSvc.GetRecentAttemptLogs(ctx, attemptID, maxLines)
	if err != nil || len(logs) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, l := range logs {
		line := strings.TrimSpace(l.Line)
		if line != "" {
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
	}
	return strings.TrimSpace(sb.String())
}

func indentLines(text, prefix string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

// Stored in the agent's reply so drafts survive SSE reconnects and reloads.
// A draft has no side effects: only the authenticated capture endpoint creates work.
type InboxTaskDraft struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	ProjectID   string `json:"project_id,omitempty"`
}

const inboxTaskDraftInstruction = `Only if the user explicitly requests a draft without execution, use conversation history to prepare ONE self-contained draft: an imperative title and a description with the agreed goal, scope, constraints, and acceptance criteria. Do not create files or tasks or start implementation. Briefly explain that this is a draft that has not been saved or started. End the reply with one fenced block labeled cuan-task containing valid JSON with title (up to 200 characters), description (up to 6000 characters), and project_id (a registered project ID from the snapshot, or an empty string if ambiguous). Example:
` + "```cuan-task\n{\"title\":\"Improve chat navigation\",\"description\":\"Goal and scope from the discussion.\\nAcceptance criteria: ...\",\"project_id\":\"\"}\n```" + `
Only prepare a draft when requested, not for a greeting or ordinary analysis. If the goal or scope is unclear, ask first. Do not claim the task is saved; the UI shows an editable card and the user must select Create task. If the user revises a draft, provide a complete revised draft. Do not include credentials or private reasoning.`

func splitInboxTaskDraft(author, content string) (string, *InboxTaskDraft) {
	if author != "agent" {
		return content, nil
	}
	const marker = "```cuan-task\n"
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.LastIndex(trimmed, marker)
	if start < 0 || !strings.HasSuffix(trimmed, "```") || strings.Count(trimmed, marker) != 1 {
		return content, nil
	}
	raw := strings.TrimSpace(trimmed[start+len(marker) : len(trimmed)-3])
	if len(raw) > 32000 {
		return content, nil
	}
	var draft InboxTaskDraft
	if json.Unmarshal([]byte(raw), &draft) != nil {
		return content, nil
	}
	draft.Title = strings.TrimSpace(draft.Title)
	draft.Description = strings.TrimSpace(draft.Description)
	draft.ProjectID = strings.TrimSpace(draft.ProjectID)
	if draft.Title == "" || draft.Description == "" || len(draft.ProjectID) > 200 {
		return content, nil
	}
	return strings.TrimSpace(trimmed[:start]), &draft
}
