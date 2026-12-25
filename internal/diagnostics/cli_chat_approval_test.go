package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatMessagesShowsApprovalCardIndicator(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	cases := []struct {
		name     string
		message  map[string]any
		wantLine string
		forbid   string
	}{
		{
			name: "title and execution_category",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Please review this plan.",
				"created_at":  "2026-12-25T08:00:00Z",
				"approval_plan": map[string]any{
					"title":              "Add approval indicator test",
					"execution_category": "coding",
				},
			},
			wantLine: "[Approval card: Add approval indicator test (coding)]",
		},
		{
			name: "title only",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Ready to proceed.",
				"created_at":  "2026-12-25T08:01:00Z",
				"approval_plan": map[string]any{
					"title": "Run targeted tests",
				},
			},
			wantLine: "[Approval card: Run targeted tests]",
		},
		{
			name: "whitespace-only execution_category",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Ready to deploy.",
				"created_at":  "2026-12-25T08:02:30Z",
				"approval_plan": map[string]any{
					"title":              "Deploy API",
					"execution_category": "   ",
				},
			},
			wantLine: "[Approval card: Deploy API]",
			forbid:   "(   )",
		},
		{
			name: "whitespace-only title with execution_category",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Waiting for ops confirmation.",
				"created_at":  "2026-12-25T08:02:45Z",
				"approval_plan": map[string]any{
					"title":              "   ",
					"execution_category": "ops",
				},
			},
			wantLine: "[Approval card: Pending approval (ops)]",
		},
		{
			name: "title with leading and trailing spaces",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Ready to deploy.",
				"created_at":  "2026-12-25T08:02:50Z",
				"approval_plan": map[string]any{
					"title": "  Deploy API  ",
				},
			},
			wantLine: "[Approval card: Deploy API]",
			forbid:   "  Deploy API  ",
		},
		{
			name: "execution_category with leading and trailing spaces",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Ready to deploy.",
				"created_at":  "2026-12-25T08:02:55Z",
				"approval_plan": map[string]any{
					"title":              "Deploy API",
					"execution_category": "  ops  ",
				},
			},
			wantLine: "[Approval card: Deploy API (ops)]",
			forbid:   "(  ops  )",
		},
		{
			name: "empty title fallback",
			message: map[string]any{
				"author_name": "Assistant",
				"content":     "Waiting for confirmation.",
				"created_at":  "2026-12-25T08:02:00Z",
				"approval_plan": map[string]any{
					"title": "   ",
				},
			},
			wantLine: "[Approval card: Pending approval]",
		},
		{
			name: "without approval_plan",
			message: map[string]any{
				"author_name": "User",
				"content":     "Regular conversation message.",
				"created_at":  "2026-12-25T08:03:00Z",
			},
			forbid: "[Approval card:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{
				"messages": []map[string]any{tc.message},
			})
			if err != nil {
				t.Fatalf("marshal fixture: %v", err)
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/chat/conversations/room-approval/messages" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(payload)
			}))
			defer server.Close()

			old := globalCuanClient
			globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "fixture", HTTPClient: server.Client()}
			t.Cleanup(func() { globalCuanClient = old })

			var out, errs bytes.Buffer
			code := RunChatCLI([]string{"messages", "room-approval"}, &out, &errs)
			if code != 0 {
				t.Fatalf("expected exit code 0, got %d: %s", code, errs.String())
			}

			output := out.String()
			if tc.wantLine != "" && !strings.Contains(output, tc.wantLine) {
				t.Fatalf("output missing %q:\n%s", tc.wantLine, output)
			}
			if tc.forbid != "" && strings.Contains(output, tc.forbid) {
				t.Fatalf("output unexpectedly contained %q:\n%s", tc.forbid, output)
			}
		})
	}
}
