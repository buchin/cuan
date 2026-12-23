package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mcpAuth "github.com/modelcontextprotocol/go-sdk/auth"
	mcpJSONRPC "github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpSDK "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpCurrentProtocolVersion = "2026-07-28"
	mcpLegacyProtocolVersion  = "2025-11-25"
	mcpMaxListPages           = 50
	mcpMaxErrBodyBytes        = 1024
	mcpTasksExtension         = "io.modelcontextprotocol/tasks"
	mcpTaskRequestStatePrefix = "mcp-task:"
)

var errIncompleteMCPList = errors.New("incomplete MCP list")

// TransportType identifies how Cuan talks to the MCP server.
type TransportType string

const (
	TransportHTTP  TransportType = "http"
	TransportSSE   TransportType = "sse"
	TransportStdio TransportType = "stdio"
)

// ServerConfig defines an external MCP server connection (e.g. tebar.app or local stdio).
type ServerConfig struct {
	ID          string            `json:"id"`
	ProjectID   string            `json:"project_id,omitempty"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	BaseURL     string            `json:"base_url"`
	Transport   TransportType     `json:"transport"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	// SecretFiles maps a child environment variable to private file contents.
	// The subprocess receives a path under its isolated HOME, not the contents.
	SecretFiles              map[string]string                                 `json:"secret_files,omitempty"`
	WorkingDir               string                                            `json:"working_dir,omitempty"`
	APIKey                   string                                            `json:"api_key,omitempty"`
	Headers                  map[string]string                                 `json:"headers,omitempty"`
	OAuthHandler             mcpAuth.OAuthHandler                              `json:"-"`
	PersistOAuthRefreshToken func(connectorID, previous, rotated string) error `json:"-"`
	Enabled                  bool                                              `json:"enabled"`
	Timeout                  time.Duration                                     `json:"timeout,omitempty"`
	AllowPrivateNetwork      bool                                              `json:"allow_private_network,omitempty"`
}

// ToolDefinition describes a capability exposed by the remote MCP server.
type ToolDefinition struct {
	Name         string                 `json:"name"`
	Title        string                 `json:"title,omitempty"`
	Description  string                 `json:"description"`
	InputSchema  map[string]interface{} `json:"input_schema,omitempty"`
	OutputSchema map[string]interface{} `json:"output_schema,omitempty"`
	Annotations  map[string]interface{} `json:"annotations,omitempty"`
	AppID        string                 `json:"app_id,omitempty"`
	AppName      string                 `json:"app_name,omitempty"`
	RemoteName   string                 `json:"remote_name,omitempty"`
}

// ToolCallRequest is the payload sent to execute a remote tool.
type ToolCallRequest struct {
	ToolName       string                 `json:"tool_name"`
	Arguments      map[string]interface{} `json:"arguments"`
	RequestState   string                 `json:"request_state,omitempty"`
	InputResponses map[string]interface{} `json:"input_responses,omitempty"`
}

// ToolCallResponse encapsulates the result returned by the remote MCP server.
type ToolCallResponse struct {
	Content           []ToolContent  `json:"content"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"is_error"`
	ResultType        string         `json:"result_type,omitempty"`
	RequestState      string         `json:"request_state,omitempty"`
	InputRequests     map[string]any `json:"input_requests,omitempty"`
}

// ToolContent holds a typed output chunk from a tool execution.
type ToolContent struct {
	Type        string         `json:"type"`
	Text        string         `json:"text,omitempty"`
	Data        string         `json:"data,omitempty"`
	MimeType    string         `json:"mimeType,omitempty"`
	URI         string         `json:"uri,omitempty"`
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	Resource    map[string]any `json:"resource,omitempty"`
	Annotations map[string]any `json:"annotations,omitempty"`
	Meta        map[string]any `json:"_meta,omitempty"`
}

