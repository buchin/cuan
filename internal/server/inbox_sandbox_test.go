package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
)

// Existing provider protocol fixtures deliberately bypass filesystem isolation;
// the separate real-bwrap tests in internal/server/inboxsandbox verify the OS boundary without inference.
func installInboxSandboxStub(t *testing.T, bin string) {
	t.Helper()
	script := "#!/bin/sh\nwhile [ \"$#\" -gt 0 ]; do if [ \"$1\" = -- ]; then shift; exec \"$@\"; fi; shift; done\nexit 99\n"
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestInboxExternalSandboxBlockedBeforeProvider(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	for name, script := range map[string]string{
		"bwrap": "#!/bin/sh\nexit 1\n",
		"agy":   "#!/bin/sh\ntouch \"$HOME/provider-started\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s := &Server{cfg: &config.Config{Environment: "staging"}}
	out, failure := s.executeInboxCLI(context.Background(), "fixture", "agy", "Inspect README", home, t.TempDir(), nil)
	if out != "" || !strings.Contains(failure, "sandbox is unavailable") {
		t.Fatal(out, failure)
	}
	if _, err := os.Stat(filepath.Join(home, "provider-started")); !os.IsNotExist(err) {
		t.Fatal("provider launched before sandbox check")
	}
}
