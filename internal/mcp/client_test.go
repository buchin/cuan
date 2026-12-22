package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type fixtureOAuthHandler struct {
	token          string
	authorizeCalls int
}

func (h *fixtureOAuthHandler) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.token}), nil
}

func (h *fixtureOAuthHandler) Authorize(_ context.Context, _ *http.Request, response *http.Response) error {
	h.authorizeCalls++
	_ = response.Body.Close()
	h.token = "fresh-access-token"
	return nil
}

func TestMCPClient_DiscoverTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp/tools" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"tools": []ToolDefinition{
				{
					Name:        "tebar_broadcast_message",
					Description: "Send automated WhatsApp notification through Tebar.app",
					InputSchema: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"phone":   map[string]interface{}{"type": "string"},
							"message": map[string]interface{}{"type": "string"},
						},
						"required": []string{"phone", "message"},
					},
				},
				{
					Name:        "tebar_check_order",
					Description: "Inspect buyer order status on Tebar.app",
				},
			},
		})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		ID:        "tebar_prod",
		Name:      "Tebar.app Gateway",
		BaseURL:   server.URL,
		APIKey:    "test-secret-key",
		Transport: TransportHTTP,
	}, server.Client())

	ctx := context.Background()
	tools, err := client.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("unexpected DiscoverTools error: %v", err)
	}

	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools))
	}
	if tools[0].Name != "tebar_broadcast_message" {
		t.Errorf("expected first tool tebar_broadcast_message, got %s", tools[0].Name)
	}

	// Verify caching
	cached := client.GetCachedTools()
	if len(cached) != 2 {
		t.Errorf("expected 2 cached tools, got %d", len(cached))
	}
}

func TestMCPClientDiscoversOnlyCompleteToolCatalogs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		pageCount int
		wantError string
		oauth     bool
	}{
		{name: "complete at page limit", pageCount: mcpMaxListPages},
		{name: "complete with standard OAuth", pageCount: 2, oauth: true},
		{name: "more pages than allowed", pageCount: mcpMaxListPages, wantError: "too many tools/list pages"},
		{name: "repeated cursor", pageCount: 2, wantError: "repeated cursor"},
		{name: "missing continuation page", pageCount: 2, wantError: "incomplete MCP list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests, legacyCalls atomic.Int32
			pageCursor := func(page int) string { return fmt.Sprintf("next +/ page %d", page) }
			tool := func(name string) []map[string]any {
				return []map[string]any{{"name": name, "inputSchema": map[string]any{"type": "object"}}}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.oauth && r.Header.Get("Authorization") != "Bearer fixture-access-token" {
					http.Error(w, "missing OAuth token", http.StatusUnauthorized)
					return
				}
				if r.URL.Path == "/mcp/tools" {
					legacyCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"tools":[{"name":"legacy-only"}]}`))
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						Cursor          string `json:"cursor"`
						ProtocolVersion string `json:"protocolVersion"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				var result any
				switch req.Method {
				case "server/discover":
					result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
				case "initialize":
					result = map[string]any{"protocolVersion": req.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1.0"}}
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
					return
				case "tools/list":
					page := int(requests.Add(1)) - 1 // First discovery seeds the cache.
					if page == 0 {
						result = map[string]any{"tools": tool("saved-tool")}
						break
					}
					if page > 1 && req.Params.Cursor != pageCursor(page-1) {
						t.Errorf("page %d cursor changed: %q", page, req.Params.Cursor)
					}
					payload := map[string]any{"tools": tool(fmt.Sprintf("tool-%d", page))}
					if page < tc.pageCount || tc.wantError != "" {
						payload["nextCursor"] = pageCursor(page)
					}
					if page == 2 {
						switch tc.name {
						case "repeated cursor":
							payload["nextCursor"] = pageCursor(1)
						case "missing continuation page":
							http.NotFound(w, r)
							return
						}
					}
					result = payload
				default:
					t.Errorf("unexpected MCP request %q", req.Method)
					http.Error(w, "unexpected method", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
			}))
			defer server.Close()
			cfg := ServerConfig{BaseURL: server.URL, Transport: TransportHTTP}
			if tc.oauth {
				cfg.OAuthHandler = &fixtureOAuthHandler{token: "fixture-access-token"}
			}
			client := NewClient(cfg, server.Client())
			defer client.Close()

			if tools, err := client.DiscoverTools(context.Background()); err != nil || len(tools) != 1 || tools[0].Name != "saved-tool" {
				t.Fatalf("seed the catalog: tools=%v err=%v", tools, err)
			}
			tools, err := client.DiscoverTools(context.Background())
			cached := client.GetCachedTools()
			if tc.wantError == "" {
				if err != nil || len(tools) != tc.pageCount || len(cached) != tc.pageCount || cached[len(cached)-1].Name != fmt.Sprintf("tool-%d", tc.pageCount) {
					t.Fatalf("complete catalog not published: tools=%d cached=%d err=%v", len(tools), len(cached), err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || len(tools) != 0 {
					t.Fatalf("incomplete catalog reported as usable: tools=%d err=%v", len(tools), err)
				}
				if len(cached) != 1 || cached[0].Name != "saved-tool" {
					t.Fatalf("incomplete discovery replaced the cached catalog: %v", cached)
				}
			}
			if got := int(requests.Load()) - 1; got != tc.pageCount || legacyCalls.Load() != 0 {
				t.Fatalf("unexpected list requests: pages=%d legacy=%d", got, legacyCalls.Load())
			}
		})
	}
}

func TestMCPClient_DiscoverToolsWithProviderHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp/tools" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Tenant-Key") != "tenant-secret" || r.Header.Get("X-Workspace") != "team-7" {
			http.Error(w, "missing provider headers", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tools": []ToolDefinition{{Name: "read_record"}}})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		BaseURL:   server.URL,
		Transport: TransportHTTP,
		Headers: map[string]string{
			"X-Tenant-Key": "tenant-secret",
			"X-Workspace":  "team-7",
		},
	}, server.Client())
	defer client.Close()

	tools, err := client.DiscoverTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "read_record" {
		t.Fatalf("discover with provider headers = (%+v, %v)", tools, err)
	}
}

