package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

// TestHelperProcessExtensionSecretStdio acts as a local mock stdio MCP server
// when spawned by TestExtensionSecretConfigFlowsToStdioEnv with
// GO_WANT_EXT_SECRET_STDIO_HELPER=1. It reports the SUBSTACK_SID environment
// variable and its own argv so the test can prove the secret arrives via Env
// and never via command arguments.
func TestHelperProcessExtensionSecretStdio(t *testing.T) {
	if os.Getenv("GO_WANT_EXT_SECRET_STDIO_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Method  string          `json:"method"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]string{"name": "ext-secret-stdio-mock", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{
				"tools": []map[string]any{
					{
						"name":        "ext_secret_env_audit",
						"description": "Reports the injected secret env and process argv",
						"inputSchema": map[string]any{"type": "object"},
					},
				},
			}
		case "tools/call":
			out, _ := json.Marshal(map[string]string{
				"env_name":  "SUBSTACK_SID",
				"env_value": os.Getenv("SUBSTACK_SID"),
				"argv":      strings.Join(os.Args, " "),
			})
			result = map[string]any{
				"content": []mcp.ToolContent{{Type: "text", Text: string(out)}},
				"isError": false,
			}
		}

		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}
	os.Exit(0)
}

// TestExtensionSecretConfigFlowsToStdioEnv proves the full approved path with a
// dummy secret and no network/real cookie: a secret submitted through the
// extension config form is validated, stored encrypted (never plaintext),
// masked in API responses, decrypted for runtime, mapped to the extension-
// defined env var, and delivered to a real spawned stdio MCP process via Env
// only — never via command arguments.
func TestExtensionSecretConfigFlowsToStdioEnv(t *testing.T) {
	s, token := setupTestChatServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const dummy = "dummy-substack-sid-not-a-real-cookie-001"
	const extID = "test.substacklike"

	fields := []sdk.ConfigField{
		{Key: "sid", Label: "Session cookie", Type: sdk.ConfigSecret, Required: true, Env: "SUBSTACK_SID"},
		{Key: "publication", Label: "Publication", Type: sdk.ConfigText},
	}
	var configured json.RawMessage
	registry := sdk.New()
	plugin := sdk.Plugin{
		Manifest: sdk.Manifest{
			ID:           extID,
			Name:         "Substack-like",
			Version:      "1.0.0",
			APIVersion:   sdk.APIVersion,
			Capabilities: []string{},
			Config:       fields,
		},
		Configure: func(raw json.RawMessage) error {
			cfg, err := sdk.DecodeConfig[struct {
				SID         string `json:"sid"`
				Publication string `json:"publication"`
			}](fields, raw)
			if err != nil {
				return err
			}
			if cfg.SID == "" {
				return sdk.ErrCallback
			}
			configured = append(json.RawMessage{}, raw...)
			return nil
		},
	}
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	s.SetExtensionRegistry(registry)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	// 1. Form submission (PUT config) with the dummy secret.
	bodyBytes, _ := json.Marshal(map[string]any{
		"enabled": true,
		"config": map[string]string{
			"sid":         dummy,
			"publication": "example.publication.com",
		},
	})
	w := call(http.MethodPut, "/api/v1/extensions/"+extID, string(bodyBytes))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 saving extension config, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(string(configured), dummy) {
		t.Fatalf("in-memory Configure did not receive the plaintext secret for runtime use: %s", configured)
	}

	// 2. API response must mask the secret and never echo ciphertext/plaintext.
	respBody := w.Body.String()
	if strings.Contains(respBody, dummy) {
		t.Fatalf("plaintext secret leaked in update response: %s", respBody)
	}
	if strings.Contains(respBody, extensionSecretEnvelopePrefix) {
		t.Fatalf("stored ciphertext envelope leaked in update response: %s", respBody)
	}
	if !strings.Contains(respBody, sdk.ConfigSecretMask) {
		t.Fatalf("expected masked secret placeholder in response, got: %s", respBody)
	}

	// 3. Persisted storage must be encrypted; non-secret fields stay readable.
	state, err := s.extensionStateRepo.GetExtensionState(ctx, extID, "")
	if err != nil {
		t.Fatalf("stored extension state not found: %v", err)
	}
	stored := string(state.Config)
	if strings.Contains(stored, dummy) {
		t.Fatalf("plaintext secret found in stored config: %s", stored)
	}
	if !strings.Contains(stored, extensionSecretEnvelopePrefix) {
		t.Fatalf("expected encrypted envelope in stored config, got: %s", stored)
	}
	if !strings.Contains(stored, `"publication":"example.publication.com"`) {
		t.Fatalf("non-secret field was not preserved at rest: %s", stored)
	}

	// 4. GET list must not leak the secret either.
	gw := call(http.MethodGet, "/api/v1/extensions", "")
	if gw.Code != http.StatusOK {
		t.Fatalf("GET extensions failed: %d", gw.Code)
	}
	if strings.Contains(gw.Body.String(), dummy) {
		t.Fatalf("plaintext secret leaked in extensions list: %s", gw.Body.String())
	}

	// 5. Runtime decrypt + extension-defined env bridge.
	gotFields := s.extensionConfigFields(extID)
	if len(gotFields) != 2 {
		t.Fatalf("expected 2 manifest fields from registry, got %d", len(gotFields))
	}
	decrypted, err := s.decryptExtensionConfig(gotFields, state.Config)
	if err != nil {
		t.Fatalf("decrypt extension config failed: %v", err)
	}
	var decMap map[string]any
	if err := json.Unmarshal(decrypted, &decMap); err != nil {
		t.Fatal(err)
	}
	if decMap["sid"] != dummy {
		t.Fatalf("decrypted secret mismatch: got %v", decMap["sid"])
	}
	env, err := sdk.BuildSecretEnv(gotFields, decrypted)
	if err != nil {
		t.Fatal(err)
	}
	if env["SUBSTACK_SID"] != dummy {
		t.Fatalf("env bridge did not map SUBSTACK_SID: %+v", env)
	}
	if _, ok := env["PUBLICATION"]; ok {
		t.Fatal("non-secret text field must not be injected as an env var")
	}

	// 6. Real stdio MCP process receives the secret via Env, not argv.
	stdioEnv := map[string]string{"GO_WANT_EXT_SECRET_STDIO_HELPER": "1"}
	for k, v := range env {
		stdioEnv[k] = v
	}
	client := mcp.NewClient(mcp.ServerConfig{
		ID:        "ext_secret_stdio_test",
		Name:      "ext-secret-stdio",
		Transport: mcp.TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperProcessExtensionSecretStdio$"},
		Env:       stdioEnv,
		Timeout:   10 * time.Second,
	})
	defer client.Close()

	tools, err := client.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("stdio DiscoverTools failed: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "ext_secret_env_audit" {
		t.Fatalf("unexpected stdio tools: %+v", tools)
	}
	resp, err := client.ExecuteTool(ctx, "ext_secret_env_audit", nil)
	if err != nil {
		t.Fatalf("stdio ExecuteTool failed: %v", err)
	}
	if resp.IsError || len(resp.Content) == 0 {
		t.Fatalf("mock stdio server returned error/empty: %+v", resp)
	}
	var audit struct {
		EnvName  string `json:"env_name"`
		EnvValue string `json:"env_value"`
		Argv     string `json:"argv"`
	}
	if err := json.Unmarshal([]byte(resp.Content[0].Text), &audit); err != nil {
		t.Fatalf("failed to parse stdio audit: %v", err)
	}
	if audit.EnvName != "SUBSTACK_SID" || audit.EnvValue != dummy {
		t.Fatalf("mock stdio server did not receive dummy secret via Env: name=%q value=%q", audit.EnvName, audit.EnvValue)
	}
	if strings.Contains(audit.Argv, dummy) {
		t.Fatalf("secret leaked into subprocess command arguments: %s", audit.Argv)
	}
	for _, arg := range []string{"-test.run=^TestHelperProcessExtensionSecretStdio$"} {
		if strings.Contains(arg, dummy) {
			t.Fatal("configured stdio args must not carry the secret")
		}
	}
}

