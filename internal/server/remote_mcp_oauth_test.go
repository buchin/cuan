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
