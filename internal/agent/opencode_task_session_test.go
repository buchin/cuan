package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureOpenCodeTaskSessionPluginInstallsAndUpdatesOwnedFile(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeTaskSessionPlugin(home); err != nil {
		t.Fatal(err)
	}
	pluginPath := filepath.Join(home, ".config", "opencode", "plugins", "cuan-task-session", "index.ts")
	info, err := os.Stat(pluginPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("plugin permissions = %o, want 600", info.Mode().Perm())
	}
	contents, err := os.ReadFile(pluginPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"session.created", "data.location?.directory", "CUAN_OPENCODE_ACCOUNT_ID", "randomUUID()", "open(temporaryFile, \"wx\""} {
		if !strings.Contains(string(contents), required) {
			t.Fatalf("managed plugin is missing %q", required)
		}
	}
	if err := EnsureOpenCodeTaskSessionPlugin(home); err != nil {
		t.Fatalf("idempotent install failed: %v", err)
	}
}

func TestEnsureOpenCodeTaskSessionPluginDoesNotReplaceUnownedOrSymlinkedFiles(t *testing.T) {
	t.Run("unowned file", func(t *testing.T) {
		home := t.TempDir()
		pluginDir := filepath.Join(home, ".config", "opencode", "plugins", "cuan-task-session")
		if err := os.MkdirAll(pluginDir, 0700); err != nil {
			t.Fatal(err)
		}
		pluginPath := filepath.Join(pluginDir, "index.ts")
		if err := os.WriteFile(pluginPath, []byte("export default {}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := EnsureOpenCodeTaskSessionPlugin(home); err == nil {
			t.Fatal("unowned plugin file was overwritten")
		}
		contents, err := os.ReadFile(pluginPath)
		if err != nil || string(contents) != "export default {}\n" {
			t.Fatalf("unowned plugin contents changed: %q (%v)", contents, err)
		}
	})

	t.Run("symlinked file", func(t *testing.T) {
		home := t.TempDir()
		pluginDir := filepath.Join(home, ".config", "opencode", "plugins", "cuan-task-session")
		if err := os.MkdirAll(pluginDir, 0700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "target.ts")
		if err := os.WriteFile(target, []byte("keep me"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(pluginDir, "index.ts")); err != nil {
			t.Fatal(err)
		}
		if err := EnsureOpenCodeTaskSessionPlugin(home); err == nil {
			t.Fatal("symlinked plugin file was accepted")
		}
		contents, err := os.ReadFile(target)
		if err != nil || string(contents) != "keep me" {
			t.Fatalf("symlink target changed: %q (%v)", contents, err)
		}
	})
}
