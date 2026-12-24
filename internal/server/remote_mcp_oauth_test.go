package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRemoteMCPOAuthPublicBaseURL(t *testing.T) {
	for _, test := range []struct {
		url  string
		want string
	}{
		{url: "https://cuan.example.test", want: "https://cuan.example.test"},
		{url: "https://cuan.example.test/", want: "https://cuan.example.test"},
		{url: "http://localhost:8080", want: "http://localhost:8080"},
		{url: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080"},
		{url: "http://cuan.example.test", want: ""},
		{url: "https://cuan.example.test/path", want: ""},
		{url: "https://user@cuan.example.test", want: ""},
	} {
		if got := remoteMCPOAuthPublicBaseURL(test.url); got != test.want {
			t.Errorf("remoteMCPOAuthPublicBaseURL(%q) = %q, want %q", test.url, got, test.want)
		}
	}
}

func TestRemoteMCPOAuthClientMetadataUsesInstallationURL(t *testing.T) {
	t.Setenv("CUAN_PUBLIC_APP_URL", "https://self-host.example.test")
	s := setupTestServerForAppsSkills(t)
	req := httptest.NewRequest(http.MethodGet, remoteMCPOAuthMetadataPath, nil)
	res := httptest.NewRecorder()
	s.router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("metadata status = %d, body=%s", res.Code, res.Body.String())
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		RedirectURIs []string `json:"redirect_uris"`
		GrantTypes   []string `json:"grant_types"`
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	wantID := "https://self-host.example.test" + remoteMCPOAuthMetadataPath
	wantCallback := "https://self-host.example.test" + remoteMCPOAuthCallbackPath
	if doc.ClientID != wantID || len(doc.RedirectURIs) != 1 || doc.RedirectURIs[0] != wantCallback {
		t.Fatalf("metadata is not bound to installation URL: %+v", doc)
	}
	if len(doc.GrantTypes) != 2 || doc.GrantTypes[0] != "authorization_code" || doc.GrantTypes[1] != "refresh_token" {
		t.Fatalf("metadata grant types = %v", doc.GrantTypes)
	}
}

func TestRemoteMCPPreregisteredOAuthClientConfig(t *testing.T) {
	env := map[string]string{}
	if client := remoteMCPPreregisteredOAuthClient(env); client != nil {
		t.Fatalf("unconfigured connector selected a pre-registered client: %+v", client)
	}
	dynamicRegistrationEnv := map[string]string{
		remoteMCPOAuthClientIDEnv:     "dynamically-registered-client",
		remoteMCPOAuthClientSecretEnv: "dynamically-registered-secret",
		"MCP_OAUTH_REFRESH_TOKEN":     "dynamically-issued-refresh-token",
	}
	if client := remoteMCPPreregisteredOAuthClient(dynamicRegistrationEnv); client != nil {
		t.Fatalf("saved dynamic registration was mistaken for an owner-configured client: %+v", client)
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, " client-fixture ", "client-secret-fixture", false); err != nil {
		t.Fatal(err)
	}
	client := remoteMCPPreregisteredOAuthClient(env)
	if client == nil || client.ClientID != "client-fixture" || client.ClientSecretAuth == nil || client.ClientSecretAuth.ClientSecret != "client-secret-fixture" {
		t.Fatalf("pre-registered confidential client was not preserved: %+v", client)
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, "client-fixture", "", false); err != nil {
		t.Fatal(err)
	}
	client = remoteMCPPreregisteredOAuthClient(env)
	if client == nil || client.ClientSecretAuth == nil || client.ClientSecretAuth.ClientSecret != "client-secret-fixture" {
		t.Fatalf("blank reconnect fields did not preserve the saved secret: %+v", client)
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, "public-client-fixture", "", false); err != nil {
		t.Fatal(err)
	}
	client = remoteMCPPreregisteredOAuthClient(env)
	if client == nil || client.ClientID != "public-client-fixture" || client.ClientSecretAuth != nil {
		t.Fatalf("replacing with a public pre-registered client retained the old secret: %+v", client)
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, "", "secret-without-client", false); err == nil {
		t.Fatal("a client secret without a client ID was accepted")
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, "", "", true); err != nil {
		t.Fatal(err)
	}
	if client := remoteMCPPreregisteredOAuthClient(env); client != nil {
		t.Fatalf("cleared OAuth client was still selected: %+v", client)
	}
	if env[remoteMCPOAuthClientIDEnv] != "" || env[remoteMCPOAuthClientSecretEnv] != "" || env[remoteMCPOAuthClientModeEnv] != "" {
		t.Fatalf("clear left OAuth client credentials in the environment: %#v", env)
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(env, "", "secret", true); err == nil {
		t.Fatal("clearing and replacing OAuth credentials in one request was accepted")
	}
}

func TestRemoteMCPOAuthCallbackBindsFlowCookieAndStatePayload(t *testing.T) {
	s := setupTestServerForAppsSkills(t)
	flowCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	flowID := strings.Repeat("a", 64)
	flow := &remoteMCPOAuthFlow{
		id: flowID, ownerID: "owner", expires: time.Now().Add(time.Minute), ctx: flowCtx, cancel: cancel,
		codeResult: make(chan remoteMCPOAuthCodeResult, 1), done: make(chan struct{}), status: "authorizing",
	}
	s.remoteMCPOAuthMu.Lock()
	s.remoteMCPOAuthFlows = map[string]*remoteMCPOAuthFlow{flowID: flow}
	s.remoteMCPOAuthMu.Unlock()
	query := url.Values{"code": {"code-fixture"}, "state": {"state-fixture"}, "iss": {"https://issuer.example.test"}}
	req := httptest.NewRequest(http.MethodGet, remoteMCPOAuthCallbackPath+"?"+query.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: remoteMCPOAuthCookie, Value: flowID})
	res := httptest.NewRecorder()
	s.router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("callback status = %d, body=%s", res.Code, res.Body.String())
	}
	select {
	case got := <-flow.codeResult:
		if got.code != "code-fixture" || got.state != "state-fixture" || got.iss != "https://issuer.example.test" || got.err != nil {
			t.Fatalf("callback delivered wrong authorization result: %+v", got)
		}
	default:
		t.Fatal("callback did not deliver the authorization result")
	}
	if !flow.callbackReceived {
		t.Fatal("callback was not marked as consumed")
	}
	duplicate := httptest.NewRecorder()
	s.router.ServeHTTP(duplicate, req)
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate callback status = %d, want conflict", duplicate.Code)
	}
}
