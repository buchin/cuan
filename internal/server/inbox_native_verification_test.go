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
		{"mixed test and prod go file", []string{"internal/diagnostics/cli_chat_approval_test.go", "internal/diagnostics/cli_chat.go"}, false},
		{"prod tsx file", []string{"web/src/features/tasks/TaskTerminal.tsx"}, false},
		{"deploy script", []string{"scripts/deploy.sh"}, false},
		{"spec file", []string{"web/src/foo.spec.ts"}, true},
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
