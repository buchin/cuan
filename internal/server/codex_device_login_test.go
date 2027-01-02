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
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
)

func TestCodexDeviceReconnectRejectsHealthyOrForeignAccounts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, token := setupTestChatServer(t)
	t.Cleanup(s.cancelCodexDeviceJobs)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-access","refresh_token":"fixture-refresh"}}`
	healthy, err := agent.SaveCodexSubscription(owner.ID, []byte(auth))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := agent.SaveCodexSubscription("another-owner", []byte(auth))
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.RecordProviderAuthRequired("another-owner", foreign.ID, ""); err != nil {
		t.Fatal(err)
	}
	post := func(accountID string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/agents/codex/device", strings.NewReader(`{"account_id":"`+accountID+`"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	// Reconnect is only for an account whose sign-in actually broke; a
	// healthy credential must never be swapped out from under routing.
	if code, body := post(healthy.ID); code != http.StatusConflict {
		t.Fatalf("verified account reconnect: HTTP %d (%s), want 409", code, body)
	}
	if code, body := post(foreign.ID); code != http.StatusNotFound {
		t.Fatalf("foreign account reconnect: HTTP %d (%s), want 404", code, body)
	}
	if code, body := post("acct_00000000000000000000000000000000"); code != http.StatusNotFound {
		t.Fatalf("unknown account reconnect: HTTP %d (%s), want 404", code, body)
	}
	// None of the rejections may have launched a sign-in job.
	r := httptest.NewRequest(http.MethodGet, "/api/v1/agents/codex/device", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("rejected reconnects launched a device job: HTTP %d (%s)", w.Code, w.Body.String())
	}
}

