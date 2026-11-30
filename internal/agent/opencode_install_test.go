package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A Cuan brain must run the real agent harness. Us built-in "bootstrap runner"
// for opencode is a stand-in that merely echoes the prompt, so it must never be
// presented as an installed OpenCode CLI.
func TestOpenCodeBootstrapRunnerIsNotARealCLI(t *testing.T) {
	bm := NewBinaryManager(filepath.Join(t.TempDir(), "bin"))
	runner := bm.generateBootstrapRunner(HarnessOpenCode)

	out := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(out, []byte(runner), 0755); err != nil {
		t.Fatal(err)
	}
	if IsRealAgentCLI(out) {
		t.Fatalf("bootstrap stand-in was accepted as a real agent CLI: %s", runner)
	}
}

func TestOpenCodeInstallScriptIsOfficial(t *testing.T) {
	if !strings.HasPrefix(OpenCodeInstallScript, "https://opencode.ai/") {
		t.Fatalf("unexpected install source: %s", OpenCodeInstallScript)
	}
}

func TestOpenCodeInstallFailsLoudlyWithoutCurl(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no curl, no bash
	_, err := InstallOpenCodeBinary(context.Background(), 5*time.Second)
	if err == nil {
		t.Fatal("install reported success without curl")
	}
	if !strings.Contains(err.Error(), "curl") && !strings.Contains(err.Error(), "install failed") {
		t.Fatalf("install error is not actionable: %v", err)
	}
}
