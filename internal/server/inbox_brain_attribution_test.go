package server

import (
	"context"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// A reply must say which brain answered, and it must say it in the owner's
// language: a product name, not a routing id and not a harness. The platform
// records this from the route that actually returned output, so the answer cannot
// be a model's own guess about itself.
func TestInboxTurnReportsTheBrainThatAnswered(t *testing.T) {
	s, _, registered, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID

	// The turn runs the model the owner selected, which the catalog labels with a
	// product name. @cuan resolves routes from these ids; owners must not see them.
	registered.ModelID = "gemini-3.8-flash-medium"
	agent.DefaultCatalogCache().Set("agy", []agent.ModelInfo{{
		ID:          "gemini-3.8-flash-medium",
		Name:        "gemini-3.8-flash-medium",
		DisplayName: "Gemini 3.8 Flash (Medium)",
	}})
	t.Cleanup(func() { agent.DefaultCatalogCache().Invalidate("agy") })

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 100}}}
	}

	var trace []string
	output, failure := s.executeInboxWithFailover(context.Background(), owner, registered, "Hello", home, t.TempDir(), false, func(kind, text string) {
		trace = append(trace, kind+":"+text)
	})
	if failure != "" {
		t.Fatalf("turn failed: %q trace=%v", failure, trace)
	}
	if output == "" {
		t.Fatal("turn produced no reply")
	}

	answered := ""
	for _, item := range trace {
		if strings.HasPrefix(item, "brain_answered:") {
			answered = strings.TrimPrefix(item, "brain_answered:")
		}
	}
	if answered != "Gemini 3.8 Flash (Medium)" {
		t.Fatalf("reply did not name the brain that answered: %q trace=%v", answered, trace)
	}
	for _, jargon := range []string{"agy", "harness", "acct_", "byok_", "gemini-3.8-flash-medium"} {
		if strings.Contains(strings.ToLower(answered), jargon) {
			t.Fatalf("attribution exposes routing internals %q: %q", jargon, answered)
		}
	}
}
