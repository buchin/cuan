package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
)

func TestInboxCodexUsesRoutedModelAndReadOnlyExec(t *testing.T) {
	bin, home, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("CODEX_HOME", "/other-account")
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	cli := `#!/bin/sh
[ "$1" = exec ] && [ -d "$CODEX_HOME" ] &&
[ "$CODEX_HOME" = "$HOME/.codex" ] && [ -z "$OPENAI_API_KEY" ] || exit 1
printf '%s\n' "$@" > args.txt
/bin/cat > prompt.txt
printf '%s\n' 'Saved evidence reviewed.'
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}

	s := &Server{cfg: &config.Config{Environment: "staging"}}
	ctx := context.WithValue(context.Background(), inboxModelKey{}, "selected-model")
	out, failure := s.executeInboxCLI(ctx, "Cuan", "openai", "Verify the saved evidence.", home, workspace, nil)
	if out != "Saved evidence reviewed." || failure != "" {
		t.Fatalf("unexpected Codex reply %q, failure %q", out, failure)
	}
	args, err := os.ReadFile(filepath.Join(workspace, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--sandbox\nread-only", "--ephemeral", "--model\nselected-model", "\n-\n"} {
		if !strings.Contains(string(args), flag) {
			t.Errorf("missing %q from CLI arguments: %s", flag, args)
		}
	}
	prompt, err := os.ReadFile(filepath.Join(workspace, "prompt.txt"))
	if err != nil || !strings.Contains(string(prompt), "Verify the saved evidence.") {
		t.Fatalf("the saved request must reach stdin: %v", err)
	}
}

func TestCodexConnectMakesOnlyVerifiedCredentialsRoutable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "/other-account")
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	cli := `#!/bin/sh
if [ "$1" = --version ]; then echo 'codex-cli 0.180.0'; exit 0; fi
[ "$1" = exec ] && [ "$CODEX_HOME" = "$HOME/.codex" ] || exit 5
if [ "$OPENAI_API_KEY" != 'fixture-codex-key' ]; then
  echo '401 Unauthorized fixture rejected key' >&2
  exit 1
fi
while [ "$#" -gt 0 ]; do
  if [ "$1" = --output-last-message ]; then
    printf 'READY' > "$2"
  fi
  shift
done
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	s, token := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	connect := func(key string) *httptest.ResponseRecorder {
		payload := fmt.Sprintf(`{"provider":"codex","name":"Codex","handle":"@codex","auth_type":"byok","custom_api_key":%q}`, key)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/connect-cli", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}
	if w := connect("fixture-invalid-key"); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "fixture") {
		t.Fatalf("rejected credential returned HTTP %d: %s", w.Code, w.Body.String())
	}
	if accounts, err := agent.ListProviderAccounts(owner.ID); err != nil || len(accounts) != 0 {
		t.Fatalf("rejected Codex credential entered the pool: %d accounts, %v", len(accounts), err)
	}
	if w := connect("fixture-codex-key"); w.Code != http.StatusCreated {
		t.Fatalf("verified credential returned HTTP %d: %s", w.Code, w.Body.String())
	}
	accounts, err := agent.ListProviderAccounts(owner.ID)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("expected one connected Codex account, got %d, %v", len(accounts), err)
	}
	allowMeteredBrainForTest(t, owner.ID, accounts[0].ID)
	_, account, release, err := agent.LeaseHealthyBrainForTask(owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if account.Provider != agent.HarnessCodex || account.ExecutionModelID() != "" {
		t.Fatalf("unexpected automatic task route %s %q", account.Provider, account.ExecutionModelID())
	}
}
