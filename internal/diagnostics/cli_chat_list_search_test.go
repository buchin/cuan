package diagnostics

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatListSearchForwardsQueryAndStatus(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	var gotQuery, gotTab, gotView string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/chat/contacts" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query().Get("q")
		gotTab = r.URL.Query().Get("tab")
		gotView = r.URL.Query().Get("view")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contacts":[{"conversation_id":"room-tebar","name":"Tebar MCP distribution","workflow_status":"done","search_snippet":"Selesaikan integrasi Tebar MCP","updated_at":"2026-12-10T00:00:00Z"}],"total":1}`))
	}))
	defer server.Close()

	old := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = old })

	var out, errs bytes.Buffer
	code := RunChatCLI([]string{"list", "--query", "Tebar MCP", "--status", "done"}, &out, &errs)
	if code != 0 {
		t.Fatalf("expected code 0, got %d: %s", code, errs.String())
	}
	if gotQuery != "Tebar MCP" || gotTab != "done" || gotView != "list" {
		t.Fatalf("query/status not forwarded: q=%q tab=%q view=%q", gotQuery, gotTab, gotView)
	}
	output := out.String()
	for _, want := range []string{"room-tebar", "Tebar MCP distribution", "Status: done", "Selesaikan integrasi Tebar MCP"} {
		if !strings.Contains(output, want) {
			t.Fatalf("CLI output missing %q: %s", want, output)
		}
	}
}