func TestCodexDeviceLoginRequiresBrowserAuthorizationAndIsolatesCredentials(t *testing.T) {
	fixtureRoot := t.TempDir()
	t.Setenv("HOME", fixtureRoot)
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	t.Setenv("CODEX_HOME", "/ambient-codex")
	bin := filepath.Join(fixtureRoot, ".local", "bin", ".codex-0.180.0", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	// The managed CLI directory is not on the chat worker's PATH.
	t.Setenv("PATH", "/usr/bin:/bin")
	confirmed := filepath.Join(fixtureRoot, "browser-approved")
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"private-fixture-access","refresh_token":"private-fixture-refresh"}}`
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo 'codex-cli 0.180.0'; exit 0; fi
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
 *'app-server --listen stdio://')
  [ -f "$CODEX_HOME/auth.json" ] || exit 35
  while IFS= read -r request; do
    case "$request" in
      *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
      *'"method":"account/read"'*) echo '{"id":2,"result":{"account":{"type":"chatgpt"}}}';;
      *'"method":"model/list"'*) echo '{"id":3,"result":{"data":[{"model":"gpt-5","supportedReasoningEfforts":[{"reasoningEffort":"medium"}]}]}}';;
    esac
  done
  ;;
 exec*)
  [ -f "$CODEX_HOME/auth.json" ] || exit 36
  printf '%s\n' "$@" > args.txt
  case "$(/bin/cat)" in
    *CUAN_CODEX_OK*) echo 'CUAN_CODEX_OK';;
    *) echo 'Fixture response.';;
  esac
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
	settings := httptest.NewRequest(http.MethodPatch, "/api/v1/provider-accounts/"+brain.ID,
		strings.NewReader(`{"label":"Codex subscription","model_id":"gpt-5","reasoning_effort":"medium"}`))
	settings.Header.Set("Authorization", "Bearer "+token)
	saved := httptest.NewRecorder()
	s.Router().ServeHTTP(saved, settings)
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), `"reasoning_effort":"medium"`) {
		t.Fatalf("Effort settings were not saved: HTTP %d %s", saved.Code, saved.Body.String())
	}
	inboxCtx := context.WithValue(ctx, tasteMemberKey{}, owner.ID)
	inboxCtx = context.WithValue(inboxCtx, inboxProviderAccountTraceKey{}, brain.ID)
	inboxCtx = context.WithValue(inboxCtx, inboxModelKey{}, "gpt-5")
	workspace := t.TempDir()
	inbox := &Server{cfg: &config.Config{Environment: "staging"}}
	if out, failure := inbox.executeInboxCLI(inboxCtx, "Cuan", "codex", "Review the request", profile, workspace, nil); failure != "" || out != "Fixture response." {
		t.Fatalf("Selected Codex account could not handle Inbox: out=%q failure=%q", out, failure)
	}
	if args, err := os.ReadFile(filepath.Join(workspace, "args.txt")); err != nil || !strings.Contains(string(args), `model_reasoning_effort="medium"`) {
		t.Fatalf("Inbox CLI did not receive reasoning effort: %v %s", err, args)
	}
	s.cfg.InboxExecutionRole = "api"
	checkID := db.GenerateUUID()
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/provider-accounts/"+brain.ID+"/reply-check",
			strings.NewReader(`{"request_id":"`+checkID+`"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		s.Router().ServeHTTP(res, req)
		if res.Code != http.StatusAccepted {
			t.Fatalf("Reply check returned HTTP %d: %s", res.Code, res.Body.String())
		}
	}
	requests := s.projectStudioRepo.(db.InboxLifecycleRepository)
	queued, err := requests.ListInboxRequests(ctx, checkID)
	if err != nil || len(queued) != 1 {
		t.Fatalf("Reply check retry duplicated the queued request: %v %+v", err, queued)
	}
	// The API only accepted the request. Claim and execute it in the worker.
	claimed, ok, err := requests.ClaimInboxRequest(ctx, checkID, checkID)
	if err != nil || !ok || !isCodexReplyCheck(claimed) {
		t.Fatalf("Worker could not claim the account-specific check: %v %+v", err, claimed)
	}
	release()
	s.cfg.Environment = "staging"
	s.cfg.InboxExecutionRole = "worker"
	s.runInboxRequest(requests, claimed)
	state, err := requests.GetInboxRequestState(ctx, checkID, checkID)
	if err != nil || state != "completed" {
		t.Fatalf("Reply check did not complete through the worker: %q %v", state, err)
	}
	if result, err := s.projectStudioRepo.GetMessageByID(ctx, claimed.ReplyID); err != nil || !strings.Contains(result.Content, "gpt-5 · medium") {
		t.Fatalf("Expected a saved reply from the selected connection: %v %+v", err, result)
	}
	profile, brain, release, err = agent.LeaseHealthyBrainForTask(owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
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

// An unfinished sign-in aimed elsewhere (e.g. an abandoned Add-brain attempt)
// must not lock the owner out of reconnecting a broken account: starting the
// reconnect cancels the stale job and takes the slot. A pending job already
// aimed at the same account keeps resuming instead of minting a second one.
func TestCodexDeviceStartSupersedesPendingSignInForDifferentTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, token := setupTestChatServer(t)
	t.Cleanup(s.cancelCodexDeviceJobs)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-access","refresh_token":"fixture-refresh"}}`
	acct, err := agent.SaveCodexSubscription(owner.ID, []byte(auth))
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.RecordProviderAuthRequired(owner.ID, acct.ID, ""); err != nil {
		t.Fatal(err)
	}
	stale := &codexDeviceJob{
		status:             codexDeviceStatus{ID: "stale-job", State: "awaiting_authorization", ExpiresAt: time.Now().Add(15 * time.Minute)},
		cancel:             func() {},
		reconnectAccountID: acct.ID,
	}
	s.codexDeviceMu.Lock()
	s.codexDeviceJobs = map[string]*codexDeviceJob{owner.ID: stale}
	s.codexDeviceMu.Unlock()

	post := func() codexDeviceStatus {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/agents/codex/device", strings.NewReader(`{"account_id":"`+acct.ID+`"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("device start HTTP %d: %s", w.Code, w.Body.String())
		}
		var status codexDeviceStatus
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}

	// Same target: resume the pending job.
	if resumed := post(); resumed.ID != "stale-job" {
		t.Fatalf("same-target start = job %q, want resume of stale-job", resumed.ID)
	}

	// Different target: supersede instead of conflicting.
	stale.mu.Lock()
	stale.reconnectAccountID = ""
	stale.mu.Unlock()
	started := post()
	if started.ID == "stale-job" || started.AccountID != acct.ID {
		t.Fatalf("superseding start = %+v, want a fresh job for %s", started, acct.ID)
	}
	stale.mu.Lock()
	staleState := stale.status.State
	stale.mu.Unlock()
	if staleState != "cancelled" {
		t.Fatalf("superseded job state = %q, want cancelled", staleState)
	}
}
