package server

import "testing"

func TestIsNonRuntimeChangedFiles(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  bool
	}{
		{"empty fails closed", nil, false},
		{"go unit test only", []string{"internal/diagnostics/cli_chat_approval_test.go"}, true},
		{"js/mjs tests and docs", []string{"web/tests/item-actions-error.test.mjs", "docs/README.md"}, true},
		{"standalone cli and test", []string{"internal/diagnostics/cli_chat_approval_test.go", "internal/diagnostics/cli_chat.go"}, true},
		{"cmd cuan cli only", []string{"cmd/cuan/main.go"}, true},
		{"mcp server diagnostics still inspected", []string{"internal/diagnostics/mcp.go"}, false},
		{"mixed test and prod server file", []string{"internal/server/foo_test.go", "internal/server/foo.go"}, false},
		{"prod tsx file", []string{"web/src/features/tasks/TaskTerminal.tsx"}, false},
		{"deploy script", []string{"scripts/deploy.sh"}, false},
		{"spec file", []string{"web/src/foo.spec.ts"}, true},
		{"nested docs path", []string{"docs/design/guide.md"}, true},
		{"file in __tests__ dir", []string{"web/src/__tests__/widget.test.tsx"}, true},
		{"blank entry fails closed", []string{"internal/a_test.go", " "}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNonRuntimeChangedFiles(tc.files); got != tc.want {
				t.Fatalf("isNonRuntimeChangedFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}
