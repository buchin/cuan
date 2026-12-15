package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Two API-key brains of one provider must coexist. The old code keyed the account
// on "byok_<provider>" alone, so adding a second OpenCode brain (say a free
// gateway next to a paid one) silently overwrote the first.
func TestTwoBYOKBrainsOfSameProviderCoexist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	first, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Aria Free", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Apimurah Paid", "apimurah/deepseek-v4.1-flash-1017")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatalf("second brain overwrote the first: both are %q", first.ID)
	}
	all, err := ListProviderAccounts("owner")
	if err != nil {
		t.Fatal(err)
	}
	opencode := 0
	for _, a := range all {
		if a.Provider == ProviderOpenCode {
			opencode++
		}
	}
	if opencode != 2 {
		t.Fatalf("expected 2 OpenCode brains, got %d", opencode)
	}
}

// Each brain's own key and endpoint must win, so a free and a paid gateway do not
// share whichever credential happened to be saved last.
func TestBYOKBrainsKeepTheirOwnCredential(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	free, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Aria Free", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	freeKey, _ := EncryptCredential("sk-free")
	free.EncryptedAPIKey = freeKey
	free.BaseURL = "https://free.example.com/v1"
	if err := SaveProviderAccountCredential(free); err != nil {
		t.Fatal(err)
	}
	paid, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Apimurah Paid", "apimurah/flash")
	if err != nil {
		t.Fatal(err)
	}
	paidKey, _ := EncryptCredential("sk-paid")
	paid.EncryptedAPIKey = paidKey
	paid.BaseURL = "https://paid.example.com/v1"
	if err := SaveProviderAccountCredential(paid); err != nil {
		t.Fatal(err)
	}

	reFree, _ := GetProviderAccount("owner", free.ID)
	key, base, _, _ := reFree.BYOKCredential()
	if key != "sk-free" || base != "https://free.example.com/v1" {
		t.Fatalf("free brain lost its own credential: key=%q base=%q", key, base)
	}
	rePaid, _ := GetProviderAccount("owner", paid.ID)
	key, base, _, _ = rePaid.BYOKCredential()
	if key != "sk-paid" || base != "https://paid.example.com/v1" {
		t.Fatalf("paid brain lost its own credential: key=%q base=%q", key, base)
	}
}

// The Add-brain form defaults the name to the provider's own ("OpenCode"), so
// a second gateway added with that default label derived the first brain's
// bare byok_opencode id and overwrote its key, endpoint and model: production
// lost its OpenRouter brain the moment a Dahono gateway was added under the
// same default name. A different credential/endpoint/model under a generic
// label is a new brain (byok_opencode_dahono); the first stays untouched, and
// resubmitting the identical brain resolves to itself instead of minting a
// third copy.
func TestSecondBYOKBrainWithGenericLabelDoesNotOverwriteFirst(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	first, err := EnsureBYOKProviderAccountWithCredential("owner", ProviderOpenCode, "OpenCode", "openrouter/free", "https://openrouter.ai/api/v1", "sk-openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "byok_opencode" {
		t.Fatalf("first brain must keep the historical bare id, got %q", first.ID)
	}
	key, _ := EncryptCredential("sk-openrouter")
	first.EncryptedAPIKey = key
	first.BaseURL = "https://openrouter.ai/api/v1"
	if err := SaveProviderAccountCredential(first); err != nil {
		t.Fatal(err)
	}

	second, err := EnsureBYOKProviderAccountWithCredential("owner", ProviderOpenCode, "OpenCode", "dahono/qwen4:unfiltered", "https://gateway.dahono.com/v1", "sk-dahono")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != "byok_opencode_dahono" {
		t.Fatalf("second gateway must be distinguished from the first brain, got %q", second.ID)
	}
	if second.Label != "OpenCode (dahono)" {
		t.Fatalf("distinguished brain label must say which gateway it is, got %q", second.Label)
	}
	key2, _ := EncryptCredential("sk-dahono")
	second.EncryptedAPIKey = key2
	second.BaseURL = "https://gateway.dahono.com/v1"
	if err := SaveProviderAccountCredential(second); err != nil {
		t.Fatal(err)
	}

	reFirst, _ := GetProviderAccount("owner", first.ID)
	fk, fb, fm, _ := reFirst.BYOKCredential()
	if fk != "sk-openrouter" || fb != "https://openrouter.ai/api/v1" || fm != "openrouter/free" {
		t.Fatalf("adding the second gateway overwrote the first: key=%q base=%q model=%q", fk, fb, fm)
	}

	// An identical resubmission (retry after a lost response) is the same brain.
	again, err := EnsureBYOKProviderAccountWithCredential("owner", ProviderOpenCode, "OpenCode", "dahono/qwen4:unfiltered", "https://gateway.dahono.com/v1", "sk-dahono")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != second.ID {
		t.Fatalf("identical resubmission minted a new brain: %q != %q", again.ID, second.ID)
	}

	all, err := ListProviderAccounts("owner")
	if err != nil {
		t.Fatal(err)
	}
	opencode := 0
	for _, a := range all {
		if a.Provider == ProviderOpenCode {
			opencode++
		}
	}
	if opencode != 2 {
		t.Fatalf("expected both OpenCode brains to coexist, got %d", opencode)
	}
}