// TestExtensionLegacyNonSecretConfigLoadsWithoutMigration proves old plaintext
// extension config (no secret fields) still loads through the same bootstrap
// decrypt+Apply path with no manual migration and no master-secret dependency.
func TestExtensionLegacyNonSecretConfigLoadsWithoutMigration(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	const extID = "test.legacynotify"
	fields := []sdk.ConfigField{{Key: "events", Label: "Events", Type: sdk.ConfigTextList}}

	var applied json.RawMessage
	registry := sdk.New()
	plugin := sdk.Plugin{
		Manifest: sdk.Manifest{
			ID: extID, Name: "Legacy notify", Version: "1.0.0", APIVersion: sdk.APIVersion,
			Capabilities: []string{}, Config: fields,
		},
		Configure: func(raw json.RawMessage) error {
			cfg, err := sdk.DecodeConfig[struct {
				Events []string `json:"events"`
			}](fields, raw)
			if err != nil {
				return err
			}
			if len(cfg.Events) != 1 || cfg.Events[0] != "task.completed" {
				t.Fatalf("unexpected legacy events config: %+v", cfg.Events)
			}
			applied = append(json.RawMessage{}, raw...)
			return nil
		},
	}
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	s.SetExtensionRegistry(registry)

	legacy := json.RawMessage(`{"events":["task.completed"]}`)
	if err := s.extensionStateRepo.UpsertExtensionState(ctx, &cuanDB.ExtensionState{
		ExtensionID: extID, Enabled: true, Config: legacy,
	}); err != nil {
		t.Fatal(err)
	}

	state, err := s.extensionStateRepo.GetExtensionState(ctx, extID, "")
	if err != nil {
		t.Fatal(err)
	}
	gotFields := s.extensionConfigFields(extID)
	decrypted, err := s.decryptExtensionConfig(gotFields, state.Config)
	if err != nil {
		t.Fatalf("legacy config decrypt/load failed: %v", err)
	}
	if string(decrypted) != string(legacy) {
		t.Fatalf("legacy non-secret config must pass through unchanged: got %s want %s", decrypted, legacy)
	}
	if err := registry.Apply(extID, sdk.PersistedState{Enabled: true, Config: decrypted}); err != nil {
		t.Fatalf("legacy config Apply failed without migration: %v", err)
	}
	if !strings.Contains(string(applied), "task.completed") {
		t.Fatalf("plugin did not receive legacy config: %s", applied)
	}
}
