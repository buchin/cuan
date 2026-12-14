package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenCodexRunHomeTightensEmptyLeftoverCacheDirAndRejectsExposedAuthOrSymlink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"account-privacy-test","refresh_token":"fixture-refresh"}}`
	account, err := SaveCodexSubscription("owner", []byte(auth))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := ProviderAccountHome("owner", account.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtimeHome := codexRuntimeHome(profile)
	t.Cleanup(func() { _ = os.RemoveAll(runtimeHome) })

	// 1. Simulate leftover 0755 cache dirs without auth.json created by Codex CLI.
	if err := os.MkdirAll(filepath.Join(runtimeHome, "plugins"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(runtimeHome, 0755); err != nil {
		t.Fatal(err)
	}
	opened, release, err := OpenCodexRunHome(profile)
	if err != nil {
		t.Fatalf("expected OpenCodexRunHome to tighten leftover 0755 cache dir without auth.json, got %v", err)
	}
	info, statErr := os.Lstat(opened)
	if statErr != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("expected runtime dir mode 0700 after opening, got %v (err=%v)", info.Mode().Perm(), statErr)
	}
	release()

	// 2. A non-private dir that already contains plaintext auth.json must still be rejected.
	if err := os.MkdirAll(runtimeHome, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeHome, "auth.json"), []byte("exposed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(runtimeHome, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenCodexRunHome(profile); err == nil || !strings.Contains(err.Error(), "Codex runtime profile is not private") {
		t.Fatalf("expected non-private dir with existing auth.json to fail, got %v", err)
	}
	_ = os.RemoveAll(runtimeHome)

	// 3. A symlink at runtimeHome must still be rejected.
	target := t.TempDir()
	if err := os.Symlink(target, runtimeHome); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenCodexRunHome(profile); err == nil || !strings.Contains(err.Error(), "Codex runtime profile is not private") {
		t.Fatalf("expected symlink runtime dir to fail, got %v", err)
	}
}
