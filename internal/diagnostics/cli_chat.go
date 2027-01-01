package diagnostics

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// RunChatCLI handles the `cuan chat` CLI subcommands.
func RunChatCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		printChatHelp(out)
		return 0
	}

	subcommand := strings.ToLower(strings.TrimSpace(args[0]))
	extraArgs := args[1:]

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	switch subcommand {
	case "resolve-all", "resolve-completed":
		return runChatResolveBatch(ctx, subcommand, extraArgs, out, errOut)
	case "resolve", "reopen":
		return runChatResolution(ctx, subcommand, extraArgs, out, errOut)
	case "delete", "cancel":
		return runChatManage(ctx, subcommand, extraArgs, out, errOut)
	case "trace":
		return runChatTrace(ctx, extraArgs, out, errOut)
	case "retry":
		return runChatRetry(ctx, extraArgs, out, errOut)
	case "download":
		return runChatDownload(ctx, extraArgs, out, errOut)
	case "new", "create":
		return runChatNew(ctx, extraArgs, out, errOut)
	case "send":
		return runChatSend(ctx, extraArgs, out, errOut)
	case "list", "ls":
		return runChatList(ctx, extraArgs, out, errOut)
	case "messages", "history", "log":
		return runChatMessages(ctx, extraArgs, out, errOut)
	default:
		fmt.Fprintf(errOut, "Unknown chat subcommand: %s. Run 'cuan chat help' for usage.\n", subcommand)
		return 2
	}
}

func printChatHelp(out io.Writer) {
	fmt.Fprintln(out, `Cuan Chat CLI — Interact directly with agents and Inbox conversations

Usage:
  cuan chat new [--title "New conversation"] [--project default] [--agent <id>] [--json]
  cuan chat send <room-id> "<message>" [--wait] [--timeout 30] [--json]
  cuan chat list [--project default] [--query "teks"] [--status all|done|working|discussion] [--limit 20] [--offset 0] [--json]
  cuan chat messages <room-id> [--limit 50] [--before <msg-id>] [--all] [--author <name>] [--has-attachments] [--only-approval] [--json]
  cuan chat trace <room-id> <request-id> [--after-seq 0] [--limit 100]
  cuan chat retry <room-id> <request-id>
  cuan chat download <attachment-id> --output PATH
  cuan chat cancel <room-id> <request-id>
  cuan chat resolve-all
  cuan chat resolve-completed
  cuan chat resolve <room-id>
  cuan chat reopen <room-id>
  cuan chat delete <room-id>

Subcommands:
  new       Create a new agent conversation room in Inbox
  send      Send a message to an agent room and optionally wait for reply
  list      List recent conversations and topics in Inbox
  messages  Inspect message history for a conversation room
  resolve   `+chatResolveHelp+`
  reopen, resolve-all, resolve-completed require an Owner connection.

Examples:
  cuan chat new --title "Audit CI/CD pipeline"
  cuan chat send <room-id> "Verify go.mod dependencies" --wait
  cuan chat list --limit 10
  cuan chat messages <room-id>`)
}