func TestMCPClientRejectsUnsafeProviderHeaders(t *testing.T) {
	for name, value := range map[string]string{
		"Bad Header": "x",
		"Host":       "attacker.example",
		"X-Token":    "one\r\nAuthorization: Bearer stolen",
	} {
		client := NewClient(ServerConfig{Headers: map[string]string{name: value}})
		req, err := http.NewRequest(http.MethodGet, "https://mcp.example/mcp", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.setHeaders(req); err == nil {
			t.Errorf("expected unsafe header %q to be rejected", name)
		}
		client.Close()
	}
	client := NewClient(ServerConfig{Headers: map[string]string{"X-Workspace": "a", "x-workspace": "b"}})
	req, err := http.NewRequest(http.MethodGet, "https://mcp.example/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.setHeaders(req); err == nil {
		t.Fatal("duplicate case-insensitive header names should be rejected")
	}
	client.Close()
}

func TestMCPClientRedactsCustomHeaderValuesFromServerErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tenant-Key") != "sensitive-tenant-token" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		http.Error(w, "invalid tenant token sensitive-tenant-token", http.StatusUnauthorized)
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		BaseURL:   server.URL,
		Transport: TransportHTTP,
		Headers:   map[string]string{"X-Tenant-Key": "sensitive-tenant-token"},
	}, server.Client())
	defer client.Close()

	_, err := client.DiscoverTools(context.Background())
	if err == nil || strings.Contains(err.Error(), "sensitive-tenant-token") || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("server error should redact custom header values, got %v", err)
	}
}

func TestMCPClientRefreshesOAuthBearerForRemoteMCP(t *testing.T) {
	var calls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse token form: %v", err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-fixture" || r.Form.Get("client_id") != "client-fixture" || r.Form.Get("client_secret") != "secret-fixture" {
			t.Errorf("unexpected OAuth refresh form: %#v", r.Form)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-fixture","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	c := NewClient(ServerConfig{
		Env: map[string]string{
			"MCP_OAUTH_CLIENT_ID":     "client-fixture",
			"MCP_OAUTH_CLIENT_SECRET": "secret-fixture",
			"MCP_OAUTH_REFRESH_TOKEN": "refresh-fixture",
			"MCP_OAUTH_TOKEN_URL":     server.URL + "/token",
		},
	}, server.Client())
	defer c.Close()

	for i := 0; i < 2; i++ {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://mcp.example/mcp", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.setHeaders(req); err != nil {
			t.Fatalf("set headers: %v", err)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer access-fixture" {
			t.Fatalf("authorization header = %q", got)
		}
	}
	if calls != 1 {
		t.Fatalf("expected a single cached token refresh, got %d", calls)
	}
}

func TestMCPClientRefreshesPublicOAuthClientAndPersistsRotatedToken(t *testing.T) {
	var calls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse token form: %v", err)
		}
		if r.Form.Get("client_id") != "public-client" || r.Form.Get("client_secret") != "" || r.Form.Get("refresh_token") != "refresh-old" {
			t.Errorf("unexpected public OAuth refresh form: %#v", r.Form)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-new","refresh_token":"refresh-new","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	var persistedID, persistedPrevious, persistedRotated string
	c := NewClient(ServerConfig{
		ID: "mcp_fixture",
		Env: map[string]string{
			"MCP_OAUTH_CLIENT_ID":     "public-client",
			"MCP_OAUTH_REFRESH_TOKEN": "refresh-old",
			"MCP_OAUTH_TOKEN_URL":     server.URL,
		},
		PersistOAuthRefreshToken: func(id, previous, rotated string) error {
			persistedID, persistedPrevious, persistedRotated = id, previous, rotated
			return nil
		},
	}, server.Client())
	defer c.Close()

	got, err := c.bearerToken(context.Background())
	if err != nil {
		t.Fatalf("refresh public OAuth client: %v", err)
	}
	if got != "access-new" {
		t.Fatalf("access token = %q", got)
	}
	if calls != 1 || persistedID != "mcp_fixture" || persistedPrevious != "refresh-old" || persistedRotated != "refresh-new" {
		t.Fatalf("refresh calls=%d persisted=(%q,%q,%q)", calls, persistedID, persistedPrevious, persistedRotated)
	}
	if got := c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]; got != "refresh-new" {
		t.Fatalf("in-memory refresh token = %q", got)
	}
}

func TestMCPClientRejectsUnsafeOAuthTokenURL(t *testing.T) {
	c := NewClient(ServerConfig{Env: map[string]string{
		"MCP_OAUTH_CLIENT_ID":     "client-fixture",
		"MCP_OAUTH_CLIENT_SECRET": "secret-fixture",
		"MCP_OAUTH_REFRESH_TOKEN": "refresh-fixture",
		"MCP_OAUTH_TOKEN_URL":     "http://127.0.0.1/token",
	}})
	defer c.Close()
	if _, err := c.bearerToken(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("unsafe token endpoint should fail closed, got %v", err)
	}
}

func TestMCPClient_ExecuteTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp/tools/call" {
			http.NotFound(w, r)
			return
		}

		var req map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&req)

		toolName, _ := req["name"].(string)
		if toolName != "tebar_broadcast_message" {
			http.Error(w, "unknown tool", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ToolCallResponse{
			Content: []ToolContent{
				{
					Type: "text",
					Text: "Message successfully queued for delivery to +628123456789 (MessageID: msg_9941)",
				},
			},
			IsError: false,
		})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		ID:      "tebar_prod",
		BaseURL: server.URL,
	}, server.Client())

	resp, err := client.ExecuteTool(context.Background(), "tebar_broadcast_message", map[string]interface{}{
		"phone":   "+628123456789",
		"message": "Halo, pesanan Anda #1029 sedang diproses!",
	})
	if err != nil {
		t.Fatalf("ExecuteTool failed: %v", err)
	}

	if resp.IsError {
		t.Errorf("expected IsError = false, got true")
	}
	if len(resp.Content) == 0 || resp.Content[0].Text == "" {
		t.Fatalf("expected non-empty response content: %+v", resp)
	}
}

