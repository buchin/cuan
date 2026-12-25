package diagnostics

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"github.com/buchin/cuan/internal/mcp"
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id,omitempty"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonRPCError `json:"error,omitempty"`
}

// mcpContentResult lets selected tools return native MCP content blocks (for
// example an image the coordinator must visually inspect) instead of JSON
// describing where a file can be downloaded.
type mcpContentResult struct {
	Content []map[string]any
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

const (
	defaultRemoteMCPToolExecutionTimeout = 30 * time.Minute
	maxRemoteMCPToolExecutionTimeout     = 24 * time.Hour
)

func configuredRemoteMCPToolExecutionTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CUAN_MCP_TASK_TIMEOUT"))
	if raw == "" {
		return defaultRemoteMCPToolExecutionTimeout
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil || timeout < time.Second || timeout > maxRemoteMCPToolExecutionTimeout {
		return defaultRemoteMCPToolExecutionTimeout
	}
	return timeout
}

// Remote MCP Tasks can legitimately remain working longer than ordinary
// diagnostics calls. Keep their request context separate from the short
// timeout used by local tools so provider polling does not cancel them early.
func remoteMCPToolExecutionContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, configuredRemoteMCPToolExecutionTimeout())
}

func setActiveInboxChatAgentID(agentID string) string {
	inboxChatAgentIDMu.Lock()
	defer inboxChatAgentIDMu.Unlock()
	prev := inboxChatAgentIDVal
	inboxChatAgentIDVal = strings.TrimSpace(agentID)
	return prev
}

func activeMCPAgentID() string {
	inboxChatAgentIDMu.RLock()
	id := inboxChatAgentIDVal
	inboxChatAgentIDMu.RUnlock()
	if id != "" {
		return id
	}
	return strings.TrimSpace(os.Getenv("CUAN_AGENT_ID"))
}

func remoteMCPToolDiscoveryWarning() map[string]any {
	return map[string]any{
		"capability": "tools",
		"message":    "Cuan could not load tools from connected remote MCP servers. Check connector status and retry.",
	}
}

func inspectConnectorTools(ctx context.Context, args map[string]any) (any, error) {
	name, _ := args["connector"].(string)
	name = strings.TrimSpace(name)
	if len(args) != 1 || name == "" || len(name) > 200 {
		return nil, errors.New("provide only an exact connector name or app ID")
	}

	var discovery mcp.RemoteMCPToolDiscovery
	var err error
	if boundTaskSession() {
		discovery, err = discoverTaskSessionRemoteMCPTools(ctx)
	} else if client := GetCuanClient(); client != nil && client.IsConfigured() {
		discovery, err = client.DiscoverRemoteMCPToolsForAgentInProject(ctx, activeMCPAgentID(), inboxChatSessionProjectID())
	} else {
		return nil, errors.New("connect this session to Cuan before checking remote tools")
	}
	if err != nil {
		return nil, errors.New("remote tool discovery failed for this session; retry discovery or check the connector status in Settings")
	}

	type availableTool struct {
		AppID   string `json:"app_id"`
		AppName string `json:"app_name"`
		Name    string `json:"name"`
	}
	const limit = 60
	matches := []availableTool{}
	total := 0
	for _, tool := range discovery.Tools {
		if !strings.EqualFold(name, tool.AppID) && !strings.EqualFold(name, tool.AppName) {
			continue
		}
		total++
		if len(matches) < limit {
			matches = append(matches, availableTool{AppID: tool.AppID, AppName: tool.AppName, Name: tool.Name})
		}
	}
	status := "available"
	if total == 0 {
		status = "no_available_tools"
	}
	result := map[string]any{"connector": name, "status": status, "tools": matches, "total": total}
	var warnings []mcp.RemoteMCPContextWarning
	for _, warning := range discovery.Warnings {
		if strings.EqualFold(name, warning.ConnectorID) || strings.EqualFold(name, warning.ConnectorName) {
			warnings = append(warnings, warning)
		}
	}
	if len(warnings) != 0 {
		result["warnings"] = warnings
		if total == 0 {
			result["status"] = "discovery_unavailable"
		}
	}
	return result, nil
}