func runChatNew(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("chat new", flag.ContinueOnError)
	fs.SetOutput(errOut)
	agentFlag := fs.String("agent", "", "Agent handle or ID (optional; defaults to the active public assistant)")
	projFlag := fs.String("project", "default", "Project ID or name")
	titleFlag := fs.String("title", "New conversation", "Conversation topic title")
	jsonFlag := fs.Bool("json", false, "Output in JSON format")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	res, err := CreateInboxConversation(ctx, *agentFlag, *projFlag, *titleFlag)
	if err != nil {
		fmt.Fprintf(errOut, "Error creating conversation: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	resMap, _ := res.(map[string]any)
	roomID, _ := resMap["room_id"].(string)
	if roomID == "" {
		roomID, _ = resMap["conversation_id"].(string)
	}
	title, _ := resMap["title"].(string)
	agentName, _ := resMap["agent_name"].(string)
	if strings.TrimSpace(agentName) == "" {
		agentName = ResolveActiveAgentName(ctx, *agentFlag)
	}

	cfg := GetCuanConfig()
	fmt.Fprintln(out, "Conversation created successfully:")
	fmt.Fprintf(out, "  Room ID:      %s\n", roomID)
	fmt.Fprintf(out, "  Agent:        %s\n", agentName)
	fmt.Fprintf(out, "  Title:        %s\n", title)
	if cfg.BaseURL != "" {
		fmt.Fprintf(out, "  URL:          %s/inbox/%s\n", cfg.BaseURL, roomID)
	}
	fmt.Fprintf(out, "\nSend a message:\n  cuan chat send %s \"Your question here\" --wait\n", roomID)
	return 0
}

func runChatSend(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(errOut, "Usage: cuan chat send <room-id> \"<message>\" [--wait] [--timeout 30] [--json]")
		return 2
	}

	roomID := args[0]
	message := args[1]
	extra := args[2:]

	fs := flag.NewFlagSet("chat send", flag.ContinueOnError)
	fs.SetOutput(errOut)
	waitFlag := fs.Bool("wait", true, "Wait and stream/print the assistant's reply")
	timeoutFlag := fs.Int("timeout", 60, "Max seconds to wait for assistant reply")
	jsonFlag := fs.Bool("json", false, "Output in JSON format")

	if err := fs.Parse(extra); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	res, err := SendInboxMessage(ctx, roomID, message, *waitFlag, *timeoutFlag)
	if err != nil {
		fmt.Fprintf(errOut, "Error sending message: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	resMap, _ := res.(map[string]any)
	status, _ := resMap["status"].(string)
	if status == "replied" {
		reply, _ := resMap["reply"].(string)
		agent, _ := resMap["agent_name"].(string)
		if agent == "" {
			agent = "Agent"
		}
		fmt.Fprintf(out, "[%s]:\n%s\n", agent, reply)
		return 0
	}

	if warning, ok := resMap["warning"].(string); ok {
		fmt.Fprintln(errOut, warning)
		return 0
	}

	fmt.Fprintf(out, "Message sent to room %s (status: %s)\n", roomID, status)
	return 0
}

func runChatList(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("chat list", flag.ContinueOnError)
	fs.SetOutput(errOut)
	projFlag := fs.String("project", "", "Project ID filter")
	queryFlag := fs.String("query", "", "Search room title, contact, project, or message content")
	statusFlag := fs.String("status", "", "Workflow status filter: all, done, working, or discussion")
	limitFlag := fs.Int("limit", 20, "Maximum conversations to display")
	offsetFlag := fs.Int("offset", 0, "Conversations to skip for pagination")
	jsonFlag := fs.Bool("json", false, "Output in JSON format")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	res, err := ListInboxConversationsWithSearch(ctx, *projFlag, *queryFlag, *statusFlag, *limitFlag, *offsetFlag)
	if err != nil {
		fmt.Fprintf(errOut, "Error listing conversations: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	resMap, _ := res.(map[string]any)
	convs, _ := resMap["conversations"].([]any)
	if convs == nil {
		if rawConvs, ok := resMap["conversations"].([]InboxConversation); ok {
			for _, c := range rawConvs {
				convs = append(convs, c)
			}
		} else if rawList, ok := resMap["conversations"].([]map[string]any); ok {
			for _, c := range rawList {
				convs = append(convs, c)
			}
		}
	}

	fmt.Fprintf(out, "Found %d conversation(s):\n\n", len(convs))
	for i, item := range convs {
		var id, title, agent, updatedAt, snippet, workflow string
		if m, ok := item.(map[string]any); ok {
			id, _ = m["id"].(string)
			if id == "" {
				id, _ = m["conversation_id"].(string)
			}
			title, _ = m["title"].(string)
			agent, _ = m["agent_id"].(string)
			updatedAt, _ = m["updated_at"].(string)
			snippet, _ = m["search_snippet"].(string)
			workflow, _ = m["workflow_status"].(string)
		} else if ic, ok := item.(InboxConversation); ok {
			id = ic.ID
			title = ic.Title
			agent = ic.Topic
			updatedAt = ic.UpdatedAt
			snippet = ic.SearchSnippet
			workflow = ic.WorkflowStatus
		}
		fmt.Fprintf(out, "%2d. [%s] %s\n    Room ID: %s | Updated: %s | Status: %s\n", i+1, agent, title, id, updatedAt, workflow)
		if snippet != "" {
			fmt.Fprintf(out, "    Snippet: %s\n", snippet)
		}
	}
	return 0
}

func runChatMessages(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "Usage: cuan chat messages <room-id> [--limit 50] [--before <msg-id>] [--all] [--author <name>] [--has-attachments] [--only-approval] [--json]")
		return 2
	}

	roomID := args[0]
	fs := flag.NewFlagSet("chat messages", flag.ContinueOnError)
	fs.SetOutput(errOut)
	limitFlag := fs.Int("limit", 50, "Maximum messages to retrieve")
	beforeFlag := fs.String("before", "", "Fetch messages older than this message UUID (cursor pagination)")
	allFlag := fs.Bool("all", false, "Retrieve complete message history without limit")
	authorFlag := fs.String("author", "", "Filter messages by author_name or author_type (case-insensitive)")
	hasAttachmentsFlag := fs.Bool("has-attachments", false, "Filter messages to only those with at least one attachment")
	onlyApprovalFlag := fs.Bool("only-approval", false, "Filter messages to only those with a non-nil approval_plan")
	jsonFlag := fs.Bool("json", false, "Output in JSON format")

	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	reqLimit := *limitFlag
	if *allFlag {
		reqLimit = -1
	}

	res, err := GetInboxMessages(ctx, roomID, reqLimit, *beforeFlag)
	if err != nil {
		fmt.Fprintf(errOut, "Error retrieving messages: %v\n", err)
		return 1
	}

	resMap, _ := res.(map[string]any)
	rawMsgs := extractChatMessages(resMap)
	authorFilter := strings.TrimSpace(*authorFlag)
	if authorFilter != "" || *hasAttachmentsFlag || *onlyApprovalFlag {
		filtered := make([]any, 0, len(rawMsgs))
		for _, raw := range rawMsgs {
			if authorFilter != "" && !messageMatchesAuthor(raw, authorFilter) {
				continue
			}
			if *hasAttachmentsFlag && !messageHasAttachments(raw) {
				continue
			}
			if *onlyApprovalFlag && !messageHasApprovalPlan(raw) {
				continue
			}
			filtered = append(filtered, raw)
		}
		rawMsgs = filtered
		if resMap != nil {
			resMap["messages"] = filtered
		}
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	fmt.Fprintf(out, "Conversation history for room %s (%d messages):\n\n", roomID, len(rawMsgs))
	for _, raw := range rawMsgs {
		var author, content, timeStr string
		var attachmentLines []string
		var approvalLine string
		if m, ok := raw.(map[string]any); ok {
			author, _ = m["author_name"].(string)
			if author == "" {
				author, _ = m["author_type"].(string)
			}
			content, _ = m["content"].(string)
			if content == "" {
				content, _ = m["message"].(string)
			}
			timeStr, _ = m["created_at"].(string)
			if plan, ok := m["approval_plan"].(map[string]any); ok {
				approvalLine = formatApprovalCardLine(plan)
			}
			if atts, ok := m["attachments"].([]any); ok && len(atts) > 0 {
				for _, a := range atts {
					if am, ok := a.(map[string]any); ok {
						name, _ := am["name"].(string)
						id, _ := am["id"].(string)
						typ, _ := am["type"].(string)
						attachmentLines = append(attachmentLines, fmt.Sprintf("  [Attachment: %s (id: %s, type: %s)] -> Download: cuan chat download %s --output %s", name, id, typ, id, name))
					}
				}
			}
		} else if im, ok := raw.(InboxMessage); ok {
			author = im.AuthorName
			if author == "" {
				author = im.AuthorType
			}
			content = im.Content
			timeStr = im.CreatedAt
		}
		fmt.Fprintf(out, "--- [%s] at %s ---\n%s\n", author, timeStr, content)
		if approvalLine != "" {
			fmt.Fprintln(out, approvalLine)
		}
		for _, line := range attachmentLines {
			fmt.Fprintln(out, line)
		}
		fmt.Fprintln(out)
	}
	if requests, ok := resMap["requests"].([]map[string]any); ok {
		for _, request := range requests {
			state, _ := request["state"].(string)
			if state == "queued" || state == "running" || state == "failed" || state == "interrupted" {
				fmt.Fprintf(out, "Request %v: %s", request["request_id"], state)
				if reason, _ := request["safe_error"].(string); reason != "" && state != "running" {
					fmt.Fprintf(out, " — %s", reason)
				}
				fmt.Fprintln(out)
			}
		}
	}

	return 0
}

func formatApprovalCardLine(plan map[string]any) string {
	title, _ := plan["title"].(string)
	category, _ := plan["execution_category"].(string)
	category = strings.TrimSpace(category)
	label := strings.TrimSpace(title)
	if label == "" {
		label = "Pending approval"
	}
	if category != "" {
		return fmt.Sprintf("  [Approval card: %s (%s)]", label, category)
	}
	return fmt.Sprintf("  [Approval card: %s]", label)
}

func extractChatMessages(resMap map[string]any) []any {
	if rawMsgs, ok := resMap["messages"].([]any); ok {
		return rawMsgs
	}
	if ms, ok := resMap["messages"].([]map[string]any); ok {
		out := make([]any, 0, len(ms))
		for _, m := range ms {
			out = append(out, m)
		}
		return out
	}
	if ims, ok := resMap["messages"].([]InboxMessage); ok {
		out := make([]any, 0, len(ims))
		for _, m := range ims {
			out = append(out, m)
		}
		return out
	}
	return nil
}

func messageMatchesAuthor(raw any, authorFilter string) bool {
	if authorFilter == "" {
		return true
	}
	var authorName, authorType string
	switch m := raw.(type) {
	case map[string]any:
		authorName, _ = m["author_name"].(string)
		authorType, _ = m["author_type"].(string)
	case InboxMessage:
		authorName = m.AuthorName
		authorType = m.AuthorType
	default:
		return false
	}
	return strings.EqualFold(strings.TrimSpace(authorName), authorFilter) ||
		strings.EqualFold(strings.TrimSpace(authorType), authorFilter)
}

func messageHasAttachments(raw any) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	switch atts := m["attachments"].(type) {
	case []any:
		return len(atts) > 0
	case []map[string]any:
		return len(atts) > 0
	default:
		return false
	}
}

func messageHasApprovalPlan(raw any) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	plan := m["approval_plan"]
	if plan == nil {
		return false
	}
	if pm, ok := plan.(map[string]any); ok {
		return pm != nil
	}
	return true
}