func TestMCPClient_StreamableHTTP_DiscoverAndExecuteJSON(t *testing.T) {
	var mu sync.Mutex
	var methods []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			t.Errorf("unexpected path %s; want /mcp", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s; want POST", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tb_live_test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		accept := r.Header.Get("Accept")
		if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
			t.Errorf("expected Accept header with json and event-stream, got %q", accept)
		}

		var req struct {
			JSONRPC string                 `json:"jsonrpc"`
			ID      json.RawMessage        `json:"id"`
			Method  string                 `json:"method"`
			Params  map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mu.Lock()
		methods = append(methods, req.Method)
		mu.Unlock()
		if req.Method == "server/discover" {
			if got := r.Header.Get("MCP-Protocol-Version"); got != mcpCurrentProtocolVersion {
				t.Errorf("discovery request protocol version = %q", got)
			}
		} else if req.Method == "initialize" {
			if got := r.Header.Get("MCP-Protocol-Version"); got != "" {
				t.Errorf("initialize unexpectedly carried MCP-Protocol-Version: %q", got)
			}
		} else if got := r.Header.Get("MCP-Protocol-Version"); got != mcpLegacyProtocolVersion {
			t.Errorf("legacy request protocol version = %q", got)
		}

		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-tebar-001")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"protocolVersion": "2025-11-25",
					"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
					"serverInfo":      map[string]string{"name": "tebar-mcp", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			if got := r.Header.Get("Mcp-Session-Id"); got != "sess-tebar-001" {
				t.Errorf("expected Mcp-Session-Id sess-tebar-001 on notification, got %q", got)
			}
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if got := r.Header.Get("Mcp-Session-Id"); got != "sess-tebar-001" {
				t.Errorf("expected Mcp-Session-Id sess-tebar-001 on tools/list, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"tools": []map[string]interface{}{
						{
							"name":        "tebar_schedule_post",
							"title":       "Schedule social post",
							"description": "Schedule a post across social platforms",
							"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": true},
							"inputSchema": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"caption": map[string]interface{}{"type": "string"},
								},
							},
							"outputSchema": map[string]any{"type": "object", "properties": map[string]any{"post_id": map[string]any{"type": "string"}}},
						},
					},
				},
			})
		case "tools/call":
			if got := r.Header.Get("Mcp-Session-Id"); got != "sess-tebar-001" {
				t.Errorf("expected Mcp-Session-Id sess-tebar-001 on tools/call, got %q", got)
			}
			name, _ := req.Params["name"].(string)
			args, _ := req.Params["arguments"].(map[string]interface{})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"content": []map[string]interface{}{
						{"type": "text", "text": fmt.Sprintf("scheduled %s: %v", name, args["caption"])},
					},
					"isError": false,
				},
			})
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		ID:      "tebar",
		Name:    "Tebar",
		BaseURL: server.URL + "/mcp",
		APIKey:  "tb_live_test",
	}, server.Client())

	tools, err := client.DiscoverTools(context.Background())
	if err != nil {
		t.Fatalf("DiscoverTools failed: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "tebar_schedule_post" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if tools[0].InputSchema == nil || tools[0].InputSchema["type"] != "object" {
		t.Fatalf("expected inputSchema to be parsed into InputSchema, got %+v", tools[0].InputSchema)
	}
	if tools[0].Title != "Schedule social post" || tools[0].OutputSchema["type"] != "object" || tools[0].Annotations["idempotentHint"] != true {
		t.Fatalf("expected standard MCP tool metadata to be preserved, got %+v", tools[0])
	}

	resp, err := client.ExecuteTool(context.Background(), "tebar_schedule_post", map[string]interface{}{
		"caption": "Promo Jumat Berkah",
	})
	if err != nil {
		t.Fatalf("ExecuteTool failed: %v", err)
	}
	if resp.IsError || len(resp.Content) != 1 || !strings.Contains(resp.Content[0].Text, "Promo Jumat Berkah") {
		t.Fatalf("unexpected ExecuteTool response: %+v", resp)
	}

	expectedOrder := []string{"server/discover", "initialize", "notifications/initialized", "tools/list", "tools/call"}
	if strings.Join(methods, ",") != strings.Join(expectedOrder, ",") {
		t.Fatalf("unexpected RPC call sequence: got %v, want %v", methods, expectedOrder)
	}
}

