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
)

func TestRemoteMCPPrivateNetworkCanBeEnabledPerConnector(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []map[string]any{{"name": "read_private_status"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	for _, operation := range []struct {
		name string
		run  func(*Registry, ServerConfig) (*App, error)
	}{
		{name: "register", run: func(r *Registry, cfg ServerConfig) (*App, error) {
			app, _, err := r.RegisterRemoteMCP(ctx, cfg)
			return app, err
		}},
		{name: "restore", run: func(r *Registry, cfg ServerConfig) (*App, error) {
			app, _, err := r.RestoreRemoteMCP(ctx, cfg)
			return app, err
		}},
	} {
		t.Run(operation.name, func(t *testing.T) {
			cfg := ServerConfig{ID: "mcp_private_fixture", Name: "Private fixture", BaseURL: server.URL, Transport: TransportHTTP, Enabled: true}
			if _, err := operation.run(NewRegistry(), cfg); err == nil || !strings.Contains(err.Error(), "loopback, private") {
				t.Fatalf("private endpoint connected without an explicit opt-in: %v", err)
			}

			cfg.AllowPrivateNetwork = true
			app, err := operation.run(NewRegistry(), cfg)
			if err != nil {
				t.Fatalf("connector opt-in did not permit private endpoint: %v", err)
			}
			if app == nil || !app.AllowPrivateNetwork || app.Status != "connected" {
				t.Fatalf("explicit connector permission was not reflected in the app: %+v", app)
			}

			globalRegistry := NewRegistry()
			globalRegistry.SetAllowPrivateRemoteMCP(true)
			cfg.AllowPrivateNetwork = false
			app, err = operation.run(globalRegistry, cfg)
			if err != nil {
				t.Fatalf("installation-wide compatibility override stopped working: %v", err)
			}
			if app == nil || app.AllowPrivateNetwork {
				t.Fatalf("installation override rewrote connector's explicit setting: %+v", app)
			}
		})
	}
}

func TestRemoteMCPContextIsNamespacedAndRechecksAgentProjectAccess(t *testing.T) {
	var readURI string
	var promptArgs map[string]any
	resourceDiscoveryFails := false
	promptCapabilityUnsupported := false
	var templateContinuationFails atomic.Bool
	var resourceRequests, templateRequests, promptRequests atomic.Int32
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
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "read_status", "inputSchema": map[string]any{"type": "object"}}}}
		case "resources/list":
			resourceRequests.Add(1)
			if resourceDiscoveryFails {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32003, "message": "provider authorization expired"}})
				return
			}
			result = map[string]any{"resources": []map[string]any{{"uri": "notion://workspace/page-1", "name": "Project notes", "mimeType": "text/markdown"}}}
		case "resources/templates/list":
			templateRequests.Add(1)
			switch req.Params["cursor"] {
			case nil:
				result = map[string]any{"resourceTemplates": []map[string]any{{"uriTemplate": "notion://workspace/pages/{id}{?lang}{#anchor}", "name": "A page", "mimeType": "text/markdown"}}, "nextCursor": "more templates"}
			case "more templates":
				if templateContinuationFails.Load() {
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method stopped responding"}})
					return
				}
				result = map[string]any{"resourceTemplates": []map[string]any{{"uriTemplate": "notion://workspace/sections/{id}", "name": "A section"}}}
			default:
				t.Errorf("unexpected template cursor: %v", req.Params["cursor"])
				http.Error(w, "unexpected cursor", http.StatusBadRequest)
				return
			}
		case "resources/read":
			readURI, _ = req.Params["uri"].(string)
			result = map[string]any{"contents": []map[string]any{{"uri": readURI, "mimeType": "text/markdown", "text": "the project notes"}}}
		case "prompts/list":
			promptRequests.Add(1)
			if promptCapabilityUnsupported {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
				return
			}
			result = map[string]any{"prompts": []map[string]any{{"name": "draft_update", "description": "Draft a project update", "arguments": []map[string]any{{"name": "topic", "required": true}}}}}
		case "prompts/get":
			promptArgs, _ = req.Params["arguments"].(map[string]any)
			result = map[string]any{"description": "Draft a project update", "messages": []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": promptArgs["topic"]}}}}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	registry := NewRegistry()
	registry.SetAllowPrivateRemoteMCP(true)
	if _, _, err := registry.RegisterRemoteMCP(context.Background(), ServerConfig{ID: "mcp_notes", Name: "Notes", ProjectID: "project-1", BaseURL: server.URL + "/mcp", Transport: TransportHTTP}); err != nil {
		t.Fatalf("register connector: %v", err)
	}

	remoteContext := registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cuan", "project-1", RemoteMCPAllContext)
	if len(remoteContext.Resources) != 1 || remoteContext.Resources[0]["uri"] == "notion://workspace/page-1" {
		t.Fatalf("resource URI was not namespaced: %+v", remoteContext.Resources)
	}
	meta := remoteContext.Resources[0]["_meta"].(map[string]any)
	remoteMeta := meta["cuanRemoteMCP"].(map[string]any)
	if remoteMeta["connectorId"] != "mcp_notes" || remoteMeta["remoteUri"] != "notion://workspace/page-1" {
		t.Fatalf("resource connector attribution is missing: %#v", remoteMeta)
	}
	resource, err := registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cuan", "project-1", remoteContext.Resources[0]["uri"].(string))
	if err != nil || readURI != "notion://workspace/page-1" || resource["contents"].([]any)[0].(map[string]any)["text"] != "the project notes" {
		t.Fatalf("resource read failed: URI=%q result=%+v error=%v", readURI, resource, err)
	}
	if len(remoteContext.ResourceTemplates) != 2 {
		t.Fatalf("expected both pages of resource templates: %+v", remoteContext.ResourceTemplates)
	}
	template, _ := remoteContext.ResourceTemplates[0]["uriTemplate"].(string)
	if !strings.HasPrefix(template, remoteResourceScheme+"://") || !strings.HasSuffix(template, "notion://workspace/pages/{id}{?lang}{#anchor}") {
		t.Fatalf("template expressions did not survive namespacing: %q", template)
	}
	expanded := strings.NewReplacer("{id}", "doc%2F7", "{?lang}", "?lang=id", "{#anchor}", "#summary").Replace(template)
	resource, err = registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cuan", "project-1", expanded)
	if err != nil || readURI != "notion://workspace/pages/doc%2F7?lang=id#summary" || resource["contents"].([]any)[0].(map[string]any)["uri"] != expanded {
		t.Fatalf("expanded template did not round trip: URI=%q result=%+v error=%v", readURI, resource, err)
	}
	if _, err := registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cuan", "project-1", template); err == nil {
		t.Fatal("unexpanded template accepted as a resource URI")
	}
	if _, err := registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cuan", "project-2", expanded); err == nil {
		t.Fatal("expanded template crossed project scope")
	}
	if len(remoteContext.Prompts) != 1 || remoteContext.Prompts[0]["name"] == "draft_update" {
		t.Fatalf("prompt name was not namespaced: %+v", remoteContext.Prompts)
	}
	prompt, err := registry.GetRemoteMCPPromptForAgentInProject(context.Background(), "agent_cuan", "project-1", remoteContext.Prompts[0]["name"].(string), map[string]any{"topic": "release"})
	if err != nil || promptArgs["topic"] != "release" || prompt["description"] != "Draft a project update" {
		t.Fatalf("prompt expansion failed: args=%+v result=%+v error=%v", promptArgs, prompt, err)
	}

	wantCalls := [3]int32{1, 2, 1}
	for _, tc := range []struct {
		kind  RemoteMCPContextKind
		sizes [3]int
		calls [3]int32
	}{
		{RemoteMCPResources, [3]int{1, 0, 0}, [3]int32{1, 0, 0}},
		{RemoteMCPResourceTemplates, [3]int{0, 2, 0}, [3]int32{0, 2, 0}},
		{RemoteMCPPrompts, [3]int{0, 0, 1}, [3]int32{0, 0, 1}},
	} {
		selected := registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cuan", "project-1", tc.kind)
		if got := [3]int{len(selected.Resources), len(selected.ResourceTemplates), len(selected.Prompts)}; got != tc.sizes {
			t.Fatalf("%s discovery results: got %v, want %v", tc.kind, got, tc.sizes)
		}
		for i, n := range tc.calls {
			wantCalls[i] += n
		}
		if got := [3]int32{resourceRequests.Load(), templateRequests.Load(), promptRequests.Load()}; got != wantCalls {
			t.Fatalf("%s upstream requests: got %v, want %v", tc.kind, got, wantCalls)
		}
	}

	wrongProject := registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cuan", "project-2", RemoteMCPResources)
	if len(wrongProject.Resources) != 0 || len(wrongProject.ResourceTemplates) != 0 || len(wrongProject.Prompts) != 0 {
		t.Fatalf("connector crossed project scope: %+v", wrongProject)
	}
	if err := registry.ToggleAgentSkill("agent_cc", "skill_mcp_notes", false); err != nil {
		t.Fatalf("disable connector for agent: %v", err)
	}
	deniedContext := registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cc", "project-1", RemoteMCPResourceTemplates)
	if len(deniedContext.Resources) != 0 || len(deniedContext.ResourceTemplates) != 0 || len(deniedContext.Prompts) != 0 {
		t.Fatalf("disabled connector remained listed: %+v", deniedContext)
	}
	if _, err := registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cc", "project-1", remoteContext.Resources[0]["uri"].(string)); err == nil {
		t.Fatal("disabled agent unexpectedly read a remote resource")
	}
	if _, err := registry.ReadRemoteMCPResourceForAgentInProject(context.Background(), "agent_cc", "project-1", expanded); err == nil {
		t.Fatal("disabled agent unexpectedly read an expanded resource template")
	}
	resourceDiscoveryFails = true
	promptCapabilityUnsupported = true
	partialContext := registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cuan", "project-1", RemoteMCPAllContext)
	if len(partialContext.Resources) != 0 || len(partialContext.Warnings) != 1 || partialContext.Warnings[0].Capability != "resources" {
		t.Fatalf("real discovery failure was hidden or unsupported prompt capability was reported as failure: %+v", partialContext)
	}
	templateContinuationFails.Store(true)
	partialContext = registry.ListRemoteMCPContextForAgentInProject(context.Background(), "agent_cuan", "project-1", RemoteMCPResourceTemplates)
	if len(partialContext.ResourceTemplates) != 0 || len(partialContext.Warnings) != 1 || partialContext.Warnings[0].Capability != "resourceTemplates" {
		t.Fatalf("incomplete template discovery was reported as an unsupported method: %+v", partialContext)
	}
}