type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      *int64      `json:"id,omitempty"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type remoteRPCError struct {
	Code    int
	Message string
}

func (e *remoteRPCError) Error() string {
	return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message)
}

func isUnsupportedRemoteMethod(err error) bool {
	if errors.Is(err, errIncompleteMCPList) {
		return false
	}
	var rpcErr *remoteRPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Code == mcpJSONRPC.CodeMethodNotFound
	}
	var sdkErr *mcpJSONRPC.Error
	return errors.As(err, &sdkErr) && sdkErr.Code == mcpJSONRPC.CodeMethodNotFound
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type httpStatusError struct {
	StatusCode int
	Body       string
}

func (e *httpStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("mcp server returned status %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("mcp server returned status %d", e.StatusCode)
}

type sseRPCResult struct {
	resp *jsonRPCResponse
	err  error
}

// Client interacts with an external MCP server according to the Model Context Protocol.
type Client struct {
	cfg        ServerConfig
	httpClient *http.Client
	toolsMu    sync.RWMutex
	tools      []ToolDefinition

	authMu         sync.Mutex
	oauthToken     string
	oauthExpiresAt time.Time

	sessionMu        sync.Mutex
	sessionID        string
	resolvedEndpoint string
	initialized      bool
	protocolVersion  string
	taskExtension    bool
	legacyREST       bool
	nextReqID        atomic.Int64

	sseMu           sync.Mutex
	ssePostEndpoint string
	ssePending      map[int64]chan sseRPCResult
	sseCancel       context.CancelFunc
	sseClosed       chan struct{}

	stdioMu      sync.Mutex
	stdioWriteMu sync.Mutex
	stdioCmd     *exec.Cmd
	stdioStdin   io.WriteCloser
	stdioPending map[int64]chan sseRPCResult
	stdioCancel  context.CancelFunc
	stdioClosed  chan struct{}
	stdioHomeDir string
}

type formElicitationCapabilityContextKey struct{}

// WithFormElicitation marks an MCP call as interactive with a user who can
// review and answer provider forms. Form elicitation stays disabled unless
// the caller opts in.
func WithFormElicitation(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, formElicitationCapabilityContextKey{}, enabled)
}

// NewClient instantiates a client for the designated MCP server.
func NewClient(cfg ServerConfig, client ...*http.Client) *Client {
	hc := NewOAuthHTTPClient(cfg.AllowPrivateNetwork)
	if len(client) > 0 && client[0] != nil {
		hc = client[0]
	}
	if cfg.Timeout > 0 {
		hc.Timeout = cfg.Timeout
	}
	if cfg.Transport == "" {
		cfg.Transport = TransportHTTP
	}
	return &Client{
		cfg:          cfg,
		httpClient:   hc,
		tools:        make([]ToolDefinition, 0),
		ssePending:   make(map[int64]chan sseRPCResult),
		stdioPending: make(map[int64]chan sseRPCResult),
	}
}

// NewOAuthHTTPClient returns the transport policy used for MCP OAuth discovery,
// registration, token exchange and refresh requests.
func NewOAuthHTTPClient(allowPrivateNetwork bool) *http.Client {
	client := &http.Client{Timeout: 30 * time.Second}
	if !allowPrivateNetwork {
		client.Transport = newSafeMCPTransport()
	}
	return client
}

// DiscoverTools queries the MCP server to fetch all registered capabilities.
// It uses standard MCP Streamable HTTP (initialize + notifications/initialized + tools/list)
// and safely falls back to legacy REST (/mcp/tools) only when the configured BaseURL
// does not already point to an explicit /mcp endpoint.
func (c *Client) DiscoverTools(ctx context.Context) ([]ToolDefinition, error) {
	tools, err := c.discoverTools(ctx)
	if err != nil {
		return nil, err
	}
	c.toolsMu.Lock()
	c.tools = tools
	c.toolsMu.Unlock()
	return tools, nil
}

func (c *Client) discoverTools(ctx context.Context) ([]ToolDefinition, error) {
	if c.usesStandardOAuth() {
		if c.cfg.Transport != TransportHTTP {
			return nil, errors.New("standard MCP OAuth is supported only with Streamable HTTP transport")
		}
		return c.discoverToolsWithOAuth(ctx)
	}
	c.sessionMu.Lock()
	useLegacy := c.legacyREST
	c.sessionMu.Unlock()

	if useLegacy {
		return c.discoverToolsLegacy(ctx)
	}

	tools, err := c.discoverToolsStreamable(ctx)
	if err != nil {
		if c.cfg.Transport == TransportHTTP && !errors.Is(err, errIncompleteMCPList) && c.shouldFallbackToLegacy(err) {
			legacyTools, legacyErr := c.discoverToolsLegacy(ctx)
			if legacyErr == nil {
				c.sessionMu.Lock()
				c.legacyREST = true
				c.sessionMu.Unlock()
				return legacyTools, nil
			}
		}
		return nil, err
	}

	return tools, nil
}

// ListResources returns the remote MCP resources exposed by this connector.
func (c *Client) ListResources(ctx context.Context) ([]map[string]any, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	return collectMCPList("resources/list", func(cursor string) ([]map[string]any, string, error) {
		response, err := c.callJSONRPC(ctx, "resources/list", mcpListParams(cursor))
		if err != nil {
			return nil, "", fmt.Errorf("MCP resource discovery failed: %w", err)
		}
		var result struct {
			Resources  []map[string]any `json:"resources"`
			NextCursor string           `json:"nextCursor"`
		}
		if err := json.Unmarshal(response.Result, &result); err != nil {
			return nil, "", fmt.Errorf("decode MCP resources: %w", err)
		}
		return result.Resources, result.NextCursor, nil
	})
}

// ListResourceTemplates discovers parameterized resources on the connector.
func (c *Client) ListResourceTemplates(ctx context.Context) ([]map[string]any, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	const method = "resources/templates/list"
	return collectMCPList(method, func(cursor string) ([]map[string]any, string, error) {
		response, err := c.callJSONRPC(ctx, method, mcpListParams(cursor))
		if err != nil {
			return nil, "", fmt.Errorf("MCP resource template discovery failed: %w", err)
		}
		var result struct {
			ResourceTemplates []map[string]any `json:"resourceTemplates"`
			NextCursor        string           `json:"nextCursor"`
		}
		if err := json.Unmarshal(response.Result, &result); err != nil {
			return nil, "", fmt.Errorf("decode MCP resource templates: %w", err)
		}
		return result.ResourceTemplates, result.NextCursor, nil
	})
}

// ReadResource reads one resource from the remote MCP server.
func (c *Client) ReadResource(ctx context.Context, uri string) (map[string]any, error) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return nil, errors.New("MCP resource URI is required")
	}
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	response, err := c.callJSONRPC(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, fmt.Errorf("MCP resource read failed: %w", err)
	}
	var result map[string]any
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return nil, fmt.Errorf("decode MCP resource contents: %w", err)
	}
	return result, nil
}

// ListPrompts returns the prompt templates exposed by the remote MCP server.
func (c *Client) ListPrompts(ctx context.Context) ([]map[string]any, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	return collectMCPList("prompts/list", func(cursor string) ([]map[string]any, string, error) {
		response, err := c.callJSONRPC(ctx, "prompts/list", mcpListParams(cursor))
		if err != nil {
			return nil, "", fmt.Errorf("MCP prompt discovery failed: %w", err)
		}
		var result struct {
			Prompts    []map[string]any `json:"prompts"`
			NextCursor string           `json:"nextCursor"`
		}
		if err := json.Unmarshal(response.Result, &result); err != nil {
			return nil, "", fmt.Errorf("decode MCP prompts: %w", err)
		}
		return result.Prompts, result.NextCursor, nil
	})
}

// GetPrompt expands one remote MCP prompt template using the supplied arguments.
func (c *Client) GetPrompt(ctx context.Context, name string, arguments map[string]any) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("MCP prompt name is required")
	}
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	if arguments == nil {
		arguments = map[string]any{}
	}
	response, err := c.callJSONRPC(ctx, "prompts/get", map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		return nil, fmt.Errorf("MCP prompt expansion failed: %w", err)
	}
	var result map[string]any
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return nil, fmt.Errorf("decode MCP prompt result: %w", err)
	}
	return result, nil
}

// discoverToolsWithOAuth uses the official MCP Go SDK for the standard
// Streamable HTTP authorization flow while keeping Cuan's safe HTTP transport.
func (c *Client) discoverToolsWithOAuth(ctx context.Context) ([]ToolDefinition, error) {
	client := mcpSDK.NewClient(&mcpSDK.Implementation{Name: "cuan-mcp-client", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcpSDK.StreamableClientTransport{
		Endpoint:             c.streamableEndpoint(),
		HTTPClient:           c.httpClient,
		OAuthHandler:         c.cfg.OAuthHandler,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()

	return collectMCPList("tools/list", func(cursor string) ([]ToolDefinition, string, error) {
		result, listErr := session.ListTools(ctx, &mcpSDK.ListToolsParams{Cursor: cursor})
		if listErr != nil {
			return nil, "", listErr
		}
		tools := make([]ToolDefinition, 0, len(result.Tools))
		for _, tool := range result.Tools {
			if tool == nil || strings.TrimSpace(tool.Name) == "" {
				continue
			}
			schema, _ := tool.InputSchema.(map[string]any)
			outputSchema, _ := tool.OutputSchema.(map[string]any)
			tools = append(tools, ToolDefinition{
				Name:         tool.Name,
				Title:        tool.Title,
				Description:  tool.Description,
				InputSchema:  schema,
				OutputSchema: outputSchema,
				Annotations:  sdkToolAnnotations(tool.Annotations),
			})
		}
		return tools, result.NextCursor, nil
	})
}

func mcpListParams(cursor string) map[string]any {
	if cursor == "" {
		return map[string]any{}
	}
	return map[string]any{"cursor": cursor}
}

// An incomplete list cannot replace a previously discovered catalog.
func collectMCPList[T any](method string, listPage func(cursor string) ([]T, string, error)) ([]T, error) {
	seen := make(map[string]bool)
	var all []T
	cursor := ""
	for page := 0; page < mcpMaxListPages; page++ {
		items, next, err := listPage(cursor)
		if err != nil {
			if cursor != "" {
				return nil, fmt.Errorf("%w for %s: %w", errIncompleteMCPList, method, err)
			}
			return nil, err
		}
		if next == "" {
			return append(all, items...), nil
		}
		if seen[next] {
			return nil, fmt.Errorf("MCP server returned a repeated cursor for %s", method)
		}
		seen[next] = true
		cursor = next
		all = append(all, items...)
	}
	return nil, fmt.Errorf("MCP server returned too many %s pages", method)
}

func sdkToolAnnotations(annotations *mcpSDK.ToolAnnotations) map[string]any {
	if annotations == nil {
		return nil
	}
	result := map[string]any{
		"idempotentHint": annotations.IdempotentHint,
		"readOnlyHint":   annotations.ReadOnlyHint,
	}
	if annotations.Title != "" {
		result["title"] = annotations.Title
	}
	if annotations.DestructiveHint != nil {
		result["destructiveHint"] = *annotations.DestructiveHint
	}
	if annotations.OpenWorldHint != nil {
		result["openWorldHint"] = *annotations.OpenWorldHint
	}
	return result
}

// ExecuteTool invokes a specific capability on the external MCP server.
func (c *Client) ExecuteTool(ctx context.Context, toolName string, args map[string]interface{}) (*ToolCallResponse, error) {
	return c.ExecuteToolWithInput(ctx, toolName, args, "", nil)
}

// ExecuteToolWithInput resumes an MCP multi-roundtrip tool call when the
// server previously returned input_required. The caller must preserve the
// request state and pair each response with its input request ID.
func (c *Client) ExecuteToolWithInput(ctx context.Context, toolName string, args map[string]interface{}, requestState string, inputResponses map[string]interface{}) (*ToolCallResponse, error) {
	if toolName == "" {
		return nil, errors.New("tool name is required")
	}
	if c.usesStandardOAuth() {
		if c.cfg.Transport != TransportHTTP {
			return nil, errors.New("standard MCP OAuth is supported only with Streamable HTTP transport")
		}
		return c.executeToolWithOAuth(ctx, toolName, args, requestState, inputResponses)
	}

	c.sessionMu.Lock()
	useLegacy := c.legacyREST
	c.sessionMu.Unlock()

	if useLegacy {
		if requestState != "" || len(inputResponses) > 0 {
			return nil, errors.New("MCP multi-roundtrip input is not supported by the legacy REST transport")
		}
		return c.executeToolLegacy(ctx, toolName, args)
	}

	resp, err := c.executeToolStreamable(ctx, toolName, args, requestState, inputResponses)
	if err != nil {
		if requestState == "" && len(inputResponses) == 0 && c.cfg.Transport == TransportHTTP && c.shouldFallbackToLegacy(err) {
			legacyResp, legacyErr := c.executeToolLegacy(ctx, toolName, args)
			if legacyErr == nil {
				c.sessionMu.Lock()
				c.legacyREST = true
				c.sessionMu.Unlock()
				return legacyResp, nil
			}
		}
		return nil, err
	}

	return resp, nil
}

func (c *Client) usesStandardOAuth() bool {
	return c.cfg.OAuthHandler != nil && strings.TrimSpace(c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]) == ""
}

func (c *Client) executeToolWithOAuth(ctx context.Context, toolName string, args map[string]interface{}, requestState string, inputResponses map[string]interface{}) (*ToolCallResponse, error) {
	// Keep OAuth requests on Cuan's JSON-RPC path so extension results retain
	// fields (such as taskId) that the current Go SDK does not model yet. The
	// SDK OAuthHandler is still used for token refresh and authorization retry.
	return c.executeToolStreamable(ctx, toolName, args, requestState, inputResponses)
}

// GetCachedTools returns previously discovered tools without a network roundtrip.
func (c *Client) GetCachedTools() []ToolDefinition {
	c.toolsMu.RLock()
	defer c.toolsMu.RUnlock()
	res := make([]ToolDefinition, len(c.tools))
	copy(res, c.tools)
	return res
}

func (c *Client) discoverToolsStreamable(ctx context.Context) ([]ToolDefinition, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}

	allTools, err := collectMCPList("tools/list", func(cursor string) ([]ToolDefinition, string, error) {
		rpcResp, err := c.callJSONRPC(ctx, "tools/list", mcpListParams(cursor))
		if err != nil {
			return nil, "", fmt.Errorf("tool discovery failed: %w", err)
		}

		var result struct {
			Tools []struct {
				Title             string                 `json:"title,omitempty"`
				Name              string                 `json:"name"`
				Description       string                 `json:"description"`
				InputSchemaCamel  map[string]interface{} `json:"inputSchema,omitempty"`
				InputSchemaSnake  map[string]interface{} `json:"input_schema,omitempty"`
				OutputSchemaCamel map[string]interface{} `json:"outputSchema,omitempty"`
				OutputSchemaSnake map[string]interface{} `json:"output_schema,omitempty"`
				Annotations       map[string]interface{} `json:"annotations,omitempty"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor,omitempty"`
		}
		if err := json.Unmarshal(rpcResp.Result, &result); err != nil {
			return nil, "", fmt.Errorf("failed to decode mcp tools: %w", err)
		}

		tools := make([]ToolDefinition, 0, len(result.Tools))
		for _, t := range result.Tools {
			schema := t.InputSchemaCamel
			if schema == nil {
				schema = t.InputSchemaSnake
			}
			outputSchema := t.OutputSchemaCamel
			if outputSchema == nil {
				outputSchema = t.OutputSchemaSnake
			}
			tools = append(tools, ToolDefinition{
				Name:         t.Name,
				Title:        t.Title,
				Description:  t.Description,
				InputSchema:  schema,
				OutputSchema: outputSchema,
				Annotations:  t.Annotations,
			})
		}

		return tools, result.NextCursor, nil
	})
	if err != nil {
		return nil, err
	}

	if allTools == nil {
		allTools = make([]ToolDefinition, 0)
	}

	return allTools, nil
}