func appendRemoteMCPTools(tools []mcpToolDefinition, remoteTools []mcp.ToolDefinition) []mcpToolDefinition {
	existing := make(map[string]bool, len(tools))
	for _, t := range tools {
		existing[t.Name] = true
	}
	for _, rt := range remoteTools {
		name := strings.TrimSpace(rt.Name)
		if name == "" {
			continue
		}
		if existing[name] {
			prefix := mcp.ConnectorToolPrefix(rt.AppName, rt.AppID)
			if prefix == "" {
				continue
			}
			candidate := prefix + "__" + name
			if existing[candidate] {
				continue
			}
			name = candidate
		}
		existing[name] = true
		schema := rt.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		desc := strings.TrimSpace(rt.Description)
		if rt.AppName != "" && !strings.HasPrefix(desc, "["+rt.AppName) {
			tag := "[" + rt.AppName
			if rt.AppID != "" {
				tag += " (" + rt.AppID + ")"
			}
			tag += "]"
			if desc != "" {
				desc = tag + " " + desc
			} else {
				desc = tag
			}
		}
		tools = append(tools, mcpToolDefinition{
			Name:         name,
			Title:        rt.Title,
			Description:  desc,
			InputSchema:  schema,
			OutputSchema: rt.OutputSchema,
			Annotations:  rt.Annotations,
		})
	}
	return tools
}

// remoteMCPCallResult preserves MCP's standard multi-round-trip result fields
// so a capable host can collect input and retry the original tool call.
func remoteMCPCallResult(callResp *mcp.ToolCallResponse) map[string]any {
	if strings.EqualFold(strings.TrimSpace(callResp.ResultType), "input_required") {
		inputRequests := callResp.InputRequests
		if inputRequests == nil {
			inputRequests = map[string]any{}
		}
		result := map[string]any{
			"resultType":    "input_required",
			"inputRequests": inputRequests,
		}
		if callResp.RequestState != "" {
			result["requestState"] = callResp.RequestState
		}
		return result
	}
	result := map[string]any{
		"resultType": "complete",
		"content":    callResp.Content,
		"isError":    callResp.IsError,
	}
	if len(callResp.StructuredContent) > 0 {
		result["structuredContent"] = callResp.StructuredContent
	}
	return result
}

func listRemoteMCPContext(ctx context.Context, kind mcp.RemoteMCPContextKind) (mcp.RemoteMCPContext, error) {
	if boundTaskSession() {
		return listTaskSessionRemoteMCPContext(ctx, kind)
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return mcp.RemoteMCPContext{Resources: []map[string]any{}, Prompts: []map[string]any{}}, nil
	}
	return client.ListRemoteMCPContextForAgentInProject(ctx, activeMCPAgentID(), inboxChatSessionProjectID(), kind)
}

func readRemoteMCPResource(ctx context.Context, uri string) (map[string]any, error) {
	if boundTaskSession() {
		return readTaskSessionRemoteMCPResource(ctx, uri)
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, errRemoteMCPToolNotFound
	}
	return client.ReadRemoteMCPResourceForAgentInProject(ctx, activeMCPAgentID(), inboxChatSessionProjectID(), uri)
}

func getRemoteMCPPrompt(ctx context.Context, name string, arguments map[string]any) (map[string]any, error) {
	if boundTaskSession() {
		return getTaskSessionRemoteMCPPrompt(ctx, name, arguments)
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, errRemoteMCPToolNotFound
	}
	return client.GetRemoteMCPPromptForAgentInProject(ctx, activeMCPAgentID(), inboxChatSessionProjectID(), name, arguments)
}

// RunMCP implements a Stdio MCP (Model Context Protocol) JSON-RPC 2.0 server.
func RunMCP(in io.Reader, out io.Writer, errOut io.Writer) int {
	return runMCP(in, out, errOut, handleMCPRequest)
}

// RunPublicWebMCP exposes only public web retrieval to isolated chat providers.
// Calls are filtered as well as discovery; hidden mutation names stay rejected.
func RunPublicWebMCP(in io.Reader, out io.Writer, errOut io.Writer) int {
	return runMCP(in, out, errOut, handlePublicWebMCPRequest)
}

