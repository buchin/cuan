package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/mcp"
)

func TestRemoteMCPToolExecutionTimeoutConfiguration(t *testing.T) {
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "")
	if got := configuredRemoteMCPToolExecutionTimeout(); got != 30*time.Minute {
		t.Fatalf("default remote MCP task timeout = %s, want 30m", got)
	}
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "90m")
	if got := configuredRemoteMCPToolExecutionTimeout(); got != 90*time.Minute {
		t.Fatalf("configured remote MCP task timeout = %s, want 90m", got)
	}
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "25h")
	if got := configuredRemoteMCPToolExecutionTimeout(); got != 30*time.Minute {
		t.Fatalf("out-of-range timeout should use default, got %s", got)
	}
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "not-a-duration")
	if got := configuredRemoteMCPToolExecutionTimeout(); got != 30*time.Minute {
		t.Fatalf("invalid timeout should use default, got %s", got)
	}
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "")
	ctx, cancel := remoteMCPToolExecutionContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < 29*time.Minute {
		t.Fatalf("remote MCP task timeout is too short: deadline=%v present=%v", deadline, ok)
	}
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("remote MCP tool execution context must remain bounded")
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("remote MCP tool execution context started expired: %v", err)
	}
	parent, stopParent := context.WithCancel(context.Background())
	cancelled, stopChild := remoteMCPToolExecutionContext(parent)
	stopParent()
	defer stopChild()
	select {
	case <-cancelled.Done():
	case <-time.After(time.Second):
		t.Fatal("remote MCP execution did not inherit caller cancellation")
	}
}

func TestRunMCPForwardsCancellationNotificationToRequestContext(t *testing.T) {
	var output bytes.Buffer
	var observed error
	started := make(chan struct{})
	done := make(chan struct{})
	input, inputWriter := io.Pipe()
	defer input.Close()
	runDone := make(chan int, 1)
	go func() {
		runDone <- runMCP(input, &output, &output, func(ctx context.Context, req jsonRPCRequest, out io.Writer) {
			close(started)
			<-ctx.Done()
			observed = ctx.Err()
			close(done)
			sendResponse(out, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: -32800, Message: "Request cancelled"}})
		})
	}()
	if _, err := io.WriteString(inputWriter, "{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"long_tool\"}\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request handler did not start")
	}
	if _, err := io.WriteString(inputWriter, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/cancelled\",\"params\":{\"requestId\":7,\"reason\":\"caller stopped\"}}\n"); err != nil {
		t.Fatal(err)
	}
	if err := inputWriter.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-runDone:
		if code != 0 {
			t.Fatalf("runMCP returned %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("runMCP did not finish after cancellation")
	}
	select {
	case <-done:
	default:
		t.Fatal("request handler did not observe MCP cancellation")
	}
	if !errors.Is(observed, context.Canceled) {
		t.Fatalf("handler cancellation = %v, want context.Canceled", observed)
	}
	if !strings.Contains(output.String(), "Request cancelled") {
		t.Fatalf("cancelled handler did not return its response: %s", output.String())
	}
}