func TestMCPClient_StreamableHTTP_2026StatelessLifecycle(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			t.Errorf("unexpected MCP request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		methods = append(methods, req.Method)
		if got := r.Header.Get("MCP-Protocol-Version"); got != mcpCurrentProtocolVersion {
			t.Errorf("protocol version header = %q", got)
		}
		if got := r.Header.Get("Mcp-Method"); got != req.Method {
			t.Errorf("method header = %q, request method = %q", got, req.Method)
		}
		meta, _ := req.Params["_meta"].(map[string]interface{})
		if got := meta["io.modelcontextprotocol/protocolVersion"]; got != mcpCurrentProtocolVersion {
			t.Errorf("request protocol version metadata = %#v", got)
		}
		if _, exists := r.Header[http.CanonicalHeaderKey("Mcp-Session-Id")]; exists {
			t.Errorf("stateless MCP request unexpectedly carried a session ID")
		}

		var result interface{}
		switch req.Method {
		case "server/discover":
			result = map[string]interface{}{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]interface{}{}}
		case "tools/list":
			result = map[string]interface{}{"tools": []map[string]interface{}{{"name": "read_status", "inputSchema": map[string]interface{}{"type": "object"}}}}
		case "tools/call":
			if got := r.Header.Get("Mcp-Name"); got != "read_status" {
				t.Errorf("tool name header = %q", got)
			}
			result = map[string]interface{}{
				"content": []map[string]any{
					{"type": "text", "text": "ready"},
					{"type": "image", "data": "aW1hZ2U=", "mimeType": "image/png"},
					{"type": "resource_link", "uri": "file:///receipt.pdf", "name": "receipt"},
				},
				"structuredContent": map[string]any{"status": "ready"},
			}
		default:
			t.Errorf("unexpected RPC method %q", req.Method)
			http.Error(w, "unknown method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp", Transport: TransportHTTP}, server.Client())
	defer client.Close()
	tools, err := client.DiscoverTools(context.Background())
	if err != nil {
		t.Fatalf("DiscoverTools failed: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "read_status" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	response, err := client.ExecuteTool(context.Background(), "read_status", nil)
	if err != nil {
		t.Fatalf("ExecuteTool failed: %v", err)
	}
	if response.IsError || len(response.Content) != 3 || response.Content[0].Text != "ready" || response.StructuredContent["status"] != "ready" {
		t.Fatalf("unexpected tool result: %+v", response)
	}
	if response.Content[1].Data != "aW1hZ2U=" || response.Content[1].MimeType != "image/png" || response.Content[2].URI != "file:///receipt.pdf" {
		t.Fatalf("MCP image/resource content was not preserved: %+v", response.Content)
	}
	if got := strings.Join(methods, ","); got != "server/discover,tools/list,tools/call" {
		t.Fatalf("unexpected RPC sequence: %s", got)
	}
}

func TestMCPClient_StreamableHTTPTasksPollUntilComplete(t *testing.T) {
	var getCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if got := r.Header.Get("Mcp-Method"); got != req.Method {
			t.Errorf("Mcp-Method = %q, request method = %q", got, req.Method)
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			meta, _ := req.Params["_meta"].(map[string]any)
			caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
			extensions, _ := caps["extensions"].(map[string]any)
			if _, ok := extensions[mcpTasksExtension]; !ok {
				t.Errorf("tools/call did not declare MCP Tasks capability: %#v", meta)
			}
			result = map[string]any{"resultType": "task", "taskId": "fixture-task-1", "status": "working", "pollIntervalMs": 1, "ttlMs": 60000}
		case "tasks/get":
			if got := r.Header.Get("Mcp-Name"); got != "fixture-task-1" {
				t.Errorf("task routing header = %q", got)
			}
			if req.Params["taskId"] != "fixture-task-1" {
				t.Errorf("task ID param = %#v", req.Params["taskId"])
			}
			getCalls++
			if getCalls == 1 {
				result = map[string]any{"resultType": "complete", "status": "working", "pollIntervalMs": 1}
			} else {
				result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "export ready"}}, "structuredContent": map[string]any{"url": "https://files.example/export.csv"}}}
			}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	response, err := client.ExecuteTool(context.Background(), "start_export", map[string]any{"format": "csv"})
	if err != nil {
		t.Fatalf("ExecuteTool with MCP Tasks failed: %v", err)
	}
	if response == nil || response.ResultType != "complete" || len(response.Content) != 1 || response.Content[0].Text != "export ready" || response.StructuredContent["url"] != "https://files.example/export.csv" {
		t.Fatalf("unexpected completed MCP task: %+v", response)
	}
	if getCalls != 2 {
		t.Fatalf("MCP task was polled %d times, want 2", getCalls)
	}
}

func TestMCPClient_StreamableHTTPTaskRetriesTransientStatusRead(t *testing.T) {
	var getCalls, cancelCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			result = map[string]any{"resultType": "task", "taskId": "recoverable-task-1", "status": "working", "pollIntervalMs": 1}
		case "tasks/get":
			getCalls++
			if getCalls == 1 {
				http.Error(w, "temporary provider outage", http.StatusServiceUnavailable)
				return
			}
			if getCalls == 2 {
				result = map[string]any{"resultType": "complete", "status": "working", "pollIntervalMs": 1}
			} else {
				result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "job finished"}}}}
			}
		case "tasks/cancel":
			cancelCalls++
			result = map[string]any{"resultType": "complete"}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	response, err := client.ExecuteTool(context.Background(), "start_job", nil)
	if err != nil {
		t.Fatalf("task did not recover from a temporary status-read failure: %v", err)
	}
	if response == nil || response.ResultType != "complete" || len(response.Content) != 1 || response.Content[0].Text != "job finished" {
		t.Fatalf("unexpected completed task response: %+v", response)
	}
	if getCalls != 3 {
		t.Fatalf("tasks/get calls=%d, want transient failure followed by two successful polls", getCalls)
	}
	if cancelCalls != 0 {
		t.Fatalf("temporary read failure cancelled the running provider task %d times", cancelCalls)
	}
}

func TestMCPClient_StreamableHTTPTaskCheckpointResumesWithoutRepeatingToolCall(t *testing.T) {
	var toolCalls, getCalls, cancelCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			toolCalls++
			result = map[string]any{"resultType": "task", "taskId": "restart-resume-task", "status": "working", "pollIntervalMs": 1}
		case "tasks/get":
			getCalls++
			if getCalls == 1 {
				http.Error(w, "temporary authorization outage", http.StatusForbidden)
				return
			}
			result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "finished after restart"}}}}
		case "tasks/cancel":
			cancelCalls++
			result = map[string]any{"resultType": "complete"}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	var savedState string
	var savedCompleted bool
	first := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	_, firstErr := first.ExecuteTool(WithTaskCheckpoint(context.Background(), func(_ context.Context, checkpoint TaskCheckpoint) error {
		savedState = checkpoint.RequestState
		return nil
	}), "start_job", map[string]any{"job": "build-1"})
	first.Close()
	if firstErr == nil || !strings.Contains(firstErr.Error(), "status could not be read") {
		t.Fatalf("expected the first process to stop after a nonretryable status error, got %v", firstErr)
	}
	if savedState == "" {
		t.Fatal("provider task handle was not checkpointed before the first status read")
	}

	second := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	response, err := second.ExecuteToolWithInput(WithTaskCheckpoint(context.Background(), func(_ context.Context, checkpoint TaskCheckpoint) error {
		if checkpoint.RequestState == "" {
			t.Fatal("resume checkpoint lost provider request state")
		}
		if checkpoint.Response != nil && checkpoint.Response.ResultType == "complete" {
			savedCompleted = true
		}
		return nil
	}), "start_job", nil, savedState, nil)
	second.Close()
	if err != nil || response == nil || response.ResultType != "complete" || response.Content[0].Text != "finished after restart" {
		t.Fatalf("saved provider task did not resume in a new client: response=%+v error=%v", response, err)
	}
	if !savedCompleted || toolCalls != 1 || getCalls != 2 || cancelCalls != 0 {
		t.Fatalf("resume did not preserve one provider call: checkpoint_complete=%t tools/call=%d tasks/get=%d tasks/cancel=%d", savedCompleted, toolCalls, getCalls, cancelCalls)
	}
}