func (c *Client) executeToolStreamable(ctx context.Context, toolName string, args map[string]interface{}, requestState string, inputResponses map[string]interface{}) (*ToolCallResponse, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	if strings.HasPrefix(requestState, mcpTaskRequestStatePrefix) {
		taskID, pollIntervalMS, err := parseMCPTaskRequestState(requestState)
		if err != nil {
			return nil, err
		}
		// Read the provider state before submitting form answers. A request may
		// have died after tasks/update succeeded but before Cuan cleared the
		// encrypted pending-input checkpoint; working means the answer was already
		// accepted, so replaying it could apply the action twice.
		rpcResp, readErr := c.callJSONRPC(ctx, "tasks/get", map[string]any{"taskId": taskID})
		if readErr != nil {
			return nil, fmt.Errorf("MCP task status could not be read before continuation: %w", readErr)
		}
		var state mcpTaskPollResponse
		if err := json.Unmarshal(rpcResp.Result, &state); err != nil {
			return nil, fmt.Errorf("failed to decode MCP task status before continuation: %w", err)
		}
		pollIntervalMS = taskPollIntervalOr(state.PollIntervalMS, pollIntervalMS)
		current, err := c.consumeMCPTaskState(ctx, taskID, state.Status, pollIntervalMS, state.InputRequests, state.Result, state.Error)
		if err != nil {
			return nil, err
		}
		if current != nil && current.ResultType != "input_required" {
			return current, checkpointTask(ctx, taskRequestStateOr(current, requestState), current)
		}
		if strings.EqualFold(strings.TrimSpace(state.Status), "input_required") && len(inputResponses) > 0 {
			if err := checkpointTaskWithInput(ctx, requestState, inputResponses, nil); err != nil {
				return nil, fmt.Errorf("persist MCP task input before resuming: %w", err)
			}
			if _, err := c.callJSONRPC(ctx, "tasks/update", map[string]any{"taskId": taskID, "inputResponses": inputResponses}); err != nil {
				return nil, fmt.Errorf("MCP task input could not be submitted: %w", err)
			}
			if err := checkpointTask(ctx, requestState, nil); err != nil {
				return nil, fmt.Errorf("persist MCP task input acceptance: %w", err)
			}
		} else if current != nil {
			if err := checkpointTask(ctx, current.RequestState, current); err != nil {
				return nil, fmt.Errorf("persist MCP task input request: %w", err)
			}
		}
		result, err := c.pollMCPTask(ctx, taskID, pollIntervalMS)
		if err != nil || result == nil {
			return result, err
		}
		if err := checkpointTask(ctx, taskRequestStateOr(result, requestState), result); err != nil {
			return nil, fmt.Errorf("persist MCP task result: %w", err)
		}
		return result, nil
	}

	if args == nil {
		args = map[string]interface{}{}
	}

	params := map[string]interface{}{
		"name":      toolName,
		"arguments": args,
	}
	if requestState != "" {
		params["requestState"] = requestState
	}
	if len(inputResponses) > 0 {
		params["inputResponses"] = inputResponses
	}
	c.sessionMu.Lock()
	hadSession := c.sessionID != ""
	c.sessionMu.Unlock()

	rpcResp, err := c.callJSONRPC(ctx, "tools/call", params)
	if err != nil && hadSession {
		// If an active session expired (HTTP 404), re-initialize once and retry.
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
			c.resetSession()
			if initErr := c.ensureInitialized(ctx); initErr == nil {
				rpcResp, err = c.callJSONRPC(ctx, "tools/call", params)
			}
		}
	}
	if err != nil {
		if isMCPApprovalRequired(err) {
			return nil, errors.New("this MCP action needs user confirmation, but the server did not return a resumable form request; the action was not run")
		}
		return nil, fmt.Errorf("mcp tool execution request failed: %w", err)
	}

	var rawResult struct {
		ResultType        string         `json:"resultType"`
		RequestState      string         `json:"requestState"`
		InputRequests     map[string]any `json:"inputRequests"`
		Content           []ToolContent  `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsErrorCamel      bool           `json:"isError"`
		IsErrorSnake      bool           `json:"is_error"`
	}
	if err := json.Unmarshal(rpcResp.Result, &rawResult); err != nil {
		return nil, fmt.Errorf("failed to decode tool execution response: %w", err)
	}
	if strings.EqualFold(strings.TrimSpace(rawResult.ResultType), "input_required") {
		return &ToolCallResponse{
			Content:       rawResult.Content,
			IsError:       true,
			ResultType:    "input_required",
			RequestState:  rawResult.RequestState,
			InputRequests: rawResult.InputRequests,
		}, nil
	}
	if strings.EqualFold(strings.TrimSpace(rawResult.ResultType), "task") {
		c.sessionMu.Lock()
		taskExtension := c.taskExtension
		c.sessionMu.Unlock()
		if !taskExtension {
			return nil, errors.New("MCP server returned a task without advertising the Tasks extension")
		}
		var task struct {
			TaskID         string          `json:"taskId"`
			Status         string          `json:"status"`
			PollIntervalMS int64           `json:"pollIntervalMs"`
			InputRequests  map[string]any  `json:"inputRequests"`
			Result         json.RawMessage `json:"result"`
			Error          map[string]any  `json:"error"`
		}
		if err := json.Unmarshal(rpcResp.Result, &task); err != nil {
			return nil, fmt.Errorf("failed to decode MCP task creation response: %w", err)
		}
		if strings.TrimSpace(task.TaskID) == "" {
			return nil, errors.New("MCP server returned a task without a task ID")
		}
		taskState := mcpTaskRequestState(task.TaskID, task.PollIntervalMS)
		if err := checkpointTask(ctx, taskState, nil); err != nil {
			c.cancelMCPTask(task.TaskID)
			return nil, fmt.Errorf("persist MCP task continuation before polling: %w", err)
		}
		result, err := c.consumeMCPTaskState(ctx, task.TaskID, task.Status, task.PollIntervalMS, task.InputRequests, task.Result, task.Error)
		if err != nil || result != nil || strings.EqualFold(strings.TrimSpace(task.Status), "input_required") {
			if result != nil {
				checkpointState := result.RequestState
				if checkpointState == "" {
					checkpointState = taskState
				}
				if checkpointErr := checkpointTask(ctx, checkpointState, result); checkpointErr != nil {
					return nil, fmt.Errorf("persist MCP task result: %w", checkpointErr)
				}
			}
			return result, err
		}
		result, err = c.pollMCPTask(ctx, task.TaskID, task.PollIntervalMS)
		if err != nil || result == nil {
			return result, err
		}
		if checkpointErr := checkpointTask(ctx, taskRequestStateOr(result, taskState), result); checkpointErr != nil {
			return nil, fmt.Errorf("persist MCP task result: %w", checkpointErr)
		}
		return result, nil
	}
	resultType := strings.TrimSpace(rawResult.ResultType)
	if resultType == "" {
		resultType = "complete"
	}

	return &ToolCallResponse{
		Content:           rawResult.Content,
		StructuredContent: rawResult.StructuredContent,
		IsError:           rawResult.IsErrorCamel || rawResult.IsErrorSnake,
		ResultType:        resultType,
	}, nil
}

func isMCPApprovalRequired(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "missingrequiredclientcapability") || strings.Contains(message, "input_required")
}

func (c *Client) ensureInitialized(ctx context.Context) error {
	switch c.cfg.Transport {
	case TransportSSE:
		if err := c.ensureSSEConnected(ctx); err != nil {
			return err
		}
	case TransportStdio:
		if err := c.ensureStdioStarted(ctx); err != nil {
			return err
		}
	}

	c.sessionMu.Lock()
	if c.initialized {
		c.sessionMu.Unlock()
		return nil
	}
	c.sessionMu.Unlock()

	// The 2026-07-28 MCP revision removed initialize and transport sessions.
	// Probe it first on Streamable HTTP and stdio, then use the established
	// initialize handshake when the server only supports an earlier revision.
	// Legacy SSE predates Streamable HTTP and keeps its established handshake.
	if c.cfg.Transport != TransportSSE {
		if supported, err := c.discoverModernProtocol(ctx); err == nil && supported {
			c.sessionMu.Lock()
			c.protocolVersion = mcpCurrentProtocolVersion
			c.initialized = true
			c.sessionMu.Unlock()
			return nil
		} else if err != nil {
			if !isMCPCompatibilityProbeFailure(err) || (isHTTPStatus(err, http.StatusNotFound) && c.isExplicitMCPEndpoint()) {
				return fmt.Errorf("mcp server discovery failed: %w", err)
			}
		}
	}

	initParams := map[string]interface{}{
		"protocolVersion": mcpLegacyProtocolVersion,
		"capabilities":    c.clientCapabilities(ctx),
		"clientInfo": map[string]string{
			"name":    "cuan-mcp-client",
			"version": "0.1.0",
		},
	}

	initResponse, err := c.callJSONRPC(ctx, "initialize", initParams)
	if err != nil {
		if c.cfg.Transport == TransportHTTP && !c.isExplicitMCPEndpoint() {
			var statusErr *httpStatusError
			if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed) {
				mcpURL := c.baseEndpoint() + "/mcp"
				c.sessionMu.Lock()
				prev := c.resolvedEndpoint
				c.resolvedEndpoint = mcpURL
				c.sessionMu.Unlock()
				if retried, retryErr := c.callJSONRPC(ctx, "initialize", initParams); retryErr == nil {
					err = nil
					initResponse = retried
				} else {
					c.sessionMu.Lock()
					c.resolvedEndpoint = prev
					c.sessionMu.Unlock()
				}
			}
		}
		if err != nil {
			return fmt.Errorf("mcp initialize failed: %w", err)
		}
	}

	negotiatedVersion := mcpLegacyProtocolVersion
	if initResponse != nil {
		var result struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(initResponse.Result, &result) == nil && strings.TrimSpace(result.ProtocolVersion) != "" {
			negotiatedVersion = strings.TrimSpace(result.ProtocolVersion)
		}
	}
	c.sessionMu.Lock()
	c.protocolVersion = negotiatedVersion
	c.sessionMu.Unlock()

	// Send notifications/initialized (best-effort for minimal servers that may return 202/200/204).
	if err := c.sendNotification(ctx, "notifications/initialized", nil); err != nil {
		var statusErr *httpStatusError
		if !errors.As(err, &statusErr) || (statusErr.StatusCode != http.StatusNotFound && statusErr.StatusCode != http.StatusMethodNotAllowed) {
			return fmt.Errorf("mcp initialized notification failed: %w", err)
		}
	}

	c.sessionMu.Lock()
	c.initialized = true
	c.sessionMu.Unlock()
	return nil
}

func isMCPMethodNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "-32601")
}

func isMCPCompatibilityProbeFailure(err error) bool {
	if err == nil {
		return false
	}
	if isMCPMethodNotFound(err) || errors.Is(err, io.EOF) {
		return true
	}
	return isHTTPStatus(err, http.StatusBadRequest) || isHTTPStatus(err, http.StatusNotFound) || isHTTPStatus(err, http.StatusMethodNotAllowed)
}

func isHTTPStatus(err error, code int) bool {
	var statusErr *httpStatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode == code
}

func (c *Client) discoverModernProtocol(ctx context.Context) (bool, error) {
	c.sessionMu.Lock()
	c.taskExtension = false
	c.sessionMu.Unlock()
	params := map[string]any{
		"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    mcpCurrentProtocolVersion,
			"io.modelcontextprotocol/clientCapabilities": c.clientCapabilities(ctx),
			"io.modelcontextprotocol/clientInfo": map[string]string{
				"name": "cuan-mcp-client", "version": "0.1.0",
			},
		},
	}
	response, err := c.callJSONRPCVersion(ctx, "server/discover", params, mcpCurrentProtocolVersion)
	if err != nil {
		return false, err
	}
	var result struct {
		SupportedVersions []string `json:"supportedVersions"`
		Capabilities      struct {
			Extensions map[string]any `json:"extensions"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return false, fmt.Errorf("decode server discovery: %w", err)
	}
	for _, version := range result.SupportedVersions {
		if version == mcpCurrentProtocolVersion {
			_, taskExtension := result.Capabilities.Extensions[mcpTasksExtension]
			c.sessionMu.Lock()
			c.taskExtension = taskExtension
			c.sessionMu.Unlock()
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) resetSession() {
	c.sessionMu.Lock()
	c.sessionID = ""
	c.protocolVersion = ""
	c.taskExtension = false
	c.initialized = false
	c.sessionMu.Unlock()
	c.closeSSE()
	c.closeStdio()
}

// Close releases any persistent transport resources (SSE stream or Stdio child process).
func (c *Client) Close() {
	c.resetSession()
}

func (c *Client) callJSONRPC(ctx context.Context, method string, params map[string]any) (*jsonRPCResponse, error) {
	c.sessionMu.Lock()
	version := c.protocolVersion
	c.sessionMu.Unlock()
	return c.callJSONRPCVersion(ctx, method, params, version)
}

func (c *Client) callJSONRPCVersion(ctx context.Context, method string, params map[string]any, version string) (*jsonRPCResponse, error) {
	if version == mcpCurrentProtocolVersion {
		params = c.addModernRequestMetadata(ctx, params)
	}
	reqID := c.nextReqID.Add(1)
	payload := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      &reqID,
		Method:  method,
		Params:  params,
	}

	if c.cfg.Transport == TransportStdio {
		return c.callStdioJSONRPC(ctx, reqID, payload)
	}

	var sseCh chan sseRPCResult
	var sseClosed chan struct{}
	if c.cfg.Transport == TransportSSE {
		sseCh = make(chan sseRPCResult, 1)
		c.sseMu.Lock()
		if c.ssePending == nil {
			c.ssePending = make(map[int64]chan sseRPCResult)
		}
		c.ssePending[reqID] = sseCh
		sseClosed = c.sseClosed
		c.sseMu.Unlock()
		defer func() {
			c.sseMu.Lock()
			delete(c.ssePending, reqID)
			c.sseMu.Unlock()
		}()
	}

	resp, err := c.doJSONRPCRequestVersion(ctx, payload, version)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.sessionMu.Lock()
		c.sessionID = sid
		c.sessionMu.Unlock()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodySnippet := c.readBodySnippet(resp.Body)
		return nil, &httpStatusError{StatusCode: resp.StatusCode, Body: bodySnippet}
	}

	var rpcResp *jsonRPCResponse
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") {
		rpcResp, err = parseSSEResponse(resp.Body, reqID)
	} else if c.cfg.Transport == TransportSSE {
		bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if readErr != nil {
			return nil, fmt.Errorf("failed to read mcp sse post response: %w", readErr)
		}
		trimmed := strings.TrimSpace(string(bodyBytes))
		if trimmed != "" && strings.Contains(contentType, "application/json") {
			rpcResp, err = parseJSONResponse(bytes.NewReader(bodyBytes))
		} else {
			select {
			case res := <-sseCh:
				rpcResp, err = res.resp, res.err
			case <-sseClosed:
				return nil, errors.New("mcp sse stream closed before response arrived")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	} else {
		rpcResp, err = parseJSONResponse(resp.Body)
	}
	if err != nil {
		return nil, err
	}

	if rpcResp.Error != nil {
		return nil, &remoteRPCError{Code: rpcResp.Error.Code, Message: rpcResp.Error.Message}
	}

	return rpcResp, nil
}

func (c *Client) sendNotification(ctx context.Context, method string, params interface{}) error {
	payload := jsonRPCRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}

	if c.cfg.Transport == TransportStdio {
		return c.sendStdioNotification(ctx, payload)
	}

	resp, err := c.doJSONRPCRequest(ctx, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.sessionMu.Lock()
		c.sessionID = sid
		c.sessionMu.Unlock()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &httpStatusError{StatusCode: resp.StatusCode, Body: c.readBodySnippet(resp.Body)}
	}
	return nil
}

