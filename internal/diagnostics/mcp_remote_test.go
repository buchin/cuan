package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/mcp"
)

func TestRunMCP_ExposesAndExecutesRemoteMCPTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/remote-tools":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"tools": []mcp.ToolDefinition{
					{
						Name:        "tebar_send_broadcast",
						Description: "Send broadcast via Tebar MCP",
						InputSchema: map[string]any{"type": "object"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-tools/call":
			var req struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(mcp.ToolCallResponse{
				IsError: false,
				Content: []mcp.ToolContent{{Type: "text", Text: "executed:" + req.Name}},
			})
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

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tebar_send_broadcast","arguments":{"msg":"halo"}}}`,
	}, "\n") + "\n"

	var out, errOut bytes.Buffer
	if code := RunMCP(strings.NewReader(reqs), &out, &errOut); code != 0 {
		t.Fatalf("RunMCP exited with code %d: %s", code, errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "tebar_send_broadcast") {
		t.Fatalf("expected tools/list to expose tebar_send_broadcast, got %s", lines[0])
	}
	if !strings.Contains(lines[1], "executed:tebar_send_broadcast") {
		t.Fatalf("expected tools/call to execute tebar_send_broadcast, got %s", lines[1])
	}
}
