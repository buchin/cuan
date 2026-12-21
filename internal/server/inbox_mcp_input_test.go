package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func inboxMCPInputFixture() map[string]any {
	return map[string]any{"confirm": map[string]any{
		"method": "elicitation/create",
		"params": map[string]any{"mode": "form", "message": "Choose a format.", "requestedSchema": map[string]any{
			"type": "object", "properties": map[string]any{
				"format": map[string]any{"type": "string", "title": "Format", "enum": []any{"markdown", "html"}, "default": "markdown"},
				"count":  map[string]any{"type": "integer", "minimum": float64(1), "maximum": float64(9)},
			}, "required": []any{"format"},
		}},
	}}
}

func TestInboxMCPInputSealKeepsContinuationPrivate(t *testing.T) {
	args := map[string]any{"secret_context": "private-original-argument"}
	state := "opaque-provider-state"
	raw, err := json.Marshal(inboxMCPInputAction{ToolName: "publish", Arguments: args, RequestState: state, InputRequests: inboxMCPInputFixture()})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := sealInboxMCPInputAction(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "private-original-argument") || strings.Contains(sealed, state) {
		t.Fatal("continuation leaked into persisted card projection")
	}
	card, cipher, err := parseInboxMCPInputStored(json.RawMessage(sealed))
	if err != nil {
		t.Fatal(err)
	}
	if card.ToolName != "publish" || cipher == "" {
		t.Fatalf("unexpected safe card: %#v", card)
	}
	continuation, err := decryptInboxMCPInput(cipher)
	if err != nil {
		t.Fatal(err)
	}
	if continuation.Arguments["secret_context"] != "private-original-argument" || continuation.RequestState != state {
		t.Fatalf("continuation changed after encryption: %#v", continuation)
	}
	formSchema := card.InputRequests["confirm"].(map[string]any)["params"].(map[string]any)["requestedSchema"].(map[string]any)
	property := formSchema["properties"].(map[string]any)["format"].(map[string]any)
	if _, exposed := property["default"]; exposed {
		t.Fatal("provider field default should not be exposed in the UI projection")
	}
}

func TestInboxMCPInputResponsesValidateSchemaAndActions(t *testing.T) {
	requests := inboxMCPInputFixture()
	valid := map[string]any{"confirm": map[string]any{"action": "accept", "content": map[string]any{"format": "html", "count": float64(2)}}}
	if err := validateInboxMCPInputResponses(requests, valid); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}
	cases := []map[string]any{
		{"confirm": map[string]any{"action": "accept", "content": map[string]any{"format": "pdf"}}},
		{"confirm": map[string]any{"action": "accept", "content": map[string]any{"count": float64(2.5)}}},
		{"confirm": map[string]any{"action": "accept", "content": map[string]any{"format": "html", "extra": true}}},
		{"confirm": map[string]any{"action": "decline", "content": map[string]any{}}},
	}
	for i, response := range cases {
		if err := validateInboxMCPInputResponses(requests, response); err == nil {
			t.Errorf("case %d should be rejected", i)
		}
	}
}

func TestInboxMCPInputRejectsUnsupportedElicitationMode(t *testing.T) {
	requests := inboxMCPInputFixture()
	requests["confirm"].(map[string]any)["params"].(map[string]any)["mode"] = "sampling"
	if err := validateInboxMCPInputRequests(requests); err == nil {
		t.Fatal("unsupported MCP elicitation mode must be rejected")
	}
}

func TestInboxMCPInputURLModeKeepsProviderURLEncrypted(t *testing.T) {
	secretURL := "https://login.provider.example/connect?state=private-flow-token"
	requests := map[string]any{"authorize": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "url", "message": "Sign in with your provider.", "url": secretURL, "elicitationId": "flow-1"}}}
	if err := validateInboxMCPInputRequests(requests); err != nil {
		t.Fatalf("valid HTTPS URL elicitation rejected: %v", err)
	}
	raw, err := json.Marshal(inboxMCPInputAction{ToolName: "connect", Arguments: map[string]any{}, RequestState: "state", InputRequests: requests})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := sealInboxMCPInputAction(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, secretURL) || strings.Contains(sealed, "private-flow-token") {
		t.Fatal("provider URL or flow secret must not be stored in the visible card projection")
	}
	card, cipher, err := parseInboxMCPInputStored(json.RawMessage(sealed))
	if err != nil {
		t.Fatal(err)
	}
	params := card.InputRequests["authorize"].(map[string]any)["params"].(map[string]any)
	if params["mode"] != "url" || params["target_host"] != "login.provider.example" {
		t.Fatalf("unexpected safe URL projection: %#v", params)
	}
	continuation, err := decryptInboxMCPInput(cipher)
	if err != nil || continuation.InputRequests["authorize"].(map[string]any)["params"].(map[string]any)["url"] != secretURL {
		t.Fatalf("encrypted URL continuation was not preserved: action=%#v err=%v", continuation, err)
	}
	valid := map[string]any{"authorize": map[string]any{"action": "accept"}}
	if err := validateInboxMCPInputResponses(requests, valid); err != nil {
		t.Fatalf("valid URL completion rejected: %v", err)
	}
	withContent := map[string]any{"authorize": map[string]any{"action": "accept", "content": map[string]any{"secret": "x"}}}
	if err := validateInboxMCPInputResponses(requests, withContent); err == nil {
		t.Fatal("URL elicitation must not accept secret form content")
	}
}

func TestInboxMCPInputURLRequiresHTTPSExceptLoopback(t *testing.T) {
	for _, target := range []string{"https://provider.example/oauth", "http://localhost:8080/oauth", "http://127.0.0.1/oauth", "http://[::1]/oauth"} {
		if err := validateInboxMCPInputURL(target); err != nil {
			t.Errorf("expected URL to be allowed: %s: %v", target, err)
		}
	}
	for _, target := range []string{"http://provider.example/oauth", "javascript:alert(1)", "https://user:pass@provider.example/oauth", "//provider.example/oauth"} {
		if err := validateInboxMCPInputURL(target); err == nil {
			t.Errorf("expected unsafe URL to be rejected: %s", target)
		}
	}
}
