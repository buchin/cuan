package task

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVisualVerificationBindsRecipeRunnerAndAttempt(t *testing.T) {
	recipe := VisualRecipe{Script: VisualVerificationScript, ScriptHash: strings.Repeat("a", 64), SourceCommit: strings.Repeat("b", 40)}
	receipt := VisualVerification{Recipe: recipe, Baseline: strings.Repeat("c", 64), Components: []string{"web/Component.tsx"}, Captures: []VisualCapture{{Path: "native-visual/mobile.png", SHA256: strings.Repeat("d", 64), Width: 390, Height: 844}}}
	for _, scenario := range []string{"valid", "agent binding", "agent capture", "other attempt", "other recipe", "escape", "hidden", "no coverage", "duplicate", "wrong dimensions", "wrong hash"} {
		t.Run(scenario, func(t *testing.T) {
			value := receipt
			value.Captures = append([]VisualCapture{}, receipt.Captures...)
			id := "attempt"
			bindingAuthor, captureAuthor := "coordinator", "runner"
			switch scenario {
			case "agent binding":
				bindingAuthor = "agent"
			case "agent capture":
				captureAuthor = "agent"
			case "other attempt":
				id = "other"
			case "other recipe":
				value.Recipe.ScriptHash = strings.Repeat("e", 64)
			case "escape":
				value.Captures[0].Path = "native-visual/../secret.png"
			case "hidden":
				value.Captures[0].Path = "native-visual/.secret.png"
			case "no coverage":
				value.Components = nil
			case "duplicate":
				value.Captures = append(value.Captures, value.Captures[0])
			case "wrong dimensions":
				value.Captures[0].Width = 0
			case "wrong hash":
				value.Captures[0].SHA256 = "fake"
			}
			rawRecipe, _ := json.Marshal(recipe)
			rawReceipt, _ := json.Marshal(value)
			activities := []*TaskActivity{{TaskID: "task", AttemptID: &id, ActivityType: ActivityVisualRecipe, Author: bindingAuthor, Message: string(rawRecipe)}, {TaskID: "task", AttemptID: &id, ActivityType: ActivityVisualVerification, Author: captureAuthor, Message: string(rawReceipt)}}
			verified := VisualVerificationForAttempt(activities, "task", "attempt", "runner")
			if (verified != nil) != (scenario == "valid") {
				t.Fatal("unbound visual provenance was accepted")
			}
		})
	}
}

func TestIsFrontendUIChangedFile(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"web/src/features/inbox/InboxView.tsx", true},
		{"./web/src/features/tasks/TaskSessionPage.tsx", true},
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
		// Mermaid loader family: routed to the diagrams visual area by
		// web/scripts/ui-visual-areas.mjs, so the runner must pass them
		// through even though web/scripts is otherwise excluded.
		{"web/mermaid-assets.ts", true},
		{"web/src/vite-env.d.ts", true},
		{"web/scripts/check-mermaid.mjs", true},
		{"web/scripts/mermaid-browser-checks.mjs", true},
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
		"./web/src/features/inbox/InboxView.tsx",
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
	if !HasFrontendUIChanges([]string{"internal/server/routes_runner.go", "web/src/index.css"}) {
		t.Fatal("mixed diff with a UI file was not recognized")
	}
	if HasFrontendUIChanges([]string{"internal/server/routes_runner.go", "docs/readme.md"}) {
		t.Fatal("backend/documentation diff was treated as UI")
	}
}