func TestRemoteMCPContextDiscoversConnectorsConcurrently(t *testing.T) {
	const connectorCount = 4
	var resourceRequests atomic.Int32
	var releaseOnce sync.Once
	releaseResources := make(chan struct{})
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
			result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}}
		case "initialize":
			result = map[string]any{"protocolVersion": mcpCurrentProtocolVersion, "capabilities": map[string]any{}}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "noop", "inputSchema": map[string]any{"type": "object"}}}}
		case "resources/list":
			if resourceRequests.Add(1) == connectorCount {
				releaseOnce.Do(func() { close(releaseResources) })
			}
			select {
			case <-releaseResources:
			case <-r.Context().Done():
				return
			}
			result = map[string]any{"resources": []map[string]any{{"uri": "fixture://shared", "name": "Shared fixture"}}}
		case "prompts/list":
			result = map[string]any{"prompts": []map[string]any{}}
		case "resources/templates/list":
			result = map[string]any{"resourceTemplates": []map[string]any{}}
		default:
			t.Errorf("unexpected method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()

	registry := NewRegistry()
	registry.SetAllowPrivateRemoteMCP(true)
	for i := 0; i < connectorCount; i++ {
		id := fmt.Sprintf("mcp_parallel_%d", i)
		if _, _, err := registry.RegisterRemoteMCP(context.Background(), ServerConfig{ID: id, Name: id, BaseURL: server.URL + "/mcp", Transport: TransportHTTP}); err != nil {
			t.Fatalf("register connector %s: %v", id, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	remoteContext := registry.ListRemoteMCPContextForAgentInProject(ctx, "agent_cuan", "", RemoteMCPResources)
	if resourceRequests.Load() != connectorCount || len(remoteContext.Resources) != connectorCount || len(remoteContext.Warnings) != 0 {
		t.Fatalf("connector discovery was serialized or lost results: requests=%d context=%+v", resourceRequests.Load(), remoteContext)
	}
}
