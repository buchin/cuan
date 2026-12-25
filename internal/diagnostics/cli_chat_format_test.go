package diagnostics

import "testing"

func TestFormatApprovalCardLine(t *testing.T) {
	cases := []struct {
		name string
		plan map[string]any
		want string
	}{
		{
			name: "nil map falls back to Pending approval",
			plan: nil,
			want: "  [Approval card: Pending approval]",
		},
		{
			name: "empty title falls back to Pending approval",
			plan: map[string]any{"title": ""},
			want: "  [Approval card: Pending approval]",
		},
		{
			name: "title with surrounding spaces is trimmed",
			plan: map[string]any{"title": "  Deploy API  "},
			want: "  [Approval card: Deploy API]",
		},
		{
			name: "title and category displayed with parentheses",
			plan: map[string]any{"title": "Deploy API", "execution_category": "ops"},
			want: "  [Approval card: Deploy API (ops)]",
		},
		{
			name: "whitespace-only category omits parentheses",
			plan: map[string]any{"title": "Deploy API", "execution_category": "   "},
			want: "  [Approval card: Deploy API]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatApprovalCardLine(tc.plan)
			if got != tc.want {
				t.Fatalf("formatApprovalCardLine(%#v) = %q, want %q", tc.plan, got, tc.want)
			}
		})
	}
}