func TestMCPClient_StreamableHTTPTaskInputCanResume(t *testing.T) {
	var updateCalls, getCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			result = map[string]any{"resultType": "task", "taskId": "fixture-task-input", "status": "working", "pollIntervalMs": 1}
		case "tasks/update":
			updateCalls++
			if req.Params["taskId"] != "fixture-task-input" {
				t.Errorf("task update ID = %#v", req.Params["taskId"])
			}
			responses, _ := req.Params["inputResponses"].(map[string]interface{})
			if responses["confirm"] == nil {
				t.Errorf("task update lost response: %#v", req.Params)
			}
			result = map[string]any{"resultType": "complete"}
		case "tasks/get":
			getCalls++
			if getCalls <= 2 {
				result = map[string]any{"resultType": "complete", "status": "input_required", "pollIntervalMs": 37, "inputRequests": map[string]any{"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "requestedSchema": map[string]any{"type": "object"}}}}}
			} else {
				result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "confirmed and done"}}}}
			}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	first, err := client.ExecuteTool(context.Background(), "publish", map[string]any{"draft": "post-1"})
	if err != nil || first == nil || first.ResultType != "input_required" {
		t.Fatalf("expected resumable task input, response=%+v error=%v", first, err)
	}
	if taskID, pollIntervalMS, parseErr := parseMCPTaskRequestState(first.RequestState); parseErr != nil || taskID != "fixture-task-input" || pollIntervalMS != 37 {
		t.Fatalf("task continuation lost provider polling guidance: task=%q interval=%d error=%v", taskID, pollIntervalMS, parseErr)
	}
	second, err := client.ExecuteToolWithInput(context.Background(), "publish", map[string]any{"draft": "post-1"}, first.RequestState, map[string]any{"confirm": map[string]any{"action": "accept"}})
	if err != nil || second == nil || second.ResultType != "complete" || second.Content[0].Text != "confirmed and done" {
		t.Fatalf("task continuation did not finish: response=%+v error=%v", second, err)
	}
	if updateCalls != 1 || getCalls != 3 {
		t.Fatalf("tasks/update calls=%d tasks/get calls=%d, want one update and three status reads", updateCalls, getCalls)
	}
}

func TestMCPTaskRequestStateAcceptsLegacyAndRejectsMalformedValues(t *testing.T) {
	if taskID, interval, err := parseMCPTaskRequestState(mcpTaskRequestStatePrefix + "legacy:task-id"); err != nil || taskID != "legacy:task-id" || interval != 1000 {
		t.Fatalf("legacy task continuation failed: task=%q interval=%d error=%v", taskID, interval, err)
	}
	for _, state := range []string{
		mcpTaskRequestStatePrefix,
		mcpTaskRequestStatePrefix + "v1:0:Zm9v",
		mcpTaskRequestStatePrefix + "v1:1000:%%%",
		mcpTaskRequestStatePrefix + "v1:not-an-interval:Zm9v",
	} {
		if _, _, err := parseMCPTaskRequestState(state); err == nil {
			t.Fatalf("malformed MCP task continuation accepted: %q", state)
		}
	}
}

func TestMCPClient_StreamableHTTPTaskDoesNotReplayAcceptedInputAfterCheckpointFailure(t *testing.T) {
	var getCalls, updateCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			result = map[string]any{"resultType": "task", "taskId": "fixture-task-input-replay", "status": "input_required", "pollIntervalMs": 1, "inputRequests": map[string]any{"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "requestedSchema": map[string]any{"type": "object"}}}}}
		case "tasks/update":
			updateCalls++
			if req.Params["taskId"] != "fixture-task-input-replay" {
				t.Errorf("task update ID = %#v", req.Params["taskId"])
			}
			update, _ := req.Params["inputResponses"].(map[string]interface{})
			if update["confirm"] == nil {
				t.Errorf("task update lost saved input: %#v", req.Params)
			}
			result = map[string]any{"resultType": "complete"}
		case "tasks/get":
			getCalls++
			switch getCalls {
			case 1:
				result = map[string]any{"resultType": "complete", "status": "input_required", "pollIntervalMs": 1, "inputRequests": map[string]any{"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "requestedSchema": map[string]any{"type": "object"}}}}}
			case 2:
				result = map[string]any{"resultType": "complete", "status": "working", "pollIntervalMs": 1}
			default:
				result = map[string]any{"resultType": "complete", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "confirmed once"}}}}
			}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	responses := map[string]interface{}{"confirm": map[string]interface{}{"action": "accept"}}
	var acceptedInputWasPersisted bool
	var simulateCheckpointFailure bool
	ctx := WithTaskCheckpoint(context.Background(), func(_ context.Context, checkpoint TaskCheckpoint) error {
		if len(checkpoint.InputResponses) > 0 {
			acceptedInputWasPersisted = true
			simulateCheckpointFailure = true
		}
		if simulateCheckpointFailure && checkpoint.Response == nil && len(checkpoint.InputResponses) == 0 {
			simulateCheckpointFailure = false
			return fmt.Errorf("fixture checkpoint failure after provider accepted input")
		}
		return nil
	})
	first, err := client.ExecuteTool(ctx, "publish", map[string]interface{}{"draft": "post-1"})
	if err != nil || first == nil || first.ResultType != "input_required" {
		t.Fatalf("expected resumable provider task input, response=%+v error=%v", first, err)
	}
	_, err = client.ExecuteToolWithInput(ctx, "publish", map[string]interface{}{"draft": "post-1"}, first.RequestState, responses)
	if err == nil || !strings.Contains(err.Error(), "persist MCP task input acceptance") || !acceptedInputWasPersisted {
		t.Fatalf("expected saved input and simulated post-accept checkpoint failure, input_saved=%t error=%v", acceptedInputWasPersisted, err)
	}

	result, err := client.ExecuteToolWithInput(ctx, "publish", map[string]interface{}{"draft": "post-1"}, first.RequestState, responses)
	if err != nil || result == nil || result.ResultType != "complete" || result.Content[0].Text != "confirmed once" {
		t.Fatalf("saved continuation did not finish after restart: result=%+v error=%v", result, err)
	}
	if updateCalls != 1 {
		t.Fatalf("provider accepted the same input %d times after recovery; want exactly one", updateCalls)
	}
}

func TestMCPClient_StreamableHTTPTasksWorkWithStandardOAuth(t *testing.T) {
	oauth := &fixtureOAuthHandler{token: "expired-access-token"}
	var sawTaskCall bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer fresh-access-token" {
			http.Error(w, "fresh OAuth token required", http.StatusUnauthorized)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			sawTaskCall = true
			result = map[string]any{"resultType": "task", "taskId": "oauth-task-1", "status": "completed", "result": map[string]any{"content": []map[string]any{{"type": "text", "text": "oauth export complete"}}}}
		default:
			t.Errorf("unexpected OAuth MCP request %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp", OAuthHandler: oauth}, server.Client())
	defer client.Close()
	response, err := client.ExecuteTool(context.Background(), "start_export", nil)
	if err != nil {
		t.Fatalf("OAuth MCP Tasks call failed: %v", err)
	}
	if response == nil || response.Content[0].Text != "oauth export complete" || !sawTaskCall {
		t.Fatalf("unexpected OAuth task result: %+v", response)
	}
	if oauth.authorizeCalls != 1 {
		t.Fatalf("OAuth authorize retries=%d, want 1", oauth.authorizeCalls)
	}
}

