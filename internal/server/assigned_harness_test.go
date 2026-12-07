package server

import (
	"testing"

	"github.com/buchin/cuan/internal/db"
)

// The claim must carry a canonical harness name. A raw provider alias ("xai")
// silently filtered out every brain of that runtime, so a task reported
// "capacity full" while the owner's Grok brain sat idle.
func TestAssignedHarnessForCanonicalisesAliases(t *testing.T) {
	cases := []struct {
		name  string
		agent *db.Agent
		want  string
	}{
		{"opencode provider", &db.Agent{Provider: "opencode"}, "opencode"},
		{"opencode harness", &db.Agent{Harness: "opencode"}, "opencode"},
		{"xai provider", &db.Agent{Provider: "xai"}, "grok"},
		{"anthropic provider", &db.Agent{Provider: "anthropic"}, "claude"},
		{"openai provider", &db.Agent{Provider: "openai"}, "codex"},
		{"antigravity provider", &db.Agent{Provider: "antigravity"}, "agy"},
		{"commandcode provider", &db.Agent{Provider: "commandcode"}, "commandcode"},
		{"unknown runtime is not pinned to agy", &db.Agent{Provider: "not-a-harness"}, "not-a-harness"},
		{"no runtime at all", &db.Agent{}, ""},
		{"nil agent", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := assignedHarnessFor(tc.agent); got != tc.want {
				t.Fatalf("assignedHarnessFor(%+v) = %q, want %q", tc.agent, got, tc.want)
			}
		})
	}
}
