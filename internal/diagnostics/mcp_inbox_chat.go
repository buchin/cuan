package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InboxChatSessionFileEnv names the private session file supplied to chat commands.
const InboxChatSessionFileEnv = "CUAN_INBOX_CHAT_SESSION_FILE"

func inboxChatSessionProjectID() string {
	path := strings.TrimSpace(os.Getenv(InboxChatSessionFileEnv))
	if path == "" || boundTaskSession() {
		return ""
	}
	session, err := loadInboxChatSession(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(session.ProjectID)
}

// InboxChatRemoteConnector summarizes a connected external MCP connector
// permitted for the current chat agent so MCP initialize instructions can
// advertise connector ownership to lazy-MCP clients without network overhead.
type InboxChatRemoteConnector struct {
	AppID   string   `json:"app_id"`
	AppName string   `json:"app_name"`
	SkillID string   `json:"skill_id,omitempty"`
	Tools   []string `json:"tools,omitempty"`
}

// InboxChatSession holds per-turn, owner-authenticated and workspace-scoped
// context for running the full Cuan MCP server inside an isolated chat turn.
type InboxChatSession struct {
	OwnerID          string                     `json:"owner_id"`
	AgentID          string                     `json:"agent_id,omitempty"`
	RoomID           string                     `json:"room_id"`
	RequestID        string                     `json:"request_id"`
	ProjectID        string                     `json:"project_id,omitempty"`
	Workspace        string                     `json:"workspace,omitempty"`
	CurrentContactID string                     `json:"current_contact_id,omitempty"`
	RemoteConnectors []InboxChatRemoteConnector `json:"remote_connectors,omitempty"`
	APIURL           string                     `json:"api_url"`
	AuthToken        string                     `json:"auth_token"`
	ObservedAt       time.Time                  `json:"observed_at"`
}

func loadInboxChatSession(path string) (InboxChatSession, error) {
	var session InboxChatSession
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return session, errors.New("chat session unavailable")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return session, errors.New("chat session unavailable")
	}
	if json.Unmarshal(raw, &session) != nil ||
		strings.TrimSpace(session.OwnerID) == "" ||
		strings.TrimSpace(session.RoomID) == "" ||
		strings.TrimSpace(session.RequestID) == "" ||
		strings.TrimSpace(session.APIURL) == "" ||
		strings.TrimSpace(session.AuthToken) == "" ||
		session.ObservedAt.Before(time.Now().Add(-20*time.Minute)) ||
		session.ObservedAt.After(time.Now().Add(5*time.Second)) {
		return InboxChatSession{}, errors.New("chat session unavailable or expired")
	}
	return session, nil
}

// RunInboxChatMCP runs the full Cuan MCP toolset pinned to a per-turn
// authenticated chat session without inheriting ambient credentials or host DB.
func RunInboxChatMCP(path string, in io.Reader, out, errOut io.Writer) int {
	session, err := loadInboxChatSession(path)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}

	// Pin client to this turn's scoped token and disable ambient DB/env fallback.
	DisablePlatformDB()
	for _, key := range []string{
		"CUAN_AUTH_TOKEN", "CUAN_API_TOKEN", "CUAN_API_URL", "DATABASE_URL",
		"CUAN_PROJECT_TERMINAL_ID", "CUAN_PROJECT_TERMINAL_GIT", "CUAN_PROJECT_TERMINAL_SCOPE",
		// Inbox chat has its own short-lived, owner-scoped session. A task
		// capability inherited from a launcher must not reroute Owner tools to
		// the task-only API, which correctly denies Owner rooms.
		"CUAN_TASK_CAPABILITY_FILE", "CUAN_TASK_CAPABILITY_JSON",
	} {
		_ = os.Unsetenv(key)
	}
	SetCuanClientConfig(session.APIURL, session.AuthToken)
	chatAgent := strings.TrimSpace(session.AgentID)
	if chatAgent == "" {
		chatAgent = "agent_cuan"
	}
	prevAgent := setActiveInboxChatAgentID(chatAgent)
	defer setActiveInboxChatAgentID(prevAgent)

	return runMCP(in, out, errOut, func(ctx context.Context, req jsonRPCRequest, out io.Writer) {
		session.handle(ctx, req, out)
	})
}