func (c *Client) doJSONRPCRequest(ctx context.Context, payload jsonRPCRequest) (*http.Response, error) {
	return c.doJSONRPCRequestVersion(ctx, payload, c.currentProtocolVersion())
}

func (c *Client) doJSONRPCRequestVersion(ctx context.Context, payload jsonRPCRequest, version string) (*http.Response, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode json-rpc request: %w", err)
	}

	endpoint := c.streamableEndpoint()
	if c.cfg.Transport == TransportSSE {
		c.sseMu.Lock()
		if c.ssePostEndpoint != "" {
			endpoint = c.ssePostEndpoint
		}
		c.sseMu.Unlock()
	}
	newRequest := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, fmt.Errorf("failed to prepare mcp request: %w", err)
		}
		if err := c.setHeaders(req); err != nil {
			return nil, fmt.Errorf("prepare mcp authorization: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if version != "" {
			req.Header.Set("MCP-Protocol-Version", version)
		}
		if version == mcpCurrentProtocolVersion {
			req.Header.Set("Mcp-Method", payload.Method)
			if payload.Method == "tools/call" {
				if params, ok := payload.Params.(map[string]any); ok {
					if name, ok := params["name"].(string); ok && name != "" {
						req.Header.Set("Mcp-Name", name)
					}
				}
			}
			if strings.HasPrefix(payload.Method, "tasks/") {
				if params, ok := payload.Params.(map[string]any); ok {
					if taskID, ok := params["taskId"].(string); ok && taskID != "" {
						req.Header.Set("Mcp-Name", taskID)
					}
				}
			}
		}
		c.sessionMu.Lock()
		sid := c.sessionID
		c.sessionMu.Unlock()
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		return req, nil
	}

	req, err := newRequest()
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if c.usesStandardOAuth() && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		authErr := c.cfg.OAuthHandler.Authorize(ctx, req, resp)
		_ = resp.Body.Close()
		if authErr != nil {
			return nil, fmt.Errorf("MCP OAuth authorization retry failed: %w", authErr)
		}
		retry, err := newRequest()
		if err != nil {
			return nil, err
		}
		return c.httpClient.Do(retry)
	}
	return resp, nil
}

