package diagnostics

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestChatMessagesHasAttachmentsFilter(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Alice text only",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Alice with screenshot",
			"created_at":  "2026-12-25T08:01:00Z",
			"attachments": []any{
				map[string]any{"id": "att-1", "name": "screen.png", "type": "image/png"},
			},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Bob empty attachments",
			"created_at":  "2026-12-25T08:02:00Z",
			"attachments": []any{},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Bob null attachments",
			"created_at":  "2026-12-25T08:03:00Z",
			"attachments": nil,
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Bob with report",
			"created_at":  "2026-12-25T08:04:00Z",
			"attachments": []any{
				map[string]any{"id": "att-2", "name": "report.pdf", "type": "application/pdf"},
			},
		},
	}

	cases := []struct {
		name      string
		args      []string
		wantHead  string
		wantTexts []string
		forbid    []string
	}{
		{
			name:     "has-attachments alone returns only messages with non-empty attachments",
			args:     []string{"messages", "room-att", "--has-attachments"},
			wantHead: "(2 messages)",
			wantTexts: []string{
				"Alice with screenshot",
				"[Attachment: screen.png (id: att-1, type: image/png)]",
				"Bob with report",
				"[Attachment: report.pdf (id: att-2, type: application/pdf)]",
			},
			forbid: []string{
				"Alice text only",
				"Bob empty attachments",
				"Bob null attachments",
			},
		},
		{
			name:     "has-attachments combined with author_name",
			args:     []string{"messages", "room-att", "--has-attachments", "--author", "alice"},
			wantHead: "(1 messages)",
			wantTexts: []string{
				"Alice with screenshot",
			},
			forbid: []string{
				"Alice text only",
				"Bob empty attachments",
				"Bob null attachments",
				"Bob with report",
			},
		},
		{
			name:     "has-attachments combined with author_type",
			args:     []string{"messages", "room-att", "--author", "AGENT", "--has-attachments"},
			wantHead: "(1 messages)",
			wantTexts: []string{
				"Bob with report",
			},
			forbid: []string{
				"Alice text only",
				"Alice with screenshot",
				"Bob empty attachments",
				"Bob null attachments",
			},
		},
		{
			name:     "has-attachments with unmatched author returns zero messages",
			args:     []string{"messages", "room-att", "--has-attachments", "--author", "nobody"},
			wantHead: "(0 messages)",
			forbid: []string{
				"Alice text only",
				"Alice with screenshot",
				"Bob empty attachments",
				"Bob null attachments",
				"Bob with report",
			},
		},
		{
			name:     "without has-attachments shows all messages",
			args:     []string{"messages", "room-att"},
			wantHead: "(5 messages)",
			wantTexts: []string{
				"Alice text only",
				"Alice with screenshot",
				"Bob empty attachments",
				"Bob null attachments",
				"Bob with report",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-att", messages)

			var out, errs bytes.Buffer
			code := RunChatCLI(tc.args, &out, &errs)
			if code != 0 {
				t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
			}

			output := out.String()
			if !strings.Contains(output, tc.wantHead) {
				t.Fatalf("expected header containing %q, got:\n%s", tc.wantHead, output)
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

func TestChatMessagesHasAttachmentsFilterJSON(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Text only",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "With image",
			"created_at":  "2026-12-25T08:01:00Z",
			"attachments": []any{
				map[string]any{"id": "att-1", "name": "img.png", "type": "image/png"},
			},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Empty slice",
			"created_at":  "2026-12-25T08:02:00Z",
			"attachments": []any{},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "With log",
			"created_at":  "2026-12-25T08:03:00Z",
			"attachments": []any{
				map[string]any{"id": "att-2", "name": "debug.log", "type": "text/plain"},
			},
		},
	}

	cases := []struct {
		name        string
		args        []string
		wantContent []string
	}{
		{
			name:        "json has-attachments returns only messages with attachments",
			args:        []string{"messages", "room-att-json", "--has-attachments", "--json"},
			wantContent: []string{"With image", "With log"},
		},
		{
			name:        "json has-attachments combined with author",
			args:        []string{"messages", "room-att-json", "--has-attachments", "--author", "bob", "--json"},
			wantContent: []string{"With log"},
		},
		{
			name:        "json has-attachments with unmatched author returns empty slice",
			args:        []string{"messages", "room-att-json", "--has-attachments", "--author", "nobody", "--json"},
			wantContent: []string{},
		},
		{
			name:        "json without has-attachments returns all messages",
			args:        []string{"messages", "room-att-json", "--json"},
			wantContent: []string{"Text only", "With image", "Empty slice", "With log"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-att-json", messages)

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

func TestChatMessagesHasAttachmentsUsage(t *testing.T) {
	t.Run("help output lists --has-attachments", func(t *testing.T) {
		var out, errs bytes.Buffer
		code := RunChatCLI([]string{"help"}, &out, &errs)
		if code != 0 {
			t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
		}
		if !strings.Contains(out.String(), "--has-attachments") {
			t.Fatalf("help output missing --has-attachments:\n%s", out.String())
		}
	})

	t.Run("missing room-id usage lists --has-attachments", func(t *testing.T) {
		var out, errs bytes.Buffer
		code := RunChatCLI([]string{"messages"}, &out, &errs)
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		if !strings.Contains(errs.String(), "--has-attachments") {
			t.Fatalf("usage output missing --has-attachments:\n%s", errs.String())
		}
	})
}
