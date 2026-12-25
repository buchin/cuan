package diagnostics

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestChatMessagesOnlyApprovalFilter(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Alice regular message",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name":   "Alice",
			"author_type":   "user",
			"content":       "Alice null approval",
			"created_at":    "2026-12-25T08:01:00Z",
			"approval_plan": nil,
		},
		{
			"author_name": "Assistant",
			"author_type": "agent",
			"content":     "Assistant approval without attachment",
			"created_at":  "2026-12-25T08:02:00Z",
			"approval_plan": map[string]any{
				"title":              "Run migration",
				"execution_category": "ops",
			},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Bob approval with attachment",
			"created_at":  "2026-12-25T08:03:00Z",
			"approval_plan": map[string]any{
				"title": "Deploy service",
			},
			"attachments": []any{
				map[string]any{"id": "att-1", "name": "diff.patch", "type": "text/plain"},
			},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Bob attachment without approval",
			"created_at":  "2026-12-25T08:04:00Z",
			"attachments": []any{
				map[string]any{"id": "att-2", "name": "notes.txt", "type": "text/plain"},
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
			name:     "only-approval returns only messages with non-nil approval_plan",
			args:     []string{"messages", "room-only-approval", "--only-approval"},
			wantHead: "(2 messages):",
			wantTexts: []string{
				"Assistant approval without attachment",
				"[Approval card: Run migration (ops)]",
				"Bob approval with attachment",
				"[Approval card: Deploy service]",
			},
			forbid: []string{
				"Alice regular message",
				"Alice null approval",
				"Bob attachment without approval",
			},
		},
		{
			name:     "only-approval combined with author",
			args:     []string{"messages", "room-only-approval", "--only-approval", "--author", "assistant"},
			wantHead: "(1 messages):",
			wantTexts: []string{
				"Assistant approval without attachment",
			},
			forbid: []string{
				"Alice regular message",
				"Alice null approval",
				"Bob approval with attachment",
				"Bob attachment without approval",
			},
		},
		{
			name:     "only-approval combined with has-attachments",
			args:     []string{"messages", "room-only-approval", "--only-approval", "--has-attachments"},
			wantHead: "(1 messages):",
			wantTexts: []string{
				"Bob approval with attachment",
				"[Attachment: diff.patch",
			},
			forbid: []string{
				"Alice regular message",
				"Alice null approval",
				"Assistant approval without attachment",
				"Bob attachment without approval",
			},
		},
		{
			name:     "only-approval combined with author and has-attachments",
			args:     []string{"messages", "room-only-approval", "--only-approval", "--author", "BOB", "--has-attachments"},
			wantHead: "(1 messages):",
			wantTexts: []string{
				"Bob approval with attachment",
			},
			forbid: []string{
				"Alice regular message",
				"Alice null approval",
				"Assistant approval without attachment",
				"Bob attachment without approval",
			},
		},
		{
			name:     "only-approval combined with unmatched author returns zero messages",
			args:     []string{"messages", "room-only-approval", "--only-approval", "--author", "alice"},
			wantHead: "(0 messages):",
			forbid: []string{
				"Alice regular message",
				"Alice null approval",
				"Assistant approval without attachment",
				"Bob approval with attachment",
				"Bob attachment without approval",
			},
		},
		{
			name:     "without only-approval returns all messages",
			args:     []string{"messages", "room-only-approval"},
			wantHead: "(5 messages):",
			wantTexts: []string{
				"Alice regular message",
				"Alice null approval",
				"Assistant approval without attachment",
				"Bob approval with attachment",
				"Bob attachment without approval",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-only-approval", messages)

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

func TestChatMessagesOnlyApprovalFilterJSON(t *testing.T) {
	messages := []map[string]any{
		{
			"author_name": "Alice",
			"author_type": "user",
			"content":     "Regular message",
			"created_at":  "2026-12-25T08:00:00Z",
		},
		{
			"author_name":   "Alice",
			"author_type":   "user",
			"content":       "Null approval",
			"created_at":    "2026-12-25T08:01:00Z",
			"approval_plan": nil,
		},
		{
			"author_name": "Assistant",
			"author_type": "agent",
			"content":     "Approval only",
			"created_at":  "2026-12-25T08:02:00Z",
			"approval_plan": map[string]any{
				"title": "Run checks",
			},
		},
		{
			"author_name": "Bob",
			"author_type": "agent",
			"content":     "Approval with attachment",
			"created_at":  "2026-12-25T08:03:00Z",
			"approval_plan": map[string]any{
				"title": "Ship release",
			},
			"attachments": []any{
				map[string]any{"id": "att-1", "name": "report.md", "type": "text/markdown"},
			},
		},
	}

	cases := []struct {
		name        string
		args        []string
		wantContent []string
	}{
		{
			name:        "json only-approval returns only messages with non-nil approval_plan",
			args:        []string{"messages", "room-only-approval-json", "--only-approval", "--json"},
			wantContent: []string{"Approval only", "Approval with attachment"},
		},
		{
			name:        "json only-approval combined with author",
			args:        []string{"messages", "room-only-approval-json", "--only-approval", "--author", "assistant", "--json"},
			wantContent: []string{"Approval only"},
		},
		{
			name:        "json only-approval combined with has-attachments",
			args:        []string{"messages", "room-only-approval-json", "--only-approval", "--has-attachments", "--json"},
			wantContent: []string{"Approval with attachment"},
		},
		{
			name:        "json only-approval with author and has-attachments",
			args:        []string{"messages", "room-only-approval-json", "--only-approval", "--author", "bob", "--has-attachments", "--json"},
			wantContent: []string{"Approval with attachment"},
		},
		{
			name:        "json only-approval with unmatched author returns empty slice",
			args:        []string{"messages", "room-only-approval-json", "--only-approval", "--author", "alice", "--json"},
			wantContent: []string{},
		},
		{
			name:        "json without only-approval returns all messages",
			args:        []string{"messages", "room-only-approval-json", "--json"},
			wantContent: []string{"Regular message", "Null approval", "Approval only", "Approval with attachment"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupChatMessagesAuthorFixture(t, "room-only-approval-json", messages)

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

func TestChatMessagesOnlyApprovalUsage(t *testing.T) {
	t.Run("help output lists --only-approval", func(t *testing.T) {
		var out, errs bytes.Buffer
		code := RunChatCLI([]string{"help"}, &out, &errs)
		if code != 0 {
			t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
		}
		if !strings.Contains(out.String(), "--only-approval") {
			t.Fatalf("help output missing --only-approval:\n%s", out.String())
		}
	})

	t.Run("missing room-id usage lists --only-approval", func(t *testing.T) {
		var out, errs bytes.Buffer
		code := RunChatCLI([]string{"messages"}, &out, &errs)
		if code != 2 {
			t.Fatalf("expected exit code 2, got %d", code)
		}
		if !strings.Contains(errs.String(), "--only-approval") {
			t.Fatalf("usage output missing --only-approval:\n%s", errs.String())
		}
	})
}

func TestChatMessagesOnlyApprovalHelperTypedNil(t *testing.T) {
	var nilMap map[string]any
	if messageHasApprovalPlan(map[string]any{"approval_plan": nilMap}) {
		t.Fatal("expected typed nil map approval_plan to return false")
	}
	if messageHasApprovalPlan(map[string]any{"approval_plan": nil}) {
		t.Fatal("expected untyped nil approval_plan to return false")
	}
	if messageHasApprovalPlan(map[string]any{}) {
		t.Fatal("expected missing approval_plan to return false")
	}
	if messageHasApprovalPlan(InboxMessage{Content: "plain"}) {
		t.Fatal("expected InboxMessage without approval_plan to return false")
	}
	if !messageHasApprovalPlan(map[string]any{"approval_plan": map[string]any{}}) {
		t.Fatal("expected non-nil empty map approval_plan to return true")
	}
}
