package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMCPSearchInboxUsesUniversalSearch pins that the MCP search tool is a thin
// read-only client of the existing /api/v1/search conversations group instead of
// a new SQL path.
func TestMCPSearchInboxUsesUniversalSearch(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	var searchQueries []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer owner-token" {
			t.Errorf("missing owner identity on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/mcp/remote-tools":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"tools":[]}`))
		case "/api/v1/search":
			q := r.URL.Query().Get("q")
			searchQueries = append(searchQueries, q)
			w.Header().Set("Content-Type", "application/json")
			switch q {
			case "room title":
				w.Write([]byte(`{"groups":[{"kind":"contacts","items":[{"id":"c1","title":"x","snippet":"x","url":"/contacts?contact=c1"}]},{"kind":"conversations","items":[{"id":"room-1","title":"Invoice room","snippet":"","url":"/inbox/room-1"}],"has_more":false}]}`))
			case "message body":
				w.Write([]byte(`{"groups":[{"kind":"conversations","items":[{"id":"room-2","title":"Support thread","snippet":"please send the invoice","url":"/inbox/room-2?message=m1"}],"has_more":true}]}`))
			default:
				w.Write([]byte(`{"groups":[{"kind":"conversations","items":[],"has_more":false}]}`))
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()

	old := globalCuanClient
	t.Cleanup(func() { globalCuanClient = old })
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner-token", HTTPClient: api.Client()}

	requests := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_inbox","arguments":{"q":"room title"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_inbox","arguments":{"q":"message body"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_inbox","arguments":{"q":"nothing here"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"search_inbox","arguments":{"q":"x"}}}` + "\n"

	var out, errOut bytes.Buffer
	if code := RunMCP(strings.NewReader(requests), &out, &errOut); code != 0 {
		t.Fatalf("MCP transport failed: %s", errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("lost MCP responses: %s", out.String())
	}

	if !strings.Contains(lines[0], `"name":"search_inbox"`) {
		t.Fatalf("search_inbox missing from tools/list: %s", lines[0])
	}

	var listed struct {
		Result struct {
			Tools []mcpToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &listed); err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	for _, tool := range listed.Result.Tools {
		if tool.Name == "search_inbox" {
			schema = tool.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("search_inbox schema missing")
	}
	if props, _ := schema["properties"].(map[string]any); props["q"] == nil {
		t.Fatalf("search_inbox must accept q: %#v", schema)
	}

	var byTitle struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &byTitle); err != nil {
		t.Fatal(err)
	}
	if byTitle.Result.IsError {
		t.Fatalf("title search errored: %s", lines[1])
	}
	if !strings.Contains(byTitle.Result.Content[0].Text, `"room_id": "room-1"`) ||
		!strings.Contains(byTitle.Result.Content[0].Text, `"url": "/inbox/room-1"`) {
		t.Fatalf("title match lost room/snippet/url: %s", lines[1])
	}

	var byBody struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &byBody); err != nil {
		t.Fatal(err)
	}
	if byBody.Result.IsError {
		t.Fatalf("message search errored: %s", lines[2])
	}
	if !strings.Contains(byBody.Result.Content[0].Text, `"room_id": "room-2"`) ||
		!strings.Contains(byBody.Result.Content[0].Text, `please send the invoice`) ||
		!strings.Contains(byBody.Result.Content[0].Text, `/inbox/room-2?message=m1`) {
		t.Fatalf("message match lost room/snippet/url: %s", lines[2])
	}

	var empty struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Result.IsError {
		t.Fatalf("empty result treated as error: %s", lines[3])
	}
	if !strings.Contains(empty.Result.Content[0].Text, `"items": []`) {
		t.Fatalf("empty result must be an empty array: %s", lines[3])
	}

	var short struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &short); err != nil {
		t.Fatal(err)
	}
	if !short.Result.IsError || !strings.Contains(short.Result.Content[0].Text, "2") {
		t.Fatalf("short query must return a clear validation error: %s", lines[4])
	}

	// The short query must never reach the network; the three valid searches go
	// through the existing universal search endpoint.
	if len(searchQueries) != 3 {
		t.Fatalf("unexpected search requests: %v", searchQueries)
	}
}