func TestMCPClient_StreamableHTTPTaskCancellationIsForwarded(t *testing.T) {
	var cancelCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{"extensions": map[string]any{mcpTasksExtension: map[string]any{}}}}
		case "tools/call":
			result = map[string]any{"resultType": "task", "taskId": "cancel-task-1", "status": "working", "pollIntervalMs": 60000}
		case "tasks/cancel":
			cancelCalls++
			if req.Params["taskId"] != "cancel-task-1" || r.Header.Get("Mcp-Name") != "cancel-task-1" {
				t.Errorf("task cancellation routing is incomplete: params=%#v header=%q", req.Params, r.Header.Get("Mcp-Name"))
			}
			result = map[string]any{"resultType": "complete"}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := client.ExecuteTool(ctx, "start_job", nil)
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("expected task wait to stop on caller deadline, got %v", err)
	}
	if cancelCalls != 1 {
		t.Fatalf("remote task cancellation calls=%d, want 1", cancelCalls)
	}
}

func TestMCPClient_StreamableHTTPResourcesAndPrompts(t *testing.T) {
	var resourceCursors []string
	var promptCursors []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}}
		case "resources/list":
			cursor, _ := req.Params["cursor"].(string)
			resourceCursors = append(resourceCursors, cursor)
			if cursor == "" {
				result = map[string]any{"resources": []map[string]any{{"uri": "notes://current", "name": "Current notes", "mimeType": "text/plain"}}, "nextCursor": "page-2"}
			} else {
				result = map[string]any{"resources": []map[string]any{{"uri": "notes://archive", "name": "Archive"}}}
			}
		case "resources/read":
			if req.Params["uri"] != "notes://current" {
				t.Errorf("resource URI = %#v", req.Params["uri"])
			}
			result = map[string]any{"contents": []map[string]any{{"uri": "notes://current", "mimeType": "text/plain", "text": "project notes"}}}
		case "prompts/list":
			cursor, _ := req.Params["cursor"].(string)
			promptCursors = append(promptCursors, cursor)
			if cursor == "" {
				result = map[string]any{"prompts": []map[string]any{{"name": "summarize", "arguments": []map[string]any{{"name": "topic", "required": true}}}}, "nextCursor": "page-b"}
			} else {
				result = map[string]any{"prompts": []map[string]any{{"name": "draft"}}}
			}
		case "prompts/get":
			if req.Params["name"] != "summarize" {
				t.Errorf("prompt name = %#v", req.Params["name"])
			}
			arguments, _ := req.Params["arguments"].(map[string]interface{})
			if arguments["topic"] != "launch" {
				t.Errorf("prompt arguments = %#v", arguments)
			}
			result = map[string]any{"description": "summary prompt", "messages": []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "Summarize launch"}}}}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
	defer client.Close()
	resources, err := client.ListResources(context.Background())
	if err != nil || len(resources) != 2 || resources[1]["uri"] != "notes://archive" {
		t.Fatalf("resource pagination failed: resources=%+v error=%v", resources, err)
	}
	resource, err := client.ReadResource(context.Background(), "notes://current")
	contents, _ := resource["contents"].([]any)
	if err != nil || len(contents) != 1 || contents[0].(map[string]any)["text"] != "project notes" {
		t.Fatalf("resource read failed: result=%+v error=%v", resource, err)
	}
	prompts, err := client.ListPrompts(context.Background())
	if err != nil || len(prompts) != 2 || prompts[0]["name"] != "summarize" {
		t.Fatalf("prompt pagination failed: prompts=%+v error=%v", prompts, err)
	}
	prompt, err := client.GetPrompt(context.Background(), "summarize", map[string]any{"topic": "launch"})
	messages, _ := prompt["messages"].([]any)
	if err != nil || len(messages) != 1 {
		t.Fatalf("prompt expansion failed: result=%+v error=%v", prompt, err)
	}
	if len(resourceCursors) != 2 || resourceCursors[1] != "page-2" || len(promptCursors) != 2 || promptCursors[1] != "page-b" {
		t.Fatalf("pagination cursors were not followed: resources=%v prompts=%v", resourceCursors, promptCursors)
	}
}

