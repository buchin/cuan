package terminal

import (
	"reflect"
	"testing"
)

// The handoff prompt must ride each harness's own initial-prompt argv shape
// (mirroring RunTaskAgent's cfg.Prompt handling), and harnesses without a
// safe interactive argv prompt surface must be left untouched rather than
// launched with a guessed argument.
func TestAppendProjectWorkerPromptArgs(t *testing.T) {
	cases := []struct {
		harness string
		want    []string
	}{
		{"codex", []string{"base", "--", "lanjutkan"}},
		{"agy", []string{"base", "--prompt-interactive", "lanjutkan"}},
		{"claude", []string{"base", "lanjutkan"}},
		{"commandcode", []string{"base", "lanjutkan"}},
		{"opencode", []string{"base"}},
		{"grok", []string{"base"}},
		{"", []string{"base"}},
	}
	for _, tc := range cases {
		got := appendProjectWorkerPromptArgs([]string{"base"}, tc.harness, "lanjutkan")
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("harness %q: got %v, want %v", tc.harness, got, tc.want)
		}
	}

	if label := envHarnessLabel([]string{"CUAN_AGENT_HARNESS=Codex"}, "agy"); label != "codex" {
		t.Fatalf("env harness label = %q, want codex", label)
	}
	if label := envHarnessLabel(nil, "CommandCode"); label != "commandcode" {
		t.Fatalf("provider label = %q, want commandcode", label)
	}
}
