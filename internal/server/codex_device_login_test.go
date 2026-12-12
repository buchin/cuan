package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

func TestCodexDeviceLoginRequiresBrowserAuthorizationAndIsolatesCredentials(t *testing.T) {
	fixtureRoot := t.TempDir()
	t.Setenv("HOME", fixtureRoot)
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	t.Setenv("CODEX_HOME", "/ambient-codex")
	bin := filepath.Join(fixtureRoot, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	confirmed := filepath.Join(fixtureRoot, "browser-approved")
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"private-fixture-access","refresh_token":"private-fixture-refresh"}}`
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo 'codex-cli 0.177.3'; exit 0; fi
[ -z "$OPENAI_API_KEY" ] && [ "$CODEX_HOME" != "/ambient-codex" ] || exit 31
case "$*" in
 *'login --device-auth')
  [ "$CODEX_HOME" = "$HOME/.codex" ] || exit 34
  printf '\n  https://auth.openai.com/codex/device\n  Enter this one-time code (expires in 15 minutes)\n  \033[94mABCD-EFGHI\033[0m\n'
  while [ ! -e '` + confirmed + `' ]; do sleep 0.02; done
  umask 077
  printf '%s' '` + auth + `' > "$CODEX_HOME/auth.json"
  ;;
 *'login status')
  [ -f "$CODEX_HOME/auth.json" ] || exit 32
  echo 'Logged in using ChatGPT'
  ;;
 *) exit 33;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s, token := setupTestChatServer(t)
	t.Cleanup(s.cancelCodexDeviceJobs)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "/api/v1/agents/codex/device"
	call := func(method, path string) codexDeviceStatus {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("device login HTTP %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "private-fixture") {
			t.Fatal("Device login leaked native credentials")
		}
		var reply codexDeviceStatus
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	wait := func(id, state string) codexDeviceStatus {
		t.Helper()
		until := time.Now().Add(6 * time.Second)
		for {
			got := call(http.MethodGet, endpoint+"/"+id)
			if got.State == state {
				return got
			}
			if time.Now().After(until) || got.State == "failed" {
				t.Fatalf("Device login did not reach %s: %+v", state, got)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	login := call(http.MethodPost, endpoint)
	if reused := call(http.MethodPost, endpoint); reused.ID != login.ID {
		t.Fatal("Repeated start allocated a second login")
	}
	challenge := wait(login.ID, "awaiting_authorization")
	if challenge.UserCode != "ABCD-EFGHI" || challenge.VerificationURL != agent.CodexDeviceVerificationURL || challenge.AccountID != "" {
		t.Fatalf("Wrong authorization challenge: %+v", challenge)
	}
	if resumed := call(http.MethodGet, endpoint); resumed.ID != login.ID {
		t.Fatal("Reload did not recover pending sign-in")
	}
	if got := call(http.MethodPost, endpoint+"/"+login.ID+"/cancel"); got.State != "cancelled" || got.UserCode != "" {
		t.Fatalf("Device cancellation did not clear code: %+v", got)
	}
	login = call(http.MethodPost, endpoint)
	wait(login.ID, "awaiting_authorization")
	if err := os.WriteFile(confirmed, nil, 0600); err != nil {
		t.Fatal(err)
	}
	connected := wait(login.ID, "connected")
	if connected.UserCode != "" || connected.AccountID == "" {
		t.Fatalf("Connected reply leaked code or lost the account: %+v", connected)
	}
	ctx := context.Background()
	accounts, err := agent.ListProviderAccounts(owner.ID)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("Unexpected number of Codex accounts: %d %v", len(accounts), err)
	}
	profile, brain, release, err := agent.LeaseHealthyBrainForTask(owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if brain.ID != connected.AccountID || !brain.IsCodexSubscription() || brain.EncryptedAPIKey != "" {
		t.Fatal("Only the verified subscription should enter automatic routing")
	}
	sealed, err := os.ReadFile(filepath.Join(filepath.Dir(profile), "codex-subscription.enc"))
	if err != nil || strings.Contains(string(sealed), "private-fixture") {
		t.Fatal("Expected encrypted, account-owned Codex credentials")
	}
	runtimeHome, closeRuntime, err := agent.OpenCodexRunHome(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer closeRuntime()
	if data, err := os.ReadFile(filepath.Join(runtimeHome, "auth.json")); err != nil || string(data) != auth {
		t.Fatal("The chosen account did not restore its own CLI cache")
	}
	second, closeSecond, err := agent.OpenCodexRunHome(profile)
	if err != nil || second != runtimeHome {
		t.Fatalf("Concurrent Codex sessions could not share the refresh cache: %v", err)
	}
	closeSecond()
	if _, err := agent.VerifyProviderAccount(ctx, owner.ID, brain.ID); err != nil {
		t.Fatalf("Could not recheck the native subscription: %v", err)
	}
	rotated := strings.Replace(auth, "private-fixture-refresh", "private-fixture-rotated", 1)
	if err := os.WriteFile(filepath.Join(runtimeHome, "auth.json"), []byte(rotated), 0600); err != nil {
		t.Fatal(err)
	}
	closeRuntime()
	if _, err := os.Stat(runtimeHome); !os.IsNotExist(err) {
		t.Fatalf("At-rest plaintext cache retained after the final worker left: %v", err)
	}
	reopenedHome, closeReopened, err := agent.OpenCodexRunHome(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReopened()
	if data, err := os.ReadFile(filepath.Join(reopenedHome, "auth.json")); err != nil || string(data) != rotated {
		t.Fatal("The refreshed credentials did not survive reopening the runtime profile")
	}
	if _, err := agent.GetProviderAccount("another-owner", brain.ID); err == nil {
		t.Fatal("A second owner could resolve private subscription credentials")
	}
}
