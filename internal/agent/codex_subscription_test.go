package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodexMCPServerArgsCanIsolateOwnerInboxServerName(t *testing.T) {
	args := CodexMCPServerArgs("cuan-owner-inbox", "/opt/cuan/bin/cuan", []string{"mcp", "--inbox-chat", "/tmp/session.json"}, nil)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"mcp_servers.cuan-owner-inbox.command=",
		"mcp_servers.cuan-owner-inbox.args=",
		"mcp_servers.cuan-owner-inbox.env_vars=",
		`mcp_servers.cuan-owner-inbox.default_tools_approval_mode="approve"`,
		"--inbox-chat",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing named Inbox MCP override %q in %v", want, args)
		}
	}
	if strings.Contains(joined, "mcp_servers.cuan-inspect.") {
		t.Fatalf("Inbox MCP override must not collide with cuan-inspect: %v", args)
	}
}

func TestReplaceCodexSubscriptionRefreshesExpiredAccountInPlace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldAuth := `{"auth_mode":"chatgpt","tokens":{"access_token":"old-access","refresh_token":"old-refresh"}}`
	account, err := SaveCodexSubscription("owner", []byte(oldAuth))
	if err != nil {
		t.Fatal(err)
	}
	// The production shape: the sign-in was revoked mid-run, leaving a stale
	// capacity retry from an earlier quota window on the same account.
	if err := RecordProviderAuthRequired("owner", account.ID, "ChatGPT sign-in expired or was revoked. Sign in again."); err != nil {
		t.Fatal(err)
	}
	stale, err := GetProviderAccount("owner", account.ID)
	if err != nil {
		t.Fatal(err)
	}
	retry := time.Now().Add(72 * time.Hour).UTC()
	stale.ModelID = "gpt-6.2-sol"
	stale.QuotaRetryAt = &retry
	stale.ModelCooldowns = map[string]time.Time{"": retry}
	if err := saveProviderAccount(stale); err != nil {
		t.Fatal(err)
	}

	newAuth := `{"auth_mode":"chatgpt","tokens":{"access_token":"new-access","refresh_token":"new-refresh"}}`
	replaced, err := ReplaceCodexSubscription("owner", account.ID, []byte(newAuth))
	if err != nil {
		t.Fatal(err)
	}
	if replaced.ID != account.ID {
		t.Fatalf("reconnect minted a new account %s instead of refreshing %s", replaced.ID, account.ID)
	}
	if replaced.State != "verified" || !replaced.CredentialsPresent || replaced.VerifiedAt == nil {
		t.Fatalf("reconnected account is not ready: %+v", replaced)
	}
	if replaced.QuotaRetryAt != nil || len(replaced.ModelCooldowns) != 0 {
		t.Fatalf("stale quota state survived reconnect: retry=%v cooldowns=%v", replaced.QuotaRetryAt, replaced.ModelCooldowns)
	}
	if replaced.ModelID != "gpt-6.2-sol" {
		t.Fatalf("reconnect dropped the brain's model setting: %q", replaced.ModelID)
	}
	dir, err := accountDirectory(account.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := openSavedCodexSubscription(dir)
	if err != nil || !strings.Contains(string(raw), "new-refresh") || strings.Contains(string(raw), "old-refresh") {
		t.Fatalf("saved credential was not replaced: %v", err)
	}
	// A healthy account keeps the protection: reconnect is not a way to swap
	// signs-ins, and another owner must never reach the credential at all.
	if _, err := ReplaceCodexSubscription("owner", account.ID, []byte(newAuth)); err == nil {
		t.Fatal("reconnect accepted a still-verified account")
	}
	if _, err := ReplaceCodexSubscription("another-owner", account.ID, []byte(newAuth)); err == nil {
		t.Fatal("reconnect accepted another owner's account")
	}
}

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

func TestReplaceCodexSubscriptionPreservesActiveRuntimeHelpers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldAuth := `{"auth_mode":"chatgpt","tokens":{"access_token":"old-access","refresh_token":"old-refresh"}}`
	account, err := SaveCodexSubscription("owner", []byte(oldAuth))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := ProviderAccountHome("owner", account.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtimeHome, release, err := OpenCodexRunHome(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		release()
		_ = os.RemoveAll(runtimeHome)
	})

	// Simulate an active Codex process's arg0 helper binary inside CODEX_HOME.
	helperDir := filepath.Join(runtimeHome, "tmp", "arg0", "codex-arg0-active")
	helperPath := filepath.Join(helperDir, "codex-linux-sandbox")
	if err := os.MkdirAll(helperDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperPath, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}

	if err := RecordProviderAuthRequired("owner", account.ID, "ChatGPT sign-in expired or was revoked. Sign in again."); err != nil {
		t.Fatal(err)
	}
	newAuth := `{"auth_mode":"chatgpt","tokens":{"access_token":"new-access","refresh_token":"new-refresh"}}`
	if _, err := ReplaceCodexSubscription("owner", account.ID, []byte(newAuth)); err != nil {
		t.Fatal(err)
	}

	// Active helper binary must survive reconnect so live exec_command never hits ENOENT.
	if _, err := os.Stat(helperPath); err != nil {
		t.Fatalf("active Codex arg0 helper was deleted during reconnect: %v", err)
	}
	// auth.json inside the active runtime home must be atomically updated to the new token.
	gotAuth, err := os.ReadFile(filepath.Join(runtimeHome, "auth.json"))
	if err != nil {
		t.Fatalf("failed to read refreshed auth.json: %v", err)
	}
	if !strings.Contains(string(gotAuth), "new-refresh") || strings.Contains(string(gotAuth), "old-refresh") {
		t.Fatalf("active runtime auth.json was not updated in place: %s", string(gotAuth))
	}
	// After the last lease is released, the runtime home must be removed cleanly.
	release()
	if _, err := os.Stat(runtimeHome); !os.IsNotExist(err) {
		t.Fatalf("expected runtime home to be removed after final release, stat err=%v", err)
	}
}
