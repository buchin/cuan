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
  used=25
elif /usr/bin/grep -q 'account-beta' "$CODEX_HOME/auth.json"; then
  model=fixture/beta-coding
  used=100
else
  exit 2
fi
while IFS= read -r message; do
  case "$message" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
    *'"method":"initialized"'*) ;;
    *'"method":"account/read"'*) echo '{"id":2,"result":{"account":{"type":"chatgpt","email":"private-fixture@example.com"}}}';;
    *'"method":"account/rateLimits/read"'*)
      printf '{"id":3,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":%s,"windowDurationMins":10080,"resetsAt":1893456000},"secondary":null},"rateLimitsByLimitId":{"codex-other":{"limitName":"Other Codex limit","primary":{"usedPercent":0,"windowDurationMins":300},"secondary":{}}}}}\n' "$used";;
    *'"method":"model/list"'*'"cursor":"second"'*)
      printf '{"id":4,"result":{"data":[{"model":"%s","displayName":"Account model","inputModalities":["text","image"],"isDefault":true,"defaultReasoningEffort":"medium","supportedReasoningEfforts":[{"reasoningEffort":"medium"},{"reasoningEffort":"high"}]}],"nextCursor":null}}\n' "$model"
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
		usage := FetchCodexSubscriptionUsage(context.Background(), "owner", account)
		expectedRemaining := map[string]float64{"alpha": 75, "beta": 0}[name]
		if !usage.Available || len(usage.Models) != 0 || len(usage.Windows) != 2 ||
			usage.Windows[0].DurationMinutes != 10080 || usage.Windows[0].Remaining != expectedRemaining ||
			usage.Windows[0].ResetAt == nil || usage.Windows[0].ResetAt.Unix() != 1893456000 ||
			usage.Windows[1].Remaining != 100 {
			t.Fatalf("unexpected subscription usage: %+v", usage)
		}
		if other := FetchCodexSubscriptionUsage(context.Background(), "other", account); other.Available {
			t.Fatal("A different user read this account's usage")
		}
		if models[0].DefaultReasoningEffort != "medium" || len(models[0].SupportedReasoningEfforts) != 2 {
			t.Fatalf("Codex reasoning catalog lost its options: %+v", models[0])
		}
		modelID := models[0].ID
		fixed := "high"
		saved, err := UpdateProviderAccountModelSettings(context.Background(), "owner", account.ID, account.Label, modelID, &fixed)
		if err != nil || saved.CodexReasoningEffort(modelID) != "high" || saved.CodexReasoningEffort("fixture/fallback") != "" {
			t.Fatalf("Could not save model-scoped effort: %+v %v", saved, err)
		}
		invalid := "low"
		if _, err := UpdateProviderAccountModelSettings(context.Background(), "owner", account.ID, account.Label, modelID, &invalid); err == nil {
			t.Fatal("Accepted effort missing from the account catalog")
		}
		saved, err = UpdateProviderAccountSettings("owner", account.ID, account.Label, modelID)
		if err != nil || saved.ReasoningEffort != fixed {
			t.Fatal("A settings update without effort erased the saved preference")
		}
		saved, err = UpdateProviderAccountSettings("owner", account.ID, account.Label, "")
		if err != nil || saved.ReasoningEffort != "" {
			t.Fatal("Changing the model to Auto retained the old effort")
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

func TestCodexRevokedRefreshTokenReconcilesToLoginRequired(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", "/usr/bin:/bin")
	bin := filepath.Join(root, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	modeFile := filepath.Join(root, "mode")
	script := `#!/bin/sh
case "$*" in
  *'login status')
    echo 'Logged in using ChatGPT'
    ;;
  *'app-server --listen stdio://')
    mode="$(/bin/cat '` + modeFile + `')"
    while IFS= read -r message; do
      case "$message" in
        *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
        *'"method":"initialized"'*) ;;
        *'"method":"account/read"'*)
          if [ "$mode" = "revoked" ]; then
            echo '{"id":2,"error":{"code":-32603,"message":"account/read failed: Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again."}}'
          elif [ "$mode" = "transient" ]; then
            echo '{"id":2,"error":{"code":-32000,"message":"temporary server error"}}'
          else
            echo '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
          fi
          ;;
      esac
    done
    ;;
  *) exit 3;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	auth := `{"auth_mode":"chatgpt","tokens":{"access_token":"account-revoked","refresh_token":"fixture-refresh"}}`
	account, err := SaveCodexSubscription("owner", []byte(auth))
	if err != nil {
		t.Fatal(err)
	}

	// Transient RPC failure keeps the verified state intact.
	if err := os.WriteFile(modeFile, []byte("transient"), 0600); err != nil {
		t.Fatal(err)
	}
	usage := FetchCodexSubscriptionUsage(context.Background(), "owner", account)
	if usage.Available {
		t.Fatalf("expected unavailable usage on transient error, got %+v", usage)
	}
	got, err := GetProviderAccount("owner", account.ID)
	if err != nil || got.State != "verified" {
		t.Fatalf("transient error altered state: got=%+v err=%v", got, err)
	}

	// Revoked refresh token transitions state to login_required on usage read.
	if err := os.WriteFile(modeFile, []byte("revoked"), 0600); err != nil {
		t.Fatal(err)
	}
	usage = FetchCodexSubscriptionUsage(context.Background(), "owner", account)
	if usage.Available || usage.Message != codexAuthRevokedMessage {
		t.Fatalf("expected revoked message, got %+v", usage)
	}
	got, err = GetProviderAccount("owner", account.ID)
	if err != nil || got.State != "login_required" || got.VerifiedAt != nil {
		t.Fatalf("revoked token did not reconcile to login_required: got=%+v err=%v", got, err)
	}

	// Re-verifying a revoked Codex token must fail instead of reading local
	// `codex login status` and marking the account verified again.
	if _, err := VerifyProviderAccount(context.Background(), "owner", account.ID); err == nil || err.Error() != codexAuthRevokedMessage {
		t.Fatalf("VerifyProviderAccount did not reject revoked token: err=%v", err)
	}
	got, err = GetProviderAccount("owner", account.ID)
	if err != nil || got.State != "login_required" {
		t.Fatalf("VerifyProviderAccount flipped revoked token back from login_required: got=%+v err=%v", got, err)
	}
}
