package agent

import (
	"testing"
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
