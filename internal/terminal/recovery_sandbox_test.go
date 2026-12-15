package terminal

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecoveryCodexMountsIncludeBundledToolHost(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), ".codex-test", "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(codex, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := recoveryCodexMounts(codex); err == nil {
		t.Fatal("a CLI that cannot start its own tools must not be mounted")
	}
	if err := os.WriteFile(filepath.Join(binDir, "codex-code-mode-host"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	resolvedDir, err := filepath.EvalSymlinks(binDir)
	if err != nil {
		t.Fatal(err)
	}
	mounts, err := recoveryCodexMounts(codex)
	if err != nil || !slices.Equal(mounts, []string{"--ro-bind", resolvedDir, filepath.Dir(recoveryCodexPath)}) {
		t.Fatalf("Codex and its sibling tool host must share a mount: %v (%v)", mounts, err)
	}
}
