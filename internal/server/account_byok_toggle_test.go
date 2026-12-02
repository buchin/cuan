package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// Enabling backup on an API-key brain used to fail with 409 while disabling
// succeeded, so the checkbox could only ever be turned off. The handler demanded
// an agent binding that API-key brains never have.
func TestBYOKBrainBackupToggleWorksThroughOwnerAPI(t *testing.T) {
	s, token, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := agent.EncryptCredential("sk-toggle")
	if err != nil {
		t.Fatal(err)
	}
	brain.EncryptedAPIKey = enc
	if err := agent.SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	patch := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PATCH", "/api/v1/provider-accounts/"+brain.ID+"/failover", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}
	for _, value := range []string{"false", "true", "false", "true"} {
		w := patch(`{"enabled":` + value + `}`)
		if w.Code != 200 {
			t.Fatalf("enabled=%s rejected: %d %s", value, w.Code, w.Body.String())
		}
		var result struct {
			Account agent.ProviderAccount `json:"account"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Account.AllowFailover != (value == "true") {
			t.Fatalf("enabled=%s stored as %v", value, result.Account.AllowFailover)
		}
	}
}