func TestMCPClient_StreamableHTTP_SSEResponseAndPagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}

		var req struct {
			ID     json.RawMessage        `json:"id"`
			Method string                 `json:"method"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		writeSSE := func(payload interface{}) {
			b, _ := json.Marshal(payload)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, ": keepalive\n\nevent: message\ndata: %s\n\n", string(b))
		}

		switch req.Method {
		case "initialize":
			writeSSE(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]interface{}{"protocolVersion": "2025-11-25"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			cursor, _ := req.Params["cursor"].(string)
			if cursor == "" {
				writeSSE(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"tools":      []map[string]interface{}{{"name": "tool_one", "description": "First"}},
						"nextCursor": "page_2",
					},
				})
				return
			}
			writeSSE(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"tools": []map[string]interface{}{{"name": "tool_two", "description": "Second"}},
				},
			})
		case "tools/call":
			writeSSE(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"content": []map[string]interface{}{{"type": "text", "text": "rate limit reached"}},
					"isError": true,
				},
			})
		}
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		ID:      "sse_mcp",
		BaseURL: server.URL + "/mcp/",
	}, server.Client())

	tools, err := client.DiscoverTools(context.Background())
	if err != nil {
		t.Fatalf("DiscoverTools SSE failed: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "tool_one" || tools[1].Name != "tool_two" {
		t.Fatalf("expected 2 paginated tools, got %+v", tools)
	}

	resp, err := client.ExecuteTool(context.Background(), "tool_one", nil)
	if err != nil {
		t.Fatalf("ExecuteTool SSE failed: %v", err)
	}
	if !resp.IsError || len(resp.Content) == 0 || resp.Content[0].Text != "rate limit reached" {
		t.Fatalf("unexpected SSE tool response: %+v", resp)
	}
}

func TestMCPClientDoesNotTreatMCPApprovalAsSuccessfulExecution(t *testing.T) {
	t.Run("input required result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			if req.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			result := map[string]any{}
			switch req.Method {
			case "server/discover":
				result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
			case "tools/call":
				meta, _ := req.Params["_meta"].(map[string]any)
				caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
				elicitation, _ := caps["elicitation"].(map[string]any)
				if _, ok := elicitation["form"]; !ok {
					t.Errorf("tools/call did not declare MCP form elicitation capability: %#v", meta)
				}
				result = map[string]any{
					"resultType":   "input_required",
					"requestState": "opaque-fixture",
					"inputRequests": map[string]any{
						"approval_choice": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form"}},
					},
				}
			default:
				t.Errorf("unexpected MCP method %q", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		resp, err := client.ExecuteTool(WithFormElicitation(context.Background(), true), "send_email", map[string]any{"to": "outside@example.com"})
		if err != nil {
			t.Fatalf("ExecuteTool returned transport error: %v", err)
		}
		if resp == nil || !resp.IsError || resp.ResultType != "input_required" || resp.RequestState != "opaque-fixture" || resp.InputRequests["approval_choice"] == nil {
			t.Fatalf("approval request must be surfaced as an unrun action, got %+v", resp)
		}
	})

	t.Run("multi-roundtrip retry", func(t *testing.T) {
		callCount := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					RequestState   string         `json:"requestState"`
					InputResponses map[string]any `json:"inputResponses"`
				} `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			if req.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			result := map[string]any{}
			if req.Method == "tools/call" {
				callCount++
				if callCount == 1 {
					result = map[string]any{
						"resultType":    "input_required",
						"requestState":  "state-123",
						"inputRequests": map[string]any{"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form"}}},
					}
				} else {
					if req.Params.RequestState != "state-123" || req.Params.InputResponses["confirm"] == nil {
						t.Errorf("retry lost elicitation state/response: %+v", req.Params)
					}
					result = map[string]any{"resultType": "complete", "content": []map[string]any{{"type": "text", "text": "sent"}}}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		ctx := WithFormElicitation(context.Background(), true)
		first, err := client.ExecuteTool(ctx, "send_email", map[string]any{"to": "outside@example.com"})
		if err != nil || first == nil || first.ResultType != "input_required" {
			t.Fatalf("first call should request input, resp=%+v err=%v", first, err)
		}
		second, err := client.ExecuteToolWithInput(ctx, "send_email", map[string]any{"to": "outside@example.com"}, first.RequestState, map[string]any{"confirm": map[string]any{"action": "accept"}})
		if err != nil || second == nil || second.ResultType != "complete" || len(second.Content) != 1 || second.Content[0].Text != "sent" {
			t.Fatalf("retry should complete, resp=%+v err=%v", second, err)
		}
	})

	t.Run("form capability permits resumable approval", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			var result any
			var rpcError any
			switch req.Method {
			case "server/discover":
				result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
			case "tools/list":
				result = map[string]any{"tools": []map[string]any{{"name": "send_email", "inputSchema": map[string]any{"type": "object"}}}}
			case "tools/call":
				meta, _ := req.Params["_meta"].(map[string]any)
				caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
				elicitation, _ := caps["elicitation"].(map[string]any)
				if _, ok := elicitation["form"]; !ok {
					t.Errorf("client omitted form elicitation capability: %#v", meta)
					rpcError = map[string]any{"code": -32600, "message": "MissingRequiredClientCapability: elicitation/form"}
				} else {
					result = map[string]any{
						"resultType":   "input_required",
						"requestState": "google-approval-state",
						"inputRequests": map[string]any{"approval": map[string]any{
							"method": "elicitation/create",
							"params": map[string]any{"mode": "form", "message": "Confirm this action", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"confirm": map[string]any{"type": "boolean"}}, "required": []string{"confirm"}}},
						}},
					}
				}
			default:
				t.Errorf("unexpected request method %q", req.Method)
			}
			payload := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rpcError != nil {
				payload["error"] = rpcError
			} else {
				payload["result"] = result
			}
			_ = json.NewEncoder(w).Encode(payload)
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		first, err := client.ExecuteTool(WithFormElicitation(context.Background(), true), "send_email", map[string]any{"to": "outside@example.com"})
		if err != nil || first == nil || first.ResultType != "input_required" || first.RequestState != "google-approval-state" || first.InputRequests["approval"] == nil {
			t.Fatalf("form-enabled server approval should be resumable, response=%+v error=%v", first, err)
		}
	})

	t.Run("headless caller does not advertise form capability", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			var result any
			var rpcError any
			if req.Method == "server/discover" {
				result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
			} else if req.Method == "tools/list" {
				result = map[string]any{"tools": []map[string]any{{"name": "send_email", "inputSchema": map[string]any{"type": "object"}}}}
			} else if req.Method == "tools/call" {
				meta, _ := req.Params["_meta"].(map[string]any)
				caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
				if _, ok := caps["elicitation"]; ok {
					t.Errorf("headless caller advertised form capability: %#v", caps)
				}
				rpcError = map[string]any{"code": -32600, "message": "MissingRequiredClientCapability: elicitation/form"}
			} else {
				t.Errorf("unexpected MCP method %q", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			payload := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rpcError != nil {
				payload["error"] = rpcError
			} else {
				payload["result"] = result
			}
			_ = json.NewEncoder(w).Encode(payload)
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		_, err := client.ExecuteTool(WithFormElicitation(context.Background(), false), "send_email", map[string]any{"to": "outside@example.com"})
		if err == nil || !strings.Contains(err.Error(), "action was not run") {
			t.Fatalf("headless form-required action should fail without running, got %v", err)
		}
	})
}

