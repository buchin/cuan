package deploycoord

import (
	"strings"
	"testing"
)

func TestCleanCheckoutDependencyHint(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want string
	}{
		{
			name: "missing composer binary",
			out:  "ops/bin/deploy: line 56: /tmp/checkout/vendor/bin/dep: No such file or directory",
			want: "composer install",
		},
		{
			name: "missing tsc",
			out:  "> app@1.0.0 build\n> tsc && vite build\nsh: 1: tsc: not found",
			want: "npm ci",
		},
		{
			name: "missing node_modules bin",
			out:  "sh: ./node_modules/.bin/esbuild: not found",
			want: "npm ci",
		},
		{
			name: "unrelated error",
			out:  "syntax error in deploy.sh line 10",
			want: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CleanCheckoutDependencyHint(tc.out)
			if tc.want == "" {
				if got != "" {
					t.Fatalf("expected empty hint, got %q", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("hint %q does not contain %q", got, tc.want)
			}
		})
	}
}
