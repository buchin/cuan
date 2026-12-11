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
// account for this owner on the given provider. A subscription's identity is
// its label and model: each distinct label/model pair is a distinct brain with
// its own acct_ account and private HOME, so a second subscription on the same
// provider can never reuse — and thereby overwrite or share the sign-in of —
// the first brain. An identical retry (same label and model) reconciles to the
// existing account instead of minting a duplicate. A generic label (the
// provider's own name, which is what the Add form defaults to) matches only a
// brain recorded under a generic label with the same model. The new account
// starts in login_required state; completing the CLI sign-in flips it, exactly
// like the CommandCode account.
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
	existing := cliHarnessSubscriptionAccountLocked(root, owner, pType, label, model)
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
	// A generic label is only the provider's own name. Once the provider owns
	// any subscription brain, a new generic-label brain must be distinguished
	// by its model so the pool never shows two brains under one name — the
	// subscription analogue of the BYOK discriminator slug. (A generic label
	// never adopts a specific-label brain in the lookup above, so this only
	// fires for genuinely new brains, and an identical retry reconciles via
	// the distinguished label above.)
	if byokLabelIsGeneric(pType, account.Label) && strings.TrimSpace(model) != "" {
		if entries, rErr := os.ReadDir(root); rErr == nil {
			hasSibling := false
			for _, entry := range entries {
				if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "acct_") {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(root, entry.Name(), "account.json"))
				if readErr != nil {
					continue
				}
				var stored storedProviderAccount
				if json.Unmarshal(raw, &stored) != nil || stored.Owner == "" || !strings.EqualFold(stored.Owner, owner) || !strings.EqualFold(stored.Provider, pType) {
					continue
				}
				hasSibling = true
				break
			}
			if hasSibling {
				if slug := slugifyLabel(model); slug != "" {
					account.Label = defaultProviderName(pType) + " (" + slug + ")"
				}
			}
		}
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

// cliHarnessSubscriptionAccountLocked returns the owner's CLI-harness
// subscription account on pType that this label/model call identifies (not the
// legacy service profile, and never a BYOK-prefixed account). A brain recorded
// under a specific label is matched only by that same label; a generic label
// matches a brain recorded under a generic label, or the brain this same call
// previously distinguished by its model (a generic label becomes
// "Claude (claude-opus)" on creation, so an identical retry must still
// reconcile to it). The model must match whenever both sides name one; the
// plain generic brain wins over a distinguished one when both could match.
func cliHarnessSubscriptionAccountLocked(root, owner, pType, label, model string) *ProviderAccount {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	wantSlug := slugifyLabel(label)
	wantGeneric := byokLabelIsGeneric(pType, label)
	wantModel := strings.TrimSpace(model)
	modelSlug := slugifyLabel(wantModel)
	var distinguished *ProviderAccount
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
		if !strings.EqualFold(stored.Provider, pType) {
			continue
		}
		account := stored.ProviderAccount
		account.OwnerID = stored.Owner
		gotSlug := slugifyLabel(account.Label)
		gotGeneric := byokLabelIsGeneric(pType, account.Label)
		if wantModel != "" && account.ModelID != "" && !strings.EqualFold(strings.TrimSpace(account.ModelID), wantModel) {
			continue
		}
		switch {
		case !wantGeneric && gotSlug == wantSlug:
			return &account
		case wantGeneric && gotGeneric:
			return &account
		case wantGeneric && modelSlug != "" && strings.Contains(gotSlug, modelSlug):
			// This call's own model-discriminated brain from an earlier attempt.
			if distinguished == nil {
				cp := account
				distinguished = &cp
			}
		}
	}
	return distinguished
}