func handlePublicWebMCPRequest(ctx context.Context, req jsonRPCRequest, out io.Writer) {
	switch req.Method {
	case "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get":
		sendResponse(out, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: -32601, Message: "MCP context is unavailable in public web chat mode"}})
		return
	}
	if req.Method == "tools/list" {
		tools := []mcpToolDefinition{}
		for _, tool := range nativeMCPTools {
			if publicChatTool(tool.Name) {
				tools = append(tools, tool)
			}
		}
		sendResponse(out, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": tools}})
		return
	}
	if req.Method == "tools/call" {
		var params struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(req.Params, &params) != nil || !publicChatTool(params.Name) {
			sendResponse(out, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: -32601, Message: "Tool unavailable in public web chat mode"}})
			return
		}
	}
	handleMCPRequest(ctx, req, out)
}

type synchronizedMCPWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *synchronizedMCPWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func mcpRequestIDKey(id any) (string, bool) {
	if id == nil {
		return "", false
	}
	encoded, err := json.Marshal(id)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func runMCP(in io.Reader, out io.Writer, errOut io.Writer, handler func(context.Context, jsonRPCRequest, io.Writer)) int {
	scanner := bufio.NewScanner(in)
	// Support large JSON-RPC messages up to 1MB
	buf := make([]byte, 1024*1024)
	scanner.Buffer(buf, 1024*1024)

	writer := &synchronizedMCPWriter{w: out}
	var activeMu sync.Mutex
	active := make(map[string]context.CancelFunc)
	var requests sync.WaitGroup
	type pendingMCPRequest struct {
		key    string
		req    jsonRPCRequest
		ctx    context.Context
		cancel context.CancelFunc
	}
	queue := make(chan pendingMCPRequest, 1024)
	requests.Add(1)
	go func() {
		defer requests.Done()
		for pending := range queue {
			if err := pending.ctx.Err(); err != nil {
				sendResponse(writer, jsonRPCResponse{JSONRPC: "2.0", ID: pending.req.ID, Error: &jsonRPCError{Code: -32800, Message: "Request cancelled"}})
			} else {
				handler(pending.ctx, pending.req, writer)
			}
			pending.cancel()
			activeMu.Lock()
			delete(active, pending.key)
			activeMu.Unlock()
		}
	}()
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var req jsonRPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			resp := jsonRPCResponse{
				JSONRPC: "2.0",
				Error: &jsonRPCError{
					Code:    -32700,
					Message: "Parse error: " + err.Error(),
				},
			}
			sendResponse(writer, resp)
			continue
		}

		// MCP cancellation is a notification and must be read while the
		// corresponding request is still running.
		if req.ID == nil {
			if req.Method == "notifications/cancelled" {
				var params struct {
					RequestID any `json:"requestId"`
				}
				if json.Unmarshal(req.Params, &params) == nil {
					if key, ok := mcpRequestIDKey(params.RequestID); ok {
						activeMu.Lock()
						cancel := active[key]
						activeMu.Unlock()
						if cancel != nil {
							cancel()
						}
					}
				}
			}
			continue
		}

		key, ok := mcpRequestIDKey(req.ID)
		if !ok {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		activeMu.Lock()
		active[key] = cancel
		activeMu.Unlock()
		queue <- pendingMCPRequest{key: key, req: req, ctx: ctx, cancel: cancel}
	}
	close(queue)
	requests.Wait()

	return 0
}

// The host-side recovery MCP process may use its scoped credential and its
// own worktree. Do not expose host diagnostics or other local tools to it.
func recoveryMCPToolAllowed(name string) bool {
	switch name {
	case "get_project", "get_github_connection", projectTerminalBranchTool, projectTerminalCommitTool, projectTerminalPushTool, projectTerminalFetchTool, projectTerminalVisualTool:
		return true
	}
	return false
}

func sendResponse(out io.Writer, resp jsonRPCResponse) {
	data, err := json.Marshal(resp)
	if err == nil {
		fmt.Fprintf(out, "%s\n", string(data))
	}
}
