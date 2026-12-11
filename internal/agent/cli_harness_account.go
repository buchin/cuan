package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// cliHarnessSubscriptionProviders are the subscription CLIs that can own an
// account brain in the shared pool. ProviderCommandCode is served by its own
// EnsureCommandCodeAccount with a richer login probe, so it stays out of this
// generic path.
func cliHarnessSubscriptionProviders() []string {
	return []string{
		ProviderOpenCode,
		ProviderAnthropic,
		ProviderOpenAI,
		ProviderGrok,
		ProviderXAI,
		"claude",
		"codex",
	}
}

func isCLIHarnessSubscriptionProvider(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	for _, known := range cliHarnessSubscriptionProviders() {
		if p == known {
			return true
		}
	}
	return false
}

// EnsureCLIHarnessSubscriptionAccount returns the CLI-harness subscription
// account for this owner on the given provider. Distinct credentials must mean
// distinct brains, so an existing account on the provider is reconciled rather
// than overwritten: only when the provider has no account yet does this create
// a fresh acct_<hex32> brain. The new account starts in login_required state;
// completing the CLI sign-in flips it, exactly like the CommandCode account.
//
// The caller must not hold accountProfileMu.
func EnsureCLIHarnessSubscriptionAccount(owner, provider, label, model string) (*ProviderAccount, error) {
	owner = strings.TrimSpace(owner)
	pType := strings.ToLower(strings.TrimSpace(provider))
	if owner == "" {
		return nil, ErrAccountNotFound
	}
	if pType == "" {
		pType = ProviderOpenCode
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()

	root := accountRoot()
	existing := cliHarnessAccountInRootLocked(root, owner, pType)
	if existing != nil {
		return existing, nil
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	account := &ProviderAccount{
		ID:                 "acct_" + hex.EncodeToString(nonce[:]),
		OwnerID:            owner,
		Label:              strings.TrimSpace(label),
		Provider:           pType,
		ModelID:            strings.TrimSpace(model),
		CredentialsPresent: false,
		State:              "login_required",
		CreatedAt:          now,
	}
	if account.Label == "" {
		account.Label = defaultProviderName(pType)
	}
	dir, err := accountDirectory(account.ID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0700); err != nil {
		return nil, err
	}
	_ = os.Chmod(root, 0700)
	if err := saveProviderAccount(account); err != nil {
		return nil, err
	}
	return account, nil
}

// cliHarnessAccountInRootLocked returns the owner's first CLI-harness
// subscription account on pType (not the legacy service profile).
func cliHarnessAccountInRootLocked(root, owner, pType string) *ProviderAccount {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "acct_") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, entry.Name(), "account.json"))
		if err != nil {
			continue
		}
		var stored storedProviderAccount
		if json.Unmarshal(raw, &stored) != nil || stored.Owner == "" || !strings.EqualFold(stored.Owner, owner) {
			continue
		}
		if strings.EqualFold(stored.Provider, pType) {
			account := stored.ProviderAccount
			account.OwnerID = stored.Owner
			return &account
		}
	}
	return nil
}