func (c *Client) currentProtocolVersion() string {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	return c.protocolVersion
}

func (c *Client) clientCapabilities(ctx context.Context) map[string]any {
	capabilities := map[string]any{}
	enabled, _ := ctx.Value(formElicitationCapabilityContextKey{}).(bool)
	if enabled {
		capabilities["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	return capabilities
}

func (c *Client) addModernRequestMetadata(ctx context.Context, params map[string]any) map[string]any {
	if params == nil {
		params = map[string]any{}
	}
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["io.modelcontextprotocol/protocolVersion"] = mcpCurrentProtocolVersion
	c.sessionMu.Lock()
	taskExtension := c.taskExtension
	c.sessionMu.Unlock()
	capabilities := c.clientCapabilities(ctx)
	if taskExtension {
		capabilities["extensions"] = map[string]any{mcpTasksExtension: map[string]any{}}
	}
	meta["io.modelcontextprotocol/clientCapabilities"] = capabilities
	meta["io.modelcontextprotocol/clientInfo"] = map[string]string{"name": "cuan-mcp-client", "version": "0.1.0"}
	params["_meta"] = meta
	return params
}

type mcpTaskPollResponse struct {
	Status         string          `json:"status"`
	StatusMessage  string          `json:"statusMessage"`
	PollIntervalMS int64           `json:"pollIntervalMs"`
	InputRequests  map[string]any  `json:"inputRequests"`
	Result         json.RawMessage `json:"result"`
	Error          map[string]any  `json:"error"`
}

func retryableMCPTaskReadError(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusRequestTimeout ||
			statusErr.StatusCode == http.StatusTooEarly ||
			statusErr.StatusCode == http.StatusTooManyRequests ||
			(statusErr.StatusCode >= http.StatusInternalServerError && statusErr.StatusCode <= 599)
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

func mcpTaskReadRetryDelay(attempt int) time.Duration {
	delay := 250 * time.Millisecond
	for i := 0; i < attempt && delay < 5*time.Second; i++ {
		delay *= 2
	}
	if delay > 5*time.Second {
		return 5 * time.Second
	}
	return delay
}

func (c *Client) pollMCPTask(ctx context.Context, taskID string, pollIntervalMS int64) (*ToolCallResponse, error) {
	readRetryAttempt := 0
	for {
		if pollIntervalMS <= 0 {
			pollIntervalMS = 1000
		}
		maxIntervalMS := int64((time.Duration(1<<63 - 1)) / time.Millisecond)
		if pollIntervalMS > maxIntervalMS {
			c.cancelMCPTask(taskID)
			return nil, errors.New("MCP task suggested a polling interval that is too large")
		}
		timer := time.NewTimer(time.Duration(pollIntervalMS) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			if shouldCancelTask(ctx) {
				c.cancelMCPTask(taskID)
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
		rpcResp, err := c.callJSONRPC(ctx, "tasks/get", map[string]any{"taskId": taskID})
		if err != nil {
			if ctx.Err() != nil || !retryableMCPTaskReadError(err) {
				return nil, fmt.Errorf("MCP task status could not be read; the provider task may still be running: %w", err)
			}
			retryTimer := time.NewTimer(mcpTaskReadRetryDelay(readRetryAttempt))
			select {
			case <-ctx.Done():
				retryTimer.Stop()
				if shouldCancelTask(ctx) {
					c.cancelMCPTask(taskID)
				}
				return nil, ctx.Err()
			case <-retryTimer.C:
			}
			readRetryAttempt++
			continue
		}
		readRetryAttempt = 0
		var state mcpTaskPollResponse
		if err := json.Unmarshal(rpcResp.Result, &state); err != nil {
			c.cancelMCPTask(taskID)
			return nil, fmt.Errorf("failed to decode MCP task status: %w", err)
		}
		nextPollIntervalMS := state.PollIntervalMS
		if nextPollIntervalMS <= 0 {
			nextPollIntervalMS = pollIntervalMS
		}
		result, err := c.consumeMCPTaskState(ctx, taskID, state.Status, nextPollIntervalMS, state.InputRequests, state.Result, state.Error)
		if err != nil {
			if strings.EqualFold(strings.TrimSpace(state.Status), "working") || strings.EqualFold(strings.TrimSpace(state.Status), "input_required") {
				c.cancelMCPTask(taskID)
			}
			return nil, err
		}
		if result != nil {
			return result, err
		}
		pollIntervalMS = nextPollIntervalMS
	}
}

func taskPollIntervalOr(value, fallback int64) int64 {
	if value > 0 {
		return value
	}
	if fallback > 0 {
		return fallback
	}
	return 1000
}

// consumeMCPTaskState returns nil while a task is still working. An input
// request is returned to Cuan's existing encrypted Inbox continuation flow.
func (c *Client) consumeMCPTaskState(ctx context.Context, taskID, status string, pollIntervalMS int64, inputRequests map[string]any, rawResult json.RawMessage, rpcError map[string]any) (*ToolCallResponse, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working":
		return nil, nil
	case "input_required":
		if len(inputRequests) == 0 {
			return nil, errors.New("MCP task requires input but did not include any input requests")
		}
		return &ToolCallResponse{IsError: true, ResultType: "input_required", RequestState: mcpTaskRequestState(taskID, pollIntervalMS), InputRequests: inputRequests}, nil
	case "completed":
		if len(rawResult) == 0 {
			return nil, errors.New("MCP task completed without a result")
		}
		var result struct {
			Content           []ToolContent  `json:"content"`
			StructuredContent map[string]any `json:"structuredContent"`
			IsErrorCamel      bool           `json:"isError"`
			IsErrorSnake      bool           `json:"is_error"`
		}
		if err := json.Unmarshal(rawResult, &result); err != nil {
			return nil, fmt.Errorf("failed to decode completed MCP task result: %w", err)
		}
		return &ToolCallResponse{Content: result.Content, StructuredContent: result.StructuredContent, IsError: result.IsErrorCamel || result.IsErrorSnake, ResultType: "complete"}, nil
	case "failed":
		return nil, fmt.Errorf("MCP task failed: %s", mcpTaskErrorMessage(rpcError))
	case "cancelled":
		return nil, errors.New("MCP task was cancelled by its server")
	default:
		return nil, fmt.Errorf("MCP server returned unknown task status %q", status)
	}
}

// mcpTaskRequestState retains the server's polling guidance while a task waits
// for owner input. The request state is opaque to callers and is persisted by
// Cuan's continuation flow, so it is the right place to keep the interval with
// the provider task handle.
func mcpTaskRequestState(taskID string, pollIntervalMS int64) string {
	if pollIntervalMS <= 0 {
		pollIntervalMS = 1000
	}
	encodedTaskID := base64.RawURLEncoding.EncodeToString([]byte(taskID))
	return fmt.Sprintf("%sv1:%d:%s", mcpTaskRequestStatePrefix, pollIntervalMS, encodedTaskID)
}

func parseMCPTaskRequestState(requestState string) (string, int64, error) {
	if !strings.HasPrefix(requestState, mcpTaskRequestStatePrefix) {
		return "", 0, errors.New("MCP task continuation is invalid")
	}
	state := strings.TrimPrefix(requestState, mcpTaskRequestStatePrefix)
	if strings.HasPrefix(state, "v1:") {
		parts := strings.SplitN(strings.TrimPrefix(state, "v1:"), ":", 2)
		if len(parts) != 2 {
			return "", 0, errors.New("MCP task continuation is invalid")
		}
		pollIntervalMS, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || pollIntervalMS <= 0 {
			return "", 0, errors.New("MCP task continuation has an invalid polling interval")
		}
		taskID, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil || len(taskID) == 0 {
			return "", 0, errors.New("MCP task continuation is missing its task ID")
		}
		return string(taskID), pollIntervalMS, nil
	}
	// Continue to accept request states saved before the interval was retained.
	if state == "" {
		return "", 0, errors.New("MCP task continuation is missing its task ID")
	}
	return state, 1000, nil
}

func mcpTaskErrorMessage(rpcError map[string]any) string {
	if message, ok := rpcError["message"].(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	return "the server did not provide an error message"
}

func (c *Client) cancelMCPTask(taskID string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = c.callJSONRPC(ctx, "tasks/cancel", map[string]any{"taskId": taskID})
}

func parseJSONResponse(r io.Reader) (*jsonRPCResponse, error) {
	var rpcResp jsonRPCResponse
	if err := json.NewDecoder(r).Decode(&rpcResp); err != nil {
		return nil, fmt.Errorf("failed to decode mcp json-rpc response: %w", err)
	}
	return &rpcResp, nil
}

func parseSSEResponse(r io.Reader, expectedID int64) (*jsonRPCResponse, error) {
	scanner := bufio.NewScanner(r)
	// Allow up to 4MB per SSE line for large tool schemas or tool outputs.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var dataLines []string
	var lastResp *jsonRPCResponse

	flushEvent := func() (*jsonRPCResponse, error) {
		if len(dataLines) == 0 {
			return nil, nil
		}
		raw := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = nil
		if raw == "" || raw == "[DONE]" {
			return nil, nil
		}
		var rpcResp jsonRPCResponse
		if err := json.Unmarshal([]byte(raw), &rpcResp); err != nil {
			return nil, fmt.Errorf("failed to decode mcp sse event: %w", err)
		}
		lastResp = &rpcResp
		if matchesRPCID(rpcResp.ID, expectedID) {
			return &rpcResp, nil
		}
		return nil, nil
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			resp, err := flushEvent()
			if err != nil {
				return nil, err
			}
			if resp != nil {
				return resp, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimPrefix(line, "data:")
			data = strings.TrimPrefix(data, " ")
			dataLines = append(dataLines, data)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read mcp sse stream: %w", err)
	}

	if resp, err := flushEvent(); err != nil {
		return nil, err
	} else if resp != nil {
		return resp, nil
	}

	if lastResp != nil {
		return lastResp, nil
	}
	return nil, errors.New("mcp sse stream ended without json-rpc response")
}

func matchesRPCID(rawID json.RawMessage, expectedID int64) bool {
	trimmed := strings.TrimSpace(string(rawID))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	if idNum, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return idNum == expectedID
	}
	var idStr string
	if err := json.Unmarshal(rawID, &idStr); err == nil {
		return idStr == strconv.FormatInt(expectedID, 10)
	}
	return false
}

func (c *Client) baseEndpoint() string {
	return strings.TrimRight(strings.TrimSpace(c.cfg.BaseURL), "/")
}

func (c *Client) streamableEndpoint() string {
	c.sessionMu.Lock()
	resolved := c.resolvedEndpoint
	c.sessionMu.Unlock()
	if resolved != "" {
		return resolved
	}
	return c.baseEndpoint()
}

func (c *Client) isExplicitMCPEndpoint() bool {
	endpoint := c.streamableEndpoint()
	if parsed, err := url.Parse(endpoint); err == nil {
		p := strings.TrimRight(parsed.Path, "/")
		return strings.HasSuffix(p, "/mcp")
	}
	return strings.HasSuffix(endpoint, "/mcp")
}

func (c *Client) shouldFallbackToLegacy(err error) bool {
	if c.isExplicitMCPEndpoint() {
		return false
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed
	}
	return false
}

func (c *Client) discoverToolsLegacy(ctx context.Context) ([]ToolDefinition, error) {
	endpoint := c.streamableEndpoint() + "/mcp/tools"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare tool discovery request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, fmt.Errorf("prepare mcp authorization: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tool discovery failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcp server returned status %d", resp.StatusCode)
	}

	var payload struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("failed to decode mcp tools: %w", err)
	}

	return payload.Tools, nil
}

func (c *Client) executeToolLegacy(ctx context.Context, toolName string, args map[string]interface{}) (*ToolCallResponse, error) {
	endpoint := c.streamableEndpoint() + "/mcp/tools/call"
	bodyBytes, err := json.Marshal(map[string]interface{}{
		"name":      toolName,
		"arguments": args,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode tool call arguments: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare tool execution request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, fmt.Errorf("prepare mcp authorization: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp tool execution request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcp server returned error status %d", resp.StatusCode)
	}

	var callResp ToolCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&callResp); err != nil {
		return nil, fmt.Errorf("failed to decode tool execution response: %w", err)
	}

	return &callResp, nil
}

func readBodySnippet(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, mcpMaxErrBodyBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (c *Client) readBodySnippet(r io.Reader) string {
	snippet := readBodySnippet(r)
	secrets := make(map[string]struct{}, len(c.cfg.Headers)+len(c.cfg.Env)+2)
	addSecret := func(value string) {
		if value != "" {
			secrets[value] = struct{}{}
		}
	}
	addSecret(c.cfg.APIKey)
	for _, value := range c.cfg.Headers {
		addSecret(value)
	}
	for _, value := range c.cfg.Env {
		addSecret(value)
	}
	c.authMu.Lock()
	addSecret(c.oauthToken)
	c.authMu.Unlock()
	ordered := make([]string, 0, len(secrets))
	for value := range secrets {
		ordered = append(ordered, value)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, value := range ordered {
		snippet = strings.ReplaceAll(snippet, value, "[redacted]")
	}
	return snippet
}

func (c *Client) setHeaders(req *http.Request) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Cuan-MCP-Client/0.1.0")
	if err := validateMCPHeaders(c.cfg.Headers); err != nil {
		return err
	}
	hasAuthorization := false
	for name := range c.cfg.Headers {
		if strings.EqualFold(name, "Authorization") {
			hasAuthorization = true
			break
		}
	}
	var token string
	if c.usesStandardOAuth() {
		if hasAuthorization {
			return errors.New("configure OAuth or an Authorization header, not both")
		}
		tokenSource, err := c.cfg.OAuthHandler.TokenSource(req.Context())
		if err != nil {
			return fmt.Errorf("get MCP OAuth access token: %w", err)
		}
		if tokenSource != nil {
			oauthToken, err := tokenSource.Token()
			if err != nil {
				return fmt.Errorf("refresh MCP OAuth access token: %w", err)
			}
			if oauthToken != nil {
				token = oauthToken.AccessToken
			}
		}
	} else if hasAuthorization {
		if strings.TrimSpace(c.cfg.APIKey) != "" || strings.TrimSpace(c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]) != "" {
			return errors.New("configure either a bearer token or an Authorization header, not both")
		}
	} else {
		var err error
		token, err = c.bearerToken(req.Context())
		if err != nil {
			return err
		}
	}
	for name, value := range c.cfg.Headers {
		if strings.EqualFold(name, "Authorization") && token != "" {
			return errors.New("configure either a bearer token or an Authorization header, not both")
		}
		req.Header.Set(name, value)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return nil
}

func validateMCPHeaders(headers map[string]string) error {
	if len(headers) > 64 {
		return errors.New("too many custom MCP headers")
	}
	seen := make(map[string]struct{}, len(headers))
	for name, value := range headers {
		if !validMCPHeaderName(name) {
			return fmt.Errorf("invalid MCP header name %q", name)
		}
		canonical := http.CanonicalHeaderKey(name)
		if _, exists := seen[canonical]; exists {
			return fmt.Errorf("duplicate MCP header name %q", name)
		}
		seen[canonical] = struct{}{}
		switch strings.ToLower(name) {
		case "host", "content-length", "connection", "transfer-encoding", "proxy-authorization", "proxy-connection", "keep-alive", "te", "trailer", "upgrade":
			return fmt.Errorf("MCP header %q is reserved", name)
		}
		if len(value) > 8192 {
			return fmt.Errorf("MCP header %q is too long", name)
		}
		for _, r := range value {
			if r == '\t' {
				continue
			}
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("MCP header %q contains an invalid character", name)
			}
		}
	}
	return nil
}

func validMCPHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			continue
		}
		return false
	}
	return true
}