func TestRunMCP_ExposesAndExecutesRemoteMCPTools(t *testing.T) {
	t.Setenv("CUAN_MCP_TASK_TIMEOUT", "45m")
	remoteToolListFails := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/remote-tools":
			if remoteToolListFails {
				http.Error(w, "private upstream diagnostic", http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "success",
				"warnings": []mcp.RemoteMCPContextWarning{{ConnectorID: "offline-http", ConnectorName: "Offline", Capability: "tools", Message: "The configured connector could not load its tools."}},
				"tools": []mcp.ToolDefinition{
					{
						Name:         "tebar_send_broadcast",
						AppID:        "tebar-http",
						AppName:      "Tebar",
						Title:        "Send broadcast",
						Description:  "Send broadcast via Tebar MCP",
						InputSchema:  map[string]any{"type": "object"},
						OutputSchema: map[string]any{"type": "object", "properties": map[string]any{"broadcast_id": map[string]any{"type": "string"}}},
						Annotations:  map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": true},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-tools/call":
			time.Sleep(60 * time.Millisecond)
			var req struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(mcp.ToolCallResponse{
				IsError: false,
				Content: []mcp.ToolContent{{Type: "text", Text: "executed:" + req.Name}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/remote-context":
			payload := mcp.RemoteMCPContext{
				Warnings: []mcp.RemoteMCPContextWarning{{ConnectorID: "mcp_calendar", ConnectorName: "Calendar", Capability: "resources", Message: "The connected server could not provide this MCP capability."}},
			}
			switch mcp.RemoteMCPContextKind(r.URL.Query().Get("kind")) {
			case mcp.RemoteMCPResources:
				payload.Resources = []map[string]any{{"uri": "cuan-remote-mcp://resource-1", "name": "Current notes", "mimeType": "text/plain"}}
			case mcp.RemoteMCPResourceTemplates:
				payload.ResourceTemplates = []map[string]any{{"uriTemplate": "cuan-remote-mcp://6e6f746573/notes://projects/{id}{?language}", "name": "Project notes"}}
			case mcp.RemoteMCPPrompts:
				payload.Prompts = []map[string]any{{"name": "cuan_remote_mcp.connector.summarize", "description": "Summarize a topic", "arguments": []map[string]any{{"name": "topic", "required": true}}}}
			default:
				t.Errorf("bridged discovery did not select a context kind: %s", r.URL.RawQuery)
				http.Error(w, "missing context kind", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(payload)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-context/resources/read":
			var req struct {
				URI string `json:"uri"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"contents": []map[string]any{{"uri": req.URI, "mimeType": "text/plain", "text": "remote notes"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-context/prompts/get":
			var req struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"description": req.Name, "messages": []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": req.Arguments["topic"]}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevClient := globalCuanClient
	prevCfg := cachedCuanConfig
	SetCuanClientConfig(srv.URL, "test-token")
	defer func() {
		globalCuanClient = prevClient
		cachedCuanConfig = prevCfg
	}()
	globalCuanClient.HTTPClient.Timeout = 10 * time.Millisecond

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tebar_send_broadcast","arguments":{"msg":"halo"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"cuan-remote-mcp://resource-1"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"prompts/get","params":{"name":"cuan_remote_mcp.connector.summarize","arguments":{"topic":"launch"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"inspect_connector_tools","arguments":{"connector":"tebar"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"inspect_connector_tools","arguments":{"connector":"Dojo"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"inspect_connector_tools","arguments":{"connector":"Offline"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"resources/templates/list"}`,
		`{"jsonrpc":"2.0","id":13,"method":"resources/read","params":{"uri":"cuan-remote-mcp://6e6f746573/notes://projects/7?language=id"}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunMCP(strings.NewReader(reqs), &out, &errOut); code != 0 {
		t.Fatalf("RunMCP exited with code %d: %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 11 {
		t.Fatalf("expected 11 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "tebar_send_broadcast") || !strings.Contains(lines[0], "outputSchema") || !strings.Contains(lines[0], "idempotentHint") || !strings.Contains(lines[0], "Send broadcast") {
		t.Fatalf("expected tools/list to preserve standard MCP tool metadata, got %s", lines[0])
	}
	if !strings.Contains(lines[1], "executed:tebar_send_broadcast") {
		t.Fatalf("expected tools/call to execute tebar_send_broadcast, got %s", lines[1])
	}
	if !strings.Contains(lines[2], "cuan-remote-mcp://resource-1") || !strings.Contains(lines[2], "cuanWarnings") || !strings.Contains(lines[3], "remote notes") {
		t.Fatalf("expected remote MCP resource discovery and read, got %s / %s", lines[2], lines[3])
	}
	if !strings.Contains(lines[4], "cuan_remote_mcp.connector.summarize") || strings.Contains(lines[4], "cuanWarnings") || !strings.Contains(lines[5], "launch") {
		t.Fatalf("expected remote MCP prompt discovery and expansion, got %s / %s", lines[4], lines[5])
	}
	if !strings.Contains(lines[6], "tebar_send_broadcast") || !strings.Contains(lines[6], "tebar-http") ||
		!strings.Contains(lines[7], "no_available_tools") || strings.Contains(lines[7], "tebar_send_broadcast") {
		t.Fatalf("unexpected scoped connector inventory: %s / %s", lines[6], lines[7])
	}
	if !strings.Contains(lines[0], "cuanWarnings") || !strings.Contains(lines[8], "discovery_unavailable") ||
		!strings.Contains(lines[8], "offline-http") || strings.Contains(lines[7], "offline-http") {
		t.Fatalf("connector outage was hidden or reported against an unrelated connector: %s / %s", lines[7], lines[8])
	}
	if !strings.Contains(lines[9], "resourceTemplates") || !strings.Contains(lines[9], "notes://projects/{id}{?language}") || strings.Contains(lines[9], "cuanWarnings") ||
		!strings.Contains(lines[10], "notes://projects/7?language=id") || !strings.Contains(lines[10], "remote notes") {
		t.Fatalf("expected template discovery and expanded resource read, got %s / %s", lines[9], lines[10])
	}

	remoteToolListFails = true
	var failureOut bytes.Buffer
	if code := RunMCP(strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`+"\n"+
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"inspect_connector_tools","arguments":{"connector":"Dojo"}}}`+"\n"), &failureOut, &errOut); code != 0 {
		t.Fatalf("RunMCP with failed remote tool discovery exited with code %d: %s", code, errOut.String())
	}
	if !strings.Contains(failureOut.String(), "cuanWarnings") || !strings.Contains(failureOut.String(), "remote tool discovery failed") || strings.Contains(failureOut.String(), "no_available_tools") || strings.Contains(failureOut.String(), "private upstream diagnostic") {
		t.Fatalf("remote MCP discovery failure was hidden or leaked its response body: %s", failureOut.String())
	}
}