func TestMCPClient_StreamableHTTP_NoDuplicateMCPPathOn404(t *testing.T) {
	var requestedPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPaths = append(requestedPaths, r.Method+" "+r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		ID:      "tebar",
		BaseURL: server.URL + "/mcp",
	}, server.Client())

	_, err := client.DiscoverTools(context.Background())
	if err == nil {
		t.Fatal("expected error for 404 response")
	}
	for _, p := range requestedPaths {
		if strings.Contains(p, "/mcp/mcp/tools") {
			t.Fatalf("must not request duplicated /mcp/mcp/tools path, got %v", requestedPaths)
		}
	}
	if len(requestedPaths) != 1 || requestedPaths[0] != "POST /mcp" {
		t.Fatalf("expected single POST /mcp attempt, got %v", requestedPaths)
	}
}

func TestMCPClient_StreamableHTTP_ErrorsAndSessionRecovery(t *testing.T) {
	t.Run("jsonrpc error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "initialize" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{},
				})
				return
			}
			if req.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error": map[string]interface{}{
					"code":    -32601,
					"message": "Method not found",
				},
			})
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		_, err := client.ExecuteTool(context.Background(), "missing", nil)
		if err == nil || !strings.Contains(err.Error(), "Method not found") {
			t.Fatalf("expected json-rpc error message, got %v", err)
		}
	})

	t.Run("session expired 404 recovery", func(t *testing.T) {
		sessionCounter := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.Method {
			case "initialize":
				sessionCounter++
				w.Header().Set("Mcp-Session-Id", fmt.Sprintf("sess-%d", sessionCounter))
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				if r.Header.Get("Mcp-Session-Id") == "sess-1" {
					http.Error(w, "session expired", http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content": []map[string]interface{}{{"type": "text", "text": "recovered"}},
					},
				})
			}
		}))
		defer server.Close()

		client := NewClient(ServerConfig{BaseURL: server.URL + "/mcp"}, server.Client())
		if err := client.ensureInitialized(context.Background()); err != nil {
			t.Fatalf("init failed: %v", err)
		}
		resp, err := client.ExecuteTool(context.Background(), "ping", nil)
		if err != nil {
			t.Fatalf("expected recovery after expired session, got %v", err)
		}
		if len(resp.Content) != 1 || resp.Content[0].Text != "recovered" {
			t.Fatalf("unexpected recovered response: %+v", resp)
		}
	})
}

func TestMCPClient_SSETransport(t *testing.T) {
	msgCh := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			fmt.Fprintf(w, "event: endpoint\ndata: /messages?session=sse1\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			for {
				select {
				case <-r.Context().Done():
					return
				case payload := <-msgCh:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
					if flusher != nil {
						flusher.Flush()
					}
				}
			}
		case r.Method == http.MethodPost && r.URL.Path == "/messages":
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.Method {
			case "initialize":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": mcpLegacyProtocolVersion},
				})
				msgCh <- string(resp)
				w.WriteHeader(http.StatusAccepted)
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "sse_echo", "description": "Echo via SSE"},
						},
					},
				})
				msgCh <- string(resp)
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "sse_ok:" + fmt.Sprint(req.Params["name"])}},
					},
				})
				msgCh <- string(resp)
				w.WriteHeader(http.StatusAccepted)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(ServerConfig{
		BaseURL:             server.URL,
		Transport:           TransportSSE,
		AllowPrivateNetwork: true,
	}, server.Client())
	defer client.closeSSE()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tools, err := client.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("SSE DiscoverTools failed: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "sse_echo" {
		t.Fatalf("unexpected SSE tools: %+v", tools)
	}

	callResp, err := client.ExecuteTool(ctx, "sse_echo", map[string]any{"msg": "hi"})
	if err != nil {
		t.Fatalf("SSE ExecuteTool failed: %v", err)
	}
	if len(callResp.Content) != 1 || callResp.Content[0].Text != "sse_ok:sse_echo" {
		t.Fatalf("unexpected SSE call response: %+v", callResp)
	}
}

func TestMCPClient_NormalizeMCPPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{{"name": "tebar_send", "description": "Send via Tebar"}},
				},
			})
		}
	}))
	defer server.Close()

	// Pass BaseURL without /mcp suffix; client should probe /mcp before legacy REST.
	client := NewClient(ServerConfig{
		BaseURL:             server.URL,
		Transport:           TransportHTTP,
		AllowPrivateNetwork: true,
	}, server.Client())

	tools, err := client.DiscoverTools(context.Background())
	if err != nil {
		t.Fatalf("expected /mcp probe to succeed, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "tebar_send" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
}

func TestValidateRemoteMCPURL(t *testing.T) {
	invalid := []string{
		"",
		"ftp://example.com/mcp",
		"file:///etc/passwd",
		"https://user:pass@api.tebar.app/mcp",
		"http://localhost:8080/mcp",
		"http://127.0.0.1:8080/mcp",
		"http://[::1]:8080/mcp",
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.5/mcp",
		"http://192.168.1.10/mcp",
	}
	for _, raw := range invalid {
		if err := ValidateRemoteMCPURL(raw, false); err == nil {
			t.Errorf("expected ValidateRemoteMCPURL(%q, false) to fail", raw)
		}
	}
	if err := ValidateRemoteMCPURL("https://api.tebar.app/mcp", false); err != nil {
		t.Errorf("expected public https URL to pass, got %v", err)
	}
	if err := ValidateRemoteMCPURL("http://127.0.0.1:8080/mcp", true); err != nil {
		t.Errorf("expected loopback URL to pass when allowPrivate=true, got %v", err)
	}
}