// bearerToken accepts the existing static bearer configuration and an OAuth
// refresh-token configuration supplied in the encrypted remote-connector env.
// Refresh credentials are never put in request URLs, tool output, or logs.
func (c *Client) bearerToken(ctx context.Context) (string, error) {
	refresh := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"])
	if refresh == "" {
		return c.cfg.APIKey, nil
	}
	clientID := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_CLIENT_ID"])
	clientSecret := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_CLIENT_SECRET"])
	tokenURL := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_TOKEN_URL"])
	if clientID == "" || tokenURL == "" {
		return "", errors.New("OAuth refresh configuration is incomplete")
	}
	u, err := url.Parse(tokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("OAuth token endpoint must be a valid HTTPS URL")
	}

	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.oauthToken != "" && time.Until(c.oauthExpiresAt) > 30*time.Second {
		return c.oauthToken, nil
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("create OAuth refresh request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("OAuth token refresh failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OAuth token endpoint returned status %d", response.StatusCode)
	}
	var result struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		TokenType    string `json:"token_type"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return "", fmt.Errorf("decode OAuth token response: %w", err)
	}
	if result.AccessToken == "" || result.ExpiresIn <= 0 || !strings.EqualFold(result.TokenType, "Bearer") {
		return "", errors.New("OAuth token response is incomplete")
	}
	if rotated := strings.TrimSpace(result.RefreshToken); rotated != "" && rotated != refresh {
		if c.cfg.PersistOAuthRefreshToken != nil {
			if err := c.cfg.PersistOAuthRefreshToken(c.cfg.ID, refresh, rotated); err != nil {
				return "", fmt.Errorf("persist rotated OAuth refresh token: %w", err)
			}
		}
		c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"] = rotated
	}
	c.oauthToken = result.AccessToken
	c.oauthExpiresAt = time.Now().Add(time.Duration(result.ExpiresIn) * time.Second)
	return c.oauthToken, nil
}

func (c *Client) ensureSSEConnected(ctx context.Context) error {
	c.sseMu.Lock()
	if c.ssePostEndpoint != "" && c.sseClosed != nil {
		select {
		case <-c.sseClosed:
			// Stream closed; reconnect below.
		default:
			c.sseMu.Unlock()
			return nil
		}
	}
	c.sseMu.Unlock()

	sseHTTPClient := &http.Client{
		Transport: c.httpClient.Transport,
		Timeout:   0,
	}

	streamCtx, cancel := context.WithCancel(context.Background())

	sseURL := c.baseEndpoint()
	resp, usedURL, err := c.openSSEStream(ctx, streamCtx, sseHTTPClient, sseURL)
	if err != nil {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed) {
			if parsed, pErr := url.Parse(sseURL); pErr == nil && !strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/sse") {
				if retryResp, retryURL, retryErr := c.openSSEStream(ctx, streamCtx, sseHTTPClient, sseURL+"/sse"); retryErr == nil {
					resp, usedURL, err = retryResp, retryURL, nil
				}
			}
		}
	}
	if err != nil {
		cancel()
		return err
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	endpointCh := make(chan string, 1)
	errCh := make(chan error, 1)
	closedCh := make(chan struct{})

	go func() {
		defer resp.Body.Close()
		defer close(closedCh)
		defer func() {
			c.sseMu.Lock()
			c.ssePostEndpoint = ""
			c.sseMu.Unlock()
			c.sessionMu.Lock()
			c.initialized = false
			c.sessionMu.Unlock()
		}()

		var eventType string
		var dataLines []string
		sentEndpoint := false

		flush := func() {
			if len(dataLines) == 0 {
				eventType = ""
				return
			}
			raw := strings.TrimSpace(strings.Join(dataLines, "\n"))
			dataLines = nil
			ev := strings.ToLower(strings.TrimSpace(eventType))
			eventType = ""

			if ev == "endpoint" {
				if !sentEndpoint {
					sentEndpoint = true
					endpointCh <- raw
				}
				return
			}
			if raw == "" || raw == "[DONE]" {
				return
			}
			var rpcResp jsonRPCResponse
			if uErr := json.Unmarshal([]byte(raw), &rpcResp); uErr != nil {
				return
			}
			if idNum, ok := parseRPCID(rpcResp.ID); ok {
				c.sseMu.Lock()
				ch, exists := c.ssePending[idNum]
				c.sseMu.Unlock()
				if exists {
					select {
					case ch <- sseRPCResult{resp: &rpcResp}:
					default:
					}
				}
			}
		}

		for {
			select {
			case <-streamCtx.Done():
				return
			default:
			}
			if !scanner.Scan() {
				flush()
				if !sentEndpoint {
					if sErr := scanner.Err(); sErr != nil {
						errCh <- fmt.Errorf("mcp sse stream error: %w", sErr)
					} else {
						errCh <- errors.New("mcp sse stream closed before endpoint event")
					}
				}
				return
			}
			line := strings.TrimRight(scanner.Text(), "\r")
			if line == "" {
				flush()
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "event:") {
				eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data := strings.TrimPrefix(line, "data:")
				data = strings.TrimPrefix(data, " ")
				dataLines = append(dataLines, data)
			}
		}
	}()

	select {
	case rawEndpoint := <-endpointCh:
		resolved, rErr := resolveSSEEndpoint(usedURL, rawEndpoint, c.cfg.AllowPrivateNetwork)
		if rErr != nil {
			cancel()
			return rErr
		}
		c.sseMu.Lock()
		if c.sseCancel != nil {
			c.sseCancel()
		}
		c.ssePostEndpoint = resolved
		c.sseCancel = cancel
		c.sseClosed = closedCh
		c.sseMu.Unlock()
		return nil
	case streamErr := <-errCh:
		cancel()
		return streamErr
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (c *Client) openSSEStream(handshakeCtx, streamCtx context.Context, hc *http.Client, targetURL string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("failed to prepare mcp sse request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, "", fmt.Errorf("prepare mcp authorization: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	// Bound initial handshake by handshakeCtx without cancelling the long-lived body.
	type doRes struct {
		resp *http.Response
		err  error
	}
	ch := make(chan doRes, 1)
	go func() {
		r, e := hc.Do(req)
		ch <- doRes{resp: r, err: e}
	}()

	var resp *http.Response
	select {
	case res := <-ch:
		if res.err != nil {
			return nil, "", fmt.Errorf("mcp sse connect failed: %w", res.err)
		}
		resp = res.resp
	case <-handshakeCtx.Done():
		return nil, "", handshakeCtx.Err()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := c.readBodySnippet(resp.Body)
		resp.Body.Close()
		return nil, "", &httpStatusError{StatusCode: resp.StatusCode, Body: snippet}
	}
	return resp, targetURL, nil
}

func (c *Client) closeSSE() {
	c.sseMu.Lock()
	cancel := c.sseCancel
	c.sseCancel = nil
	c.ssePostEndpoint = ""
	c.sseMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func resolveSSEEndpoint(baseRaw, endpointRaw string, allowPrivate bool) (string, error) {
	baseURL, err := url.Parse(baseRaw)
	if err != nil {
		return "", fmt.Errorf("invalid sse base url: %w", err)
	}
	relURL, err := url.Parse(strings.TrimSpace(endpointRaw))
	if err != nil || strings.TrimSpace(endpointRaw) == "" {
		return "", errors.New("invalid sse endpoint event url")
	}
	resolved := baseURL.ResolveReference(relURL)
	if err := ValidateRemoteMCPURL(resolved.String(), allowPrivate); err != nil {
		return "", fmt.Errorf("unsafe sse endpoint url: %w", err)
	}
	return resolved.String(), nil
}

func parseRPCID(rawID json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(rawID))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	if idNum, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return idNum, true
	}
	var idStr string
	if err := json.Unmarshal(rawID, &idStr); err == nil {
		if idNum, err := strconv.ParseInt(idStr, 10, 64); err == nil {
			return idNum, true
		}
	}
	return 0, false
}

// ValidateRemoteMCPURL validates that a Remote MCP URL uses http/https, has no embedded credentials,
// and (unless allowPrivate is true) does not target loopback, private, or link-local addresses.
func ValidateRemoteMCPURL(rawURL string, allowPrivate bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("base_url is required for remote MCP server")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid remote MCP URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("remote MCP URL must use http or https scheme")
	}
	if parsed.User != nil {
		return errors.New("remote MCP URL must not contain embedded credentials")
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return errors.New("remote MCP URL must include a valid hostname")
	}
	if allowPrivate {
		return nil
	}

	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
		strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return errors.New("remote MCP URL cannot target private or local hostnames")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicMCPIP(ip) {
			return errors.New("remote MCP URL cannot target loopback, private, or link-local IP addresses")
		}
	}
	return nil
}

func isPublicMCPIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() && !addr.IsMulticast()
}

func newSafeMCPTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("invalid remote MCP destination")
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("remote MCP host could not be resolved: %w", err)
			}
			if len(addrs) == 0 {
				return nil, errors.New("remote MCP host has no IP addresses")
			}
			for _, a := range addrs {
				if a.Zone != "" || !isPublicMCPIP(a.IP) {
					return nil, errors.New("remote MCP destination must be a public network address")
				}
			}
			var lastErr error
			for _, a := range addrs {
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		},
	}
}

// buildSandboxedStdioEnv constructs a minimal, isolated environment for a stdio MCP subprocess
// without inheriting host environment variables or SSH agent sockets.
func buildSandboxedStdioEnv(explicit map[string]string, isolatedHome string) []string {
	pathVal := os.Getenv("PATH")
	if strings.TrimSpace(pathVal) == "" {
		pathVal = "/usr/local/bin:/usr/bin:/bin"
	}
	envMap := map[string]string{
		"PATH":   pathVal,
		"HOME":   isolatedHome,
		"TMPDIR": os.TempDir(),
		"LANG":   "C.UTF-8",
	}
	for k, v := range explicit {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if k == "SSH_AUTH_SOCK" || k == "SSH_AGENT_PID" || strings.HasPrefix(k, "CUAN_TASK_") {
			continue
		}
		envMap[k] = v
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func (c *Client) ensureStdioStarted(ctx context.Context) error {
	c.stdioMu.Lock()
	if c.stdioCmd != nil && c.stdioClosed != nil {
		select {
		case <-c.stdioClosed:
			// Process exited; restart below.
		default:
			c.stdioMu.Unlock()
			return nil
		}
	}

	command := strings.TrimSpace(c.cfg.Command)
	if command == "" {
		c.stdioMu.Unlock()
		return errors.New("mcp stdio command is required")
	}

	isolatedHome, err := os.MkdirTemp("", "cuan-mcp-stdio-*")
	if err != nil {
		if len(c.cfg.SecretFiles) > 0 {
			c.stdioMu.Unlock()
			return fmt.Errorf("create private MCP credential directory: %w", err)
		}
		isolatedHome = os.TempDir()
	}
	launchEnv := c.cfg.Env
	if len(c.cfg.SecretFiles) > 0 {
		launchEnv = make(map[string]string, len(c.cfg.Env)+len(c.cfg.SecretFiles))
		for key, value := range c.cfg.Env {
			launchEnv[key] = value
		}
		secretDir := filepath.Join(isolatedHome, ".cuan-secrets")
		if err := os.Mkdir(secretDir, 0o700); err != nil {
			if isolatedHome != os.TempDir() {
				_ = os.RemoveAll(isolatedHome)
			}
			c.stdioMu.Unlock()
			return errors.New("create private MCP credential directory")
		}
		for name, contents := range c.cfg.SecretFiles {
			path := filepath.Join(secretDir, name)
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				if isolatedHome != os.TempDir() {
					_ = os.RemoveAll(isolatedHome)
				}
				c.stdioMu.Unlock()
				return errors.New("materialize private MCP credential file")
			}
			_, writeErr := file.WriteString(contents)
			closeErr := file.Close()
			if writeErr != nil || closeErr != nil {
				if isolatedHome != os.TempDir() {
					_ = os.RemoveAll(isolatedHome)
				}
				c.stdioMu.Unlock()
				return errors.New("write private MCP credential file")
			}
			launchEnv[name] = path
		}
	}

	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, command, c.cfg.Args...)
	cmd.Env = buildSandboxedStdioEnv(launchEnv, isolatedHome)
	if strings.TrimSpace(c.cfg.WorkingDir) != "" {
		cmd.Dir = strings.TrimSpace(c.cfg.WorkingDir)
	} else {
		cmd.Dir = isolatedHome
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to open mcp stdio stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to open mcp stdio stdout: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderrBuf, limit: 4096}

	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to start mcp stdio process %q: %w", command, err)
	}

	closedCh := make(chan struct{})
	c.stdioCmd = cmd
	c.stdioStdin = stdin
	c.stdioCancel = cancel
	c.stdioClosed = closedCh
	c.stdioHomeDir = isolatedHome
	if c.stdioPending == nil {
		c.stdioPending = make(map[int64]chan sseRPCResult)
	}
	c.stdioMu.Unlock()

	go func() {
		defer close(closedCh)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var rpcResp jsonRPCResponse
			if uErr := json.Unmarshal([]byte(line), &rpcResp); uErr != nil {
				continue
			}
			if idNum, ok := parseRPCID(rpcResp.ID); ok {
				c.stdioMu.Lock()
				ch, exists := c.stdioPending[idNum]
				c.stdioMu.Unlock()
				if exists {
					select {
					case ch <- sseRPCResult{resp: &rpcResp}:
					default:
					}
				}
			}
		}
		waitErr := cmd.Wait()
		c.sessionMu.Lock()
		c.initialized = false
		c.sessionMu.Unlock()

		// Notify any pending callers if process exited unexpectedly.
		errMsg := "mcp stdio process exited"
		if waitErr != nil {
			errMsg = fmt.Sprintf("mcp stdio process exited: %v", waitErr)
		}
		if snippet := strings.TrimSpace(stderrBuf.String()); snippet != "" {
			errMsg += ": " + snippet
		}
		c.stdioMu.Lock()
		homeDir := ""
		var stdin io.WriteCloser
		if c.stdioCmd == cmd && c.stdioClosed == closedCh {
			homeDir = c.stdioHomeDir
			stdin = c.stdioStdin
			c.stdioHomeDir = ""
			c.stdioStdin = nil
			c.stdioCancel = nil
			c.stdioCmd = nil
			c.stdioClosed = nil
		}
		for id, ch := range c.stdioPending {
			select {
			case ch <- sseRPCResult{err: errors.New(errMsg)}:
			default:
			}
			delete(c.stdioPending, id)
		}
		c.stdioMu.Unlock()
		if stdin != nil {
			_ = stdin.Close()
		}
		if homeDir != "" && homeDir != os.TempDir() {
			_ = os.RemoveAll(homeDir)
		}
	}()

	select {
	case <-ctx.Done():
		c.closeStdio()
		return ctx.Err()
	default:
		return nil
	}
}

func (c *Client) writeStdioPayload(payload jsonRPCRequest) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to encode json-rpc request: %w", err)
	}
	data = append(data, '\n')

	c.stdioMu.Lock()
	stdin := c.stdioStdin
	c.stdioMu.Unlock()
	if stdin == nil {
		return errors.New("mcp stdio stdin is not open")
	}

	c.stdioWriteMu.Lock()
	defer c.stdioWriteMu.Unlock()
	if _, err := stdin.Write(data); err != nil {
		return fmt.Errorf("failed to write mcp stdio request: %w", err)
	}
	return nil
}

func (c *Client) callStdioJSONRPC(ctx context.Context, reqID int64, payload jsonRPCRequest) (*jsonRPCResponse, error) {
	ch := make(chan sseRPCResult, 1)
	c.stdioMu.Lock()
	if c.stdioPending == nil {
		c.stdioPending = make(map[int64]chan sseRPCResult)
	}
	c.stdioPending[reqID] = ch
	closedCh := c.stdioClosed
	c.stdioMu.Unlock()

	defer func() {
		c.stdioMu.Lock()
		delete(c.stdioPending, reqID)
		c.stdioMu.Unlock()
	}()

	if err := c.writeStdioPayload(payload); err != nil {
		return nil, err
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if res.resp == nil {
			return nil, errors.New("empty mcp stdio json-rpc response")
		}
		if res.resp.Error != nil {
			return nil, fmt.Errorf("mcp rpc error %d: %s", res.resp.Error.Code, res.resp.Error.Message)
		}
		return res.resp, nil
	case <-closedCh:
		select {
		case res := <-ch:
			if res.err != nil {
				return nil, res.err
			}
			if res.resp != nil {
				if res.resp.Error != nil {
					return nil, fmt.Errorf("mcp rpc error %d: %s", res.resp.Error.Code, res.resp.Error.Message)
				}
				return res.resp, nil
			}
		default:
		}
		return nil, errors.New("mcp stdio process closed before response arrived")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Client) sendStdioNotification(ctx context.Context, payload jsonRPCRequest) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return c.writeStdioPayload(payload)
}

func (c *Client) closeStdio() {
	c.stdioMu.Lock()
	stdin := c.stdioStdin
	cancel := c.stdioCancel
	closedCh := c.stdioClosed
	homeDir := c.stdioHomeDir
	c.stdioStdin = nil
	c.stdioCancel = nil
	c.stdioCmd = nil
	c.stdioClosed = nil
	c.stdioHomeDir = ""
	c.stdioMu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
	if closedCh != nil {
		select {
		case <-closedCh:
		case <-time.After(2 * time.Second):
		}
	}
	if homeDir != "" && homeDir != os.TempDir() {
		_ = os.RemoveAll(homeDir)
	}
}

type limitedWriter struct {
	mu    sync.Mutex
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() < w.limit {
		rem := w.limit - w.buf.Len()
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}
