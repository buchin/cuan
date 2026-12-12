package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexSubscriptionCatalogUsesTheSelectedAccount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("OPENAI_API_KEY", "ambient-key")
	bin := filepath.Join(root, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
[ -z "$OPENAI_API_KEY" ] && [ "$*" = '-c cli_auth_credentials_store="file" app-server --listen stdio://' ] || exit 1
if /usr/bin/grep -q 'account-alpha' "$CODEX_HOME/auth.json"; then
  model=fixture/alpha-coding
elif /usr/bin/grep -q 'account-beta' "$CODEX_HOME/auth.json"; then
  model=fixture/beta-coding
else
  exit 2
fi
while IFS= read -r message; do
  case "$message" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"account/read"'*) echo '{"id":2,"result":{"account":{"type":"chatgpt","email":"private-fixture@example.com"}}}';;
    *'"method":"model/list"'*'"cursor":"second"'*)
      printf '{"id":4,"result":{"data":[{"model":"%s","displayName":"Account model","inputModalities":["text","image"],"isDefault":true}],"nextCursor":null}}\n' "$model"
      ;;
    *'"method":"model/list"'*'"includeHidden":false'*)
      echo '{"method":"account/updated","params":{}}'
      echo '{"id":3,"result":{"data":[{"id":"fixture/hidden","hidden":true}],"nextCursor":"second"}}'
      ;;
    *) exit 3;;
  esac
done
`
	// JSON object keys are sorted on the wire.
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		auth := fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"access_token":"account-%s","refresh_token":"fixture-refresh"}}`, name)
		account, err := SaveCodexSubscription("owner", []byte(auth))
		if err != nil {
			t.Fatal(err)
		}
		models, err := ProviderAccountModels(context.Background(), "owner", account.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(models) != 1 || models[0].ID != "fixture/"+name+"-coding" || models[0].DisplayName != "Account model" || !models[0].IsDefault || !models[0].SupportsVision {
			t.Fatalf("unexpected Codex catalog: %+v", models)
		}
		if _, err := ProviderAccountModels(context.Background(), "other", account.ID); err == nil {
			t.Fatal("A different user read this account's models")
		}
	}
}

func TestCodexAPIKeyModelsUseTheSelectedEndpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer account-fixture-key" {
			http.Error(w, "unexpected endpoint or credential", http.StatusUnauthorized)
			return
		}
		fmt.Fprintln(w, `{"data":[{"id":"fixture/coding-v2"}]}`)
	}))
	defer api.Close()
	account, err := EnsureBYOKProviderAccountWithCredential("owner", HarnessCodex, "Codex fixture", "", api.URL+"/v1", "account-fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	account.EncryptedAPIKey, err = EncryptCredential("account-fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	account.BaseURL = api.URL + "/v1"
	if err := SaveProviderAccountCredential(account); err != nil {
		t.Fatal(err)
	}
	models, err := ProviderAccountModels(context.Background(), "owner", account.ID)
	if err != nil || len(models) != 1 || models[0].ID != "fixture/coding-v2" {
		t.Fatalf("unexpected endpoint catalog: %+v, %v", models, err)
	}
}
