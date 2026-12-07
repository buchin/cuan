package task

import "testing"

func TestIsFrontendUIChangedFile(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"web/src/features/inbox/InboxView.tsx", true},
		{"web/src/index.css", true},
		{"web/index.html", true},
		{"web/vite.config.ts", true},
		{"web/tailwind.config.js", true},
		{"web/package.json", true},
		{"web/public/logo.svg", true},
		{"internal/server/routes.go", false},
		{"internal/runner/gate.go", false},
		{"scripts/verify-ui.sh", false},
		{"web/scripts/verify-ui.mjs", false},
		{"web/tests/ui-visual-areas.test.mjs", false},
		{"web/src/__tests__/foo.test.tsx", false},
		{"docs/design/foo.md", false},
		{"README.md", false},
		{"web/src/components/Button.tsx", true},
		{"", false},
		{"../web/src/App.tsx", false},
	}
	for _, tc := range cases {
		if got := IsFrontendUIChangedFile(tc.name); got != tc.want {
			t.Fatalf("IsFrontendUIChangedFile(%q)=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestFrontendUIChangedFiles(t *testing.T) {
	got := FrontendUIChangedFiles([]string{
		"internal/server/routes.go",
		"web/src/features/inbox/InboxView.tsx",
		"web/tests/ui-visual-areas.test.mjs",
		"web/src/features/inbox/InboxView.tsx",
		"web/src/index.css",
	})
	want := []string{"web/src/features/inbox/InboxView.tsx", "web/src/index.css"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
