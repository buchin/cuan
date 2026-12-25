package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func setupChatMessagesAuthorFixture(t *testing.T, roomID string, messages []map[string]any) {
	t.Helper()
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	payload, err := json.Marshal(map[string]any{
		"messages": messages,
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/chat/conversations/"+roomID+"/messages" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)

	old := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = old })
}

func TestChatMessagesAuthorFilter(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "  Alice  ",
			"author_type": "user",
			"content":     "Message from Alice",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name": "Assistant",
			"author_type": "  BOT  ",
			"content":     "Message from Assistant",
			"created_at":  "2026-12-25T08:01:00Z",
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Message from Bob",
			"created_at":  "2026-12-25T08:02:00Z",
		},
	}

	cases := []struct {
		name      string
		args      []string
		wantCount int
		wantTexts []string
		forbid    []string
	}{
		{
			name:      "author_name case-insensitive with whitespace trimming",
			args:      []string{"messages", "room-author", "--author", "  aLiCe  "},
			wantCount: 1,
			wantTexts: []string{"Message from Alice"},
			forbid:    []string{"Message from Assistant", "Message from Bob"},
		},
		{
			name:      "author_type case-insensitive with whitespace trimming",
			args:      []string{"messages", "room-author", "--author", "bot"},
			wantCount: 1,
			wantTexts: []string{"Message from Assistant"},
			forbid:    []string{"Message from Alice", "Message from Bob"},
		},
		{
			name:      "without author flag shows all messages",
			args:      []string{"messages", "room-author"},
			wantCount: 3,
			wantTexts: []string{"Message from Alice", "Message from Assistant", "Message from Bob"},
		},
		{
			name:      "whitespace-only author flag shows all messages",
			args:      []string{"messages", "room-author", "--author", "   "},
			wantCount: 3,
			wantTexts: []string{"Message from Alice", "Message from Assistant", "Message from Bob"},
		},
		{
			name:      "no matching author shows zero messages",
			args:      []string{"messages", "room-author", "--author", "nobody"},
			wantCount: 0,
			forbid:    []string{"Message from Alice", "Message from Assistant", "Message from Bob"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-author", messages)

			var out, errs bytes.Buffer
			code := RunChatCLI(tc.args, &out, &errs)
			if code != 0 {
				t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
			}

			output := out.String()
			wantHeader := "(0 messages)"
			switch tc.wantCount {
			case 1:
				wantHeader = "(1 messages)"
			case 3:
				wantHeader = "(3 messages)"
			}
			if !strings.Contains(output, wantHeader) {
				t.Fatalf("expected header containing %q, got:\n%s", wantHeader, output)
			}
			for _, want := range tc.wantTexts {
				if !strings.Contains(output, want) {
					t.Fatalf("output missing %q:\n%s", want, output)
				}
			}
			for _, forbid := range tc.forbid {
				if strings.Contains(output, forbid) {
					t.Fatalf("output unexpectedly contained %q:\n%s", forbid, output)
				}
			}
		})
	}
}

func TestChatMessagesAuthorFilterJSON(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Hello from Alice",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name": "  Cuan Bot  ",
			"author_type": "assistant",
			"content":     "Reply from bot",
			"created_at":  "2026-12-25T08:01:00Z",
		},
	}

	cases := []struct {
		name        string
		args        []string
		wantContent []string
	}{
		{
			name:        "json filter by author_name case-insensitive",
			args:        []string{"messages", "room-author-json", "--author", "  cuan bot ", "--json"},
			wantContent: []string{"Reply from bot"},
		},
		{
			name:        "json filter by author_type",
			args:        []string{"messages", "room-author-json", "--author", "USER", "--json"},
			wantContent: []string{"Hello from Alice"},
		},
		{
			name:        "json filter without author returns all",
			args:        []string{"messages", "room-author-json", "--json"},
			wantContent: []string{"Hello from Alice", "Reply from bot"},
		},
		{
			name:        "json filter with no match returns empty slice",
			args:        []string{"messages", "room-author-json", "--author", "unknown", "--json"},
			wantContent: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-author-json", messages)

			var out, errs bytes.Buffer
			code := RunChatCLI(tc.args, &out, &errs)
			if code != 0 {
				t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
			}

			var decoded struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
				t.Fatalf("invalid json output: %v\n%s", err, out.String())
			}
			if decoded.Messages == nil {
				t.Fatalf("expected non-nil messages array in JSON:\n%s", out.String())
			}
			if len(decoded.Messages) != len(tc.wantContent) {
				t.Fatalf("expected %d messages, got %d:\n%s", len(tc.wantContent), len(decoded.Messages), out.String())
			}
			for i, want := range tc.wantContent {
				got, _ := decoded.Messages[i]["content"].(string)
				if got != want {
					t.Fatalf("message[%d] content = %q, want %q", i, got, want)
				}
			}
		})
	}
}
