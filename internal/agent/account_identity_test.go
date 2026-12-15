package agent

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type identityTransport func(*http.Request) (*http.Response, error)

func (f identityTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAccountIdentityUsesOnlyPrivateProfile(t *testing.T) {
	home := t.TempDir()
	path := AntigravityCredentialsFilePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"token":{"access_token":"fixture-private","id_token":"e30.eyJlbWFpbCI6Im93bmVyQGV4YW1wbGUuY29tIn0.sig"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := extractAccountEmail(home); got != "owner@example.com" {
		t.Fatalf("nested identity missing: %q", got)
	}
	client := &http.Client{Transport: identityTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://openidconnect.googleapis.com/v1/userinfo" || r.Header.Get("Authorization") != "Bearer fixture-private" {
			t.Fatal("identity request escaped account or provider")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"email":"owner@example.com","email_verified":true}`)), Header: make(http.Header)}, nil
	})}
	if got := lookupGoogleAccountEmail(context.Background(), home, client); got != "owner@example.com" {
		t.Fatalf("missing verified email: %q", got)
	}
	if got := lookupGoogleAccountEmail(context.Background(), t.TempDir(), client); got != "" {
		t.Fatal("missing profile inherited identity")
	}
}
func TestAccountIdentityDoesNotFollowRedirectOrTrustUnverifiedEmail(t *testing.T) {
	home := t.TempDir()
	path := AntigravityCredentialsFilePath(home)
	os.MkdirAll(filepath.Dir(path), 0700)
	os.WriteFile(path, []byte(`{"access_token":"fixture"}`), 0600)
	for _, status := range []int{302, 200} {
		calls := 0
		client := &http.Client{Transport: identityTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"email":"unverified@example.com","email_verified":false}`)), Header: http.Header{"Location": []string{"https://example.com/"}}, Request: r}, nil
		})}
		if got := lookupGoogleAccountEmail(context.Background(), home, client); got != "" || calls != 1 {
			t.Fatal("redirect or unverified identity accepted")
		}
	}
}
func TestAccountDisconnectChecksOwnerAndActiveExecution(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, err := CreateProviderAccount("owner-a", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteProviderAccount("owner-b", a.ID, false); err == nil {
		t.Fatal("another owner deleted account")
	}
	release, err := TryLeaseProviderAccount("owner-a", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteProviderAccount("owner-a", a.ID, false); err == nil {
		t.Fatal("active account deleted")
	}
	release()
	if err := DeleteProviderAccount("owner-a", a.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := GetProviderAccount("owner-a", a.ID); err == nil {
		t.Fatal("account retained after disconnect")
	}
}

func TestUserAccountListDoesNotExposeInstallationLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := AntigravityCredentialsFilePath(ConfigHome())
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"token":{"access_token":"fixture-installation-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	accounts, err := ListProviderAccounts("owner-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 0 {
		t.Fatal("installation login appeared as user-connected AI account")
	}
}

func TestCodexSubscriptionAccountIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VAULT_MASTER_KEY", "fixture-vault")
	for _, tc := range []struct {
		name, claims, accountID, wantEmail, wantID string
	}{
		{"email", `{"email":"codex@example.test"}`, "workspace-a", "codex@example.test", "workspace-a"},
		{"profile", `{"https://api.openai.com/profile":{"email":"profile@example.test"}}`, "", "profile@example.test", ""},
		{"user ID", `{"https://api.openai.com/auth":{"chatgpt_user_id":"user-fixture"}}`, "", "", "user-fixture"},
		{"invalid token", "", "workspace-b", "", "workspace-b"},
		{"no identity", `{}`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := "invalid"
			if tc.claims != "" {
				token = "e30." + base64.RawURLEncoding.EncodeToString([]byte(tc.claims)) + ".fixture"
			}
			raw := fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-access","refresh_token":"fixture-refresh","id_token":%q,"account_id":%q}}`, token, tc.accountID)
			account, err := SaveCodexSubscription("owner-a", []byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if account.Email != tc.wantEmail || account.AccountIdentifier != tc.wantID {
				t.Fatalf("new connection returned %q, %q", account.Email, account.AccountIdentifier)
			}
			account.Email, account.AccountIdentifier = "", ""
			if err := saveProviderAccount(account); err != nil {
				t.Fatal(err)
			}
			got, err := GetProviderAccount("owner-a", account.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Email != tc.wantEmail || got.AccountIdentifier != tc.wantID || !got.CredentialsPresent {
				t.Fatalf("existing connection returned %q, %q (connected: %v)", got.Email, got.AccountIdentifier, got.CredentialsPresent)
			}
			if _, err := GetProviderAccount("owner-b", account.ID); err != ErrAccountNotFound {
				t.Fatalf("another owner gained access: %v", err)
			}
		})
	}
}