// Verifying an API-key brain must ask its own endpoint. It used to run the
// Antigravity probe, so an OpenCode brain stored the message "Google login
// required" and its card asked the owner to sign in to a provider it does not
// use. A successful probe must also clear the cooldown, or the pool keeps
// refusing a brain it just proved works.
func TestVerifyBYOKBrainUsesItsOwnEndpointNotGoogle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-own" {
			t.Errorf("probe used the wrong credential: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer server.Close()

	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Aria", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	key, _ := EncryptCredential("sk-own")
	brain.EncryptedAPIKey = key
	brain.BaseURL = server.URL + "/v1"
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	if err := RecordProviderModelQuotaWithDuration("owner", brain.ID, "deepseek-flash", time.Hour); err != nil {
		t.Fatal(err)
	}

	verified, err := VerifyProviderAccount(context.Background(), "owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != "verified" {
		t.Fatalf("a reachable endpoint should verify the brain, got %q (%s)", verified.State, verified.Message)
	}
	if strings.Contains(strings.ToLower(verified.Message), "google") {
		t.Fatalf("an API-key brain must never mention Google sign-in: %q", verified.Message)
	}
	if until, ok := verified.ModelCooldowns["deepseek-flash"]; ok && until.After(time.Now()) {
		t.Fatalf("a passing probe left the brain cooled until %s", until)
	}
}

// A rejected key is a different answer from a Google login and must say so.
func TestVerifyBYOKBrainRejectedKeyAsksForKeyNotGoogle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer server.Close()

	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Rejected", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	key, _ := EncryptCredential("sk-bad")
	brain.EncryptedAPIKey = key
	brain.BaseURL = server.URL + "/v1"
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyProviderAccount(context.Background(), "owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != "login_required" {
		t.Fatalf("a rejected key should ask for a key, got %q", verified.State)
	}
	if strings.Contains(strings.ToLower(verified.Message), "google") {
		t.Fatalf("a rejected key must not be reported as a Google sign-in: %q", verified.Message)
	}
}

// Editing one brain's key or endpoint must not touch its sibling, and the old
// verdict must not survive the change: a rejected key stays "login_required"
// forever if the edit does not reset the state.
func TestUpdateBYOKCredentialEditsOneBrainOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	free, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Aria Free", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	k, _ := EncryptCredential("sk-free")
	free.EncryptedAPIKey = k
	free.BaseURL = "https://free.example.com/v1"
	if err := SaveProviderAccountCredential(free); err != nil {
		t.Fatal(err)
	}
	paid, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Paid", "apimurah/flash")
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := EncryptCredential("sk-paid")
	paid.EncryptedAPIKey = k2
	paid.BaseURL = "https://paid.example.com/v1"
	if err := SaveProviderAccountCredential(paid); err != nil {
		t.Fatal(err)
	}
	// Mark the paid brain as rejected, then fix only its key.
	paid.State = "login_required"
	if err := saveProviderAccount(paid); err != nil {
		t.Fatal(err)
	}
	newKey := "sk-paid-rotated"
	newURL := "https://paid2.example.com/v1"
	updated, err := UpdateBYOKCredential("owner", paid.ID, &newKey, &newURL)
	if err != nil {
		t.Fatal(err)
	}
	if updated.State == "login_required" {
		t.Fatal("a fixed key must not keep the old rejection")
	}
	key, base, _, _ := updated.BYOKCredential()
	if key != newKey || base != newURL {
		t.Fatalf("edit not applied: key=%q base=%q", key, base)
	}
	sibling, _ := GetProviderAccount("owner", free.ID)
	skey, sbase, _, _ := sibling.BYOKCredential()
	if skey != "sk-free" || sbase != "https://free.example.com/v1" {
		t.Fatalf("editing one brain changed its sibling: key=%q base=%q", skey, sbase)
	}
}

// Saving a model must not require resending the key, and must not erase it.
func TestUpdateBYOKCredentialNilLeavesKeyUntouched(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "Keep", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	k, _ := EncryptCredential("sk-keep")
	brain.EncryptedAPIKey = k
	brain.BaseURL = "https://keep.example.com/v1"
	if err := SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateBYOKCredential("owner", brain.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	key, base, _, _ := brain.BYOKCredential()
	if key != "sk-keep" || base != "https://keep.example.com/v1" {
		t.Fatalf("a model-only save erased the credential: key=%q base=%q", key, base)
	}
}

// An edit that changes only the endpoint must still show the brain's key in the
// drawer. Filling the mask only when the endpoint was empty left a brain that had
// just been edited looking as though it had no credential at all.
func TestEditedBYOKBrainStillShowsItsKeyMask(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// The historical layout: the key lives in the shared provider store.
	enc, err := EncryptCredential("sk-shared-9ayw")
	if err != nil {
		t.Fatal(err)
	}
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{
		ID: ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		BaseURL: "https://apimurah.com/v1", DefaultModel: "deepseek-flash", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	brain, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	// Before the edit, the hint is filled from the store.
	before, err := GetProviderAccount("owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.APIKeyMasked == "" {
		t.Fatal("a legacy brain should show the key it is actually using")
	}
	url := "https://apimurah.com/v1/"
	if _, err := UpdateBYOKCredential("owner", brain.ID, nil, &url); err != nil {
		t.Fatal(err)
	}
	after, err := GetProviderAccount("owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.EncryptedAPIKey == "" {
		t.Fatal("editing the endpoint should adopt the credential onto the account")
	}
	// The hint must also survive when only the shared store holds the key: clear
	// the account's own copy and read again, which is the legacy layout.
	after.EncryptedAPIKey = ""
	if err := saveProviderAccount(after); err != nil {
		t.Fatal(err)
	}
	reloaded, err := GetProviderAccount("owner", brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.APIKeyMasked == "" {
		t.Fatal("an edited brain with a fallback credential must still show its key hint")
	}
	key, base, _, _ := after.BYOKCredential()
	if key != "sk-shared-9ayw" || base != "https://apimurah.com/v1" {
		t.Fatalf("edit lost the credential: key=%q base=%q", key, base)
	}
}