func buildInboxChatMCPInstructions(connectors []InboxChatRemoteConnector) string {
	if len(connectors) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("This is an Owner-authenticated Inbox chat session exposed as the distinct MCP server cuan-owner-inbox. Use tools from mcp__cuan-owner-inbox__* for Owner Inbox work; do not select a separate cuan-inspect server or task-scoped tools. Cuan's built-in Owner tools remain available alongside the external connectors through tools/list. For work requests, use mcp__cuan-owner-inbox__get_task and mcp__cuan-owner-inbox__get_inbox_messages to inspect the linked task and room, and mcp__cuan-owner-inbox__read_inbox_attachment to inspect an exact referenced attachment. Use mcp__cuan-owner-inbox__send_inbox_message only when a user message is explicitly requested, or use the canonical task-completion delivery for accepted task results. Do not claim these Owner tools are unavailable because a separate task worker is restricted from Owner rooms. Connected external MCP connectors available on cuan-owner-inbox for this agent:\n")
	for _, c := range connectors {
		if strings.TrimSpace(c.AppName) == "" && strings.TrimSpace(c.AppID) == "" {
			continue
		}
		b.WriteString("- ")
		if c.AppName != "" {
			b.WriteString(c.AppName)
		} else {
			b.WriteString(c.AppID)
		}
		if c.AppID != "" {
			b.WriteString(" (app_id: " + c.AppID)
			if c.SkillID != "" {
				b.WriteString(", skill_id: " + c.SkillID)
			}
			b.WriteString(")")
		}
		if len(c.Tools) > 0 {
			limit := len(c.Tools)
			if limit > 60 {
				limit = 60
			}
			b.WriteString(": " + strings.Join(c.Tools[:limit], ", "))
			if len(c.Tools) > limit {
				b.WriteString(fmt.Sprintf(", ... (+%d more)", len(c.Tools)-limit))
			}
		}
		b.WriteByte('\n')
	}
	b.WriteString("Load and invoke these cuan-owner-inbox tools directly when requested for the corresponding external connector.")
	return b.String()
}

func (session InboxChatSession) handle(ctx context.Context, req jsonRPCRequest, out io.Writer) {
	if req.Method == "initialize" && len(session.RemoteConnectors) > 0 {
		if instructions := buildInboxChatMCPInstructions(session.RemoteConnectors); instructions != "" {
			sendResponse(out, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities": map[string]any{
						"tools": map[string]any{},
					},
					"serverInfo": map[string]any{
						"name":    "cuan-platform-mcp",
						"version": "1.1.0",
					},
					"instructions": instructions,
				},
			})
			return
		}
	}
	if req.Method != "tools/call" {
		handleMCPRequest(ctx, req, out)
		return
	}

	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		sendResponse(out, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32602, Message: "Invalid params: " + err.Error()},
		})
		return
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}

	modified := false

	// Enforce workspace isolation for local filesystem/git/typecheck tools.
	switch params.Name {
	case "inspect_git_status", "inspect_git_log", "inspect_git_diff", "inspect_git_branches",
		"inspect_typecheck", "inspect_system_health", "inspect_deployment_status",
		"list_github_issues", "list_github_pull_requests":
		rawPath, _ := params.Arguments["path"].(string)
		rawPath = strings.TrimSpace(rawPath)
		if session.Workspace != "" {
			if rawPath == "" {
				params.Arguments["path"] = session.Workspace
				modified = true
			} else if !isPathWithinWorkspace(rawPath, session.Workspace) {
				sendChatToolError(out, req.ID, "Error: path is outside the authorized workspace")
				return
			}
		} else if rawPath != "" && params.Name != "inspect_system_health" {
			sendChatToolError(out, req.ID, "Error: no project workspace is bound to this chat session")
			return
		}
	case "get_contact":
		contactID, _ := params.Arguments["contact_id"].(string)
		if strings.TrimSpace(contactID) == "current" {
			resolved := strings.TrimSpace(session.CurrentContactID)
			if resolved == "" {
				resolved = strings.TrimSpace(session.RoomID)
			}
			params.Arguments["contact_id"] = resolved
			modified = true
		}
	}

	if modified {
		updated, err := json.Marshal(params)
		if err == nil {
			req.Params = updated
		}
	}

	handleMCPRequest(ctx, req, out)
}

func sendChatToolError(out io.Writer, id any, message string) {
	sendResponse(out, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"isError": true,
			"content": []map[string]any{
				{"type": "text", "text": message},
			},
		},
	})
}

func isPathWithinWorkspace(candidate, workspace string) bool {
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(absWorkspace); err == nil {
		absWorkspace = resolved
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(absCandidate); err == nil {
		absCandidate = resolved
	}
	rel, err := filepath.Rel(absWorkspace, absCandidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
