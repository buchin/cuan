package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodexRetainedPatchesRequireMatchingWorkspace(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "rollout.jsonl")
	data := `{"type":"session_meta","payload":{"id":"fixture","cwd":"/project/cuan"}}
{"timestamp":"2026-12-13T01:00:00Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: code.go\n*** End Patch"}}
{"timestamp":"2026-12-13T01:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"unrelated"}}
`
	if err := os.WriteFile(log, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if got := codexRetainedPatches(log, "/project/cuan", time.Time{}, 10); len(got) != 1 || got[0].Session != "fixture" {
		t.Fatalf("unexpected retained patches: %+v", got)
	}
	if got := codexRetainedPatches(log, "/project/other", time.Time{}, 10); len(got) != 0 {
		t.Fatal("unrelated workspace exported")
	}
}
