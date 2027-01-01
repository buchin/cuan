package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/server/accountapi"
)

// The account DTO now carries the encrypted key on disk; it must never reach a
// client. Only the masked hint may travel.
func TestAccountResponseNeverLeaksEncryptedKey(t *testing.T) {
	enc, err := agent.EncryptCredential("sk-super-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	a := &agent.ProviderAccount{
		ID: "byok_opencode", Provider: "opencode", Label: "OpenCode",
		OwnerID: "owner", EncryptedAPIKey: enc,
		APIKeyMasked: "sk-...alue", BaseURL: "https://example.com/v1",
	}
	raw, err := json.Marshal(map[string]any{"account": accountapi.SanitizeAccount(a)})
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(body, enc) || strings.Contains(body, "encrypted_api_key") {
		t.Fatalf("encrypted key leaked into the account response: %s", body)
	}
	if strings.Contains(body, "sk-super-secret-value") {
		t.Fatalf("plaintext key leaked: %s", body)
	}
	if !strings.Contains(body, "sk-...alue") {
		t.Fatalf("the masked hint must still be present: %s", body)
	}
	if !strings.Contains(body, "https://example.com/v1") {
		t.Fatalf("the endpoint must be visible so it can be edited: %s", body)
	}
}
