package server

import (
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/workflow"
)

// The coordinator prompt must keep the opening goal in a phased plan and re-read
// the opening intent after a task completes, so a finished prerequisite step is
// never treated as the whole conversation being answered.
func TestCoordinatorPromptPreservesOpeningGoalAndReReadsIntent(t *testing.T) {
	for _, want := range []string{
		"PRESERVE THE OPENING GOAL",
		"chain it into one multi-phase plan that ends in solving the opening problem",
	} {
		if !strings.Contains(workflow.Coordinator, want) {
			t.Fatalf("coordinator.md missing phased-opening-goal rule %q", want)
		}
	}
	for _, want := range []string{
		"RE-READ THE OPENING INTENT AFTER COMPLETION",
		"opening goal is not fully answered",
	} {
		if !strings.Contains(inboxScrumMasterDirectives, want) {
			t.Fatalf("coordinator directives missing post-completion intent re-read %q", want)
		}
	}
}
