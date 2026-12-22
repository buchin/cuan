package agent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Account metadata and CLI profiles share a private persistent configuration root.
// Credentials stay CLI-owned; no token or filesystem path is part of the DTO.
type ProviderAccount struct {
	ModelID               string               `json:"model_id,omitempty"`
	ReasoningEffort       string               `json:"reasoning_effort,omitempty"`
	FallbackModelID       string               `json:"fallback_model_id,omitempty"`
	RuntimeModelID        string               `json:"-"`
	AllowModelFallback    bool                 `json:"allow_model_fallback"`
	ModelCooldowns        map[string]time.Time `json:"model_cooldowns,omitempty"`
	ModelQualityCooldowns map[string]time.Time `json:"model_quality_cooldowns,omitempty"`
	AllowFailover         bool                 `json:"allow_failover"`
	QuotaRetryAt          *time.Time           `json:"quota_retry_at,omitempty"`
	AgentID               string               `json:"agent_id,omitempty"`
	ConnectionID          string               `json:"connection_id,omitempty"`
	ID                    string               `json:"id"`
	OwnerID               string               `json:"-"`
	Label                 string               `json:"label"`
	Email                 string               `json:"email,omitempty"`
	AccountIdentifier     string               `json:"account_identifier,omitempty"`
	Provider              string               `json:"provider"`
	AuthMode              string               `json:"auth_mode,omitempty"`

	FreeModelID         string `json:"free_model_id,omitempty"`
	AllowMeteredRouting bool   `json:"allow_metered_routing,omitempty"`
	// BaseURL is the API-key brain's own endpoint. It lives on the account, not
	// on the per-provider config, so two brains of the same provider can point at
	// two different gateways instead of overwriting each other.
	BaseURL string `json:"base_url,omitempty"`
	// EncryptedAPIKey is this brain's own credential. It must persist to disk (an
	// account keeps it there), but it must never reach an API response: the account
	// handlers serialize a sanitized copy that drops it and shows APIKeyMasked.
	EncryptedAPIKey string `json:"encrypted_api_key,omitempty"`
	// APIKeyMasked is a display-only hint ("sk-…9ayw"), computed on read so the
	// owner can tell two brains apart without exposing either key.
	APIKeyMasked       string `json:"api_key_masked,omitempty"`
	Legacy             bool   `json:"legacy"`
	CredentialsPresent bool   `json:"credentials_present"`
	// AuthRequired is persisted evidence that the provider itself refused this
	// account's sign-in during real execution (expired or revoked credentials).
	// Credential material can still exist on disk in that state, so read-time
	// derivation must not treat mere file presence as a recovered sign-in;
	// only a successful verification clears it.
	AuthRequired bool `json:"auth_required,omitempty"`
	// QuotaRemainingPercent is a read-time enrichment: the binding
	// subscription window's remaining percent (the same metric auto-selection
	// deprioritizes by). Handlers set it on sanitized copies only when quota
	// was requested; nil means unknown or not a subscription window — never
	// persisted, never a real zero.
	QuotaRemainingPercent *float64   `json:"quota_remaining_percent,omitempty"`
	State                 string     `json:"state"`
	Message               string     `json:"message,omitempty"`
	LastCheckedAt         *time.Time `json:"last_checked_at,omitempty"`
	VerifiedAt            *time.Time `json:"verified_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

type storedProviderAccount struct {
	ProviderAccount
	Owner string `json:"owner"`
}

var accountProfileMu sync.Mutex
var accountIDPattern = regexp.MustCompile(`^(acct_[a-f0-9]{32}|byok_[a-zA-Z0-9_-]+)$`)
var ErrAccountNotFound = errors.New("account not found")

func accountRoot() string { return filepath.Join(ConfigHome(), ".local", "share", "cuan", "accounts") }
func accountDirectory(id string) (string, error) {
	if !accountIDPattern.MatchString(id) {
		return "", ErrAccountNotFound
	}
	return filepath.Join(accountRoot(), id), nil
}

func CreateProviderAccount(owner, label string) (*ProviderAccount, error) {
	return createProviderAccount(owner, label, HarnessAGY, nil)
}

func createProviderAccount(owner, label, provider string, initialize func(*ProviderAccount, string) error) (*ProviderAccount, error) {
	label = strings.TrimSpace(label)
	if owner == "" || label == "" || len(label) > 100 || strings.ContainsAny(label, "\r\n") {
		return nil, errors.New("Enter an account name of up to 100 characters")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	a := &ProviderAccount{ID: "acct_" + hex.EncodeToString(nonce[:]), OwnerID: owner, Label: label, Provider: provider, State: "login_required", CreatedAt: time.Now().UTC()}
	dir, _ := accountDirectory(a.ID)
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(accountRoot(), 0700); err != nil {
		return nil, err
	}
	if initialize != nil {
		if err := initialize(a, dir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	if err := saveProviderAccount(a); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return a, nil
}

func saveProviderAccount(a *ProviderAccount) error {
	dir, err := accountDirectory(a.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Join(dir, "home"), 0700)
	if strings.HasPrefix(a.ID, "byok_") && a.Provider != "" && a.ModelID != "" {
		// Mirror the chosen model into the per-provider store only when this is the
		// provider's single brain. With several brains that shared write made the
		// last one saved win, so both brains ran whatever model had been picked most
		// recently. The provider comes from the field, never parsed off the id: a
		// second brain's id carries a label suffix, not a provider name.
		if IsSoleBYOKBrain(a.OwnerID, a.Provider) {
			cfg := DefaultAIProviderStore().GetConfig(a.Provider)
			cfg.DefaultModel = a.ModelID
			_ = DefaultAIProviderStore().SaveConfig(cfg)
		}
	}
	// APIKeyMasked is derived on read; persisting it would freeze a stale hint after
	// the key changes.
	stored := *a
	stored.APIKeyMasked = ""
	data, err := json.Marshal(storedProviderAccount{ProviderAccount: stored, Owner: a.OwnerID})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".metadata-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "account.json"))
}

// byokAccountIDFor builds the account id for an API-key brain. Two brains of one
// provider must be able to coexist, so a label becomes part of the id; the bare
// byok_<provider> id is kept only for the label-less historical path and for
// legacy records already on disk.
func byokAccountIDFor(providerType, label string) string {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	slug := slugifyLabel(label)
	// A label that is just the provider's own name keeps the historical id, so
	// every record already on disk stays addressable and the first brain of a
	// provider is still "byok_opencode" rather than "byok_opencode_opencode".
	if slug == "" || slug == pType {
		return "byok_" + pType
	}
	return "byok_" + pType + "_" + slug
}

// slugifyLabel turns a display name into the lowercase token allowed in an
// account id (accountIDPattern accepts [a-zA-Z0-9_-]).
func slugifyLabel(label string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(label)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.' || r == '@':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// BYOKCredential returns an API-key brain's own key and endpoint. A brain that
// stores its credential on the account wins; otherwise this is the historical
// single-account layout where the key lives in the per-provider store. Callers
// must use this instead of reading the provider store directly, or two brains of
// one provider would run with whichever key was saved last.
func (a *ProviderAccount) BYOKCredential() (apiKey, baseURL, model, providerType string) {
	if a == nil {
		return "", "", "", ""
	}
	providerType = strings.ToLower(strings.TrimSpace(a.Provider))
	model = a.ModelID
	if key, err := DecryptCredential(a.EncryptedAPIKey); err == nil && key != "" {
		return key, strings.TrimRight(strings.TrimSpace(a.BaseURL), "/"), model, providerType
	}
	// Legacy record: fall back to the per-provider store.
	cfg := DefaultAIProviderStore().GetConfig(providerType)
	key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(providerType)
	if model == "" {
		model = cfg.DefaultModel
	}
	return key, strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"), model, providerType
}

// BrainResolvesModelFallbackFromCatalog reports whether this provider can pick a
// fallback model by itself. agy/antigravity (and a Google subscription brain)
// report a real per-model catalog, so "switch model" is meaningful the moment it
// is enabled. Every other provider reports no comparable catalog: a fallback
// there exists only if the owner names it, so enabling the policy without a
// model is a promise with nothing behind it — it would keep a quota-limited
// brain in the pool with no other model to run.
func BrainResolvesModelFallbackFromCatalog(id, provider string) bool {
	if strings.HasPrefix(id, "byok_") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy", "antigravity", "google", "gemini":
		return true
	default:
		return false
	}
}

// UpdateBYOKCredential edits an API-key brain's key and/or endpoint. A nil field
// means "leave it alone", so saving a model never rewrites the credential.
// Changing either one invalidates the old verdict: a previous key rejection must
// not keep the brain out of the pool after the owner fixed the key.
func UpdateBYOKCredential(owner, id string, apiKey, baseURL *string) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy {
		return nil, errors.New("Legacy connection settings are managed by the server")
	}
	if !strings.HasPrefix(a.ID, "byok_") && !IsBYOKProvider(a.Provider) {
		return nil, errors.New("This brain does not use an API key")
	}
	changed := false
	if apiKey != nil {
		if key := strings.TrimSpace(*apiKey); key != "" {
			enc, encErr := EncryptCredential(key)
			if encErr != nil {
				return nil, errors.New("The key could not be protected")
			}
			previousKey, _, _, _ := a.BYOKCredential()
			if key != previousKey {
				a.FreeModelID = ""
				a.AllowMeteredRouting = false
			}
			a.EncryptedAPIKey = enc
			changed = true
		}
	}
	if baseURL != nil {
		url := strings.TrimRight(strings.TrimSpace(*baseURL), "/")
		if url != "" && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return nil, errors.New("Enter an endpoint starting with http:// or https://")
		}
		if a.BaseURL != url {
			a.FreeModelID = ""
			a.AllowMeteredRouting = false
		}
		a.BaseURL = url
		changed = true
	}
	if !changed {
		return a, nil
	}
	// Adopt the credential this brain was already using, so the edit leaves the
	// account self-contained instead of depending on the shared store.
	if a.EncryptedAPIKey == "" {
		if key, _, _, _ := a.BYOKCredential(); key != "" {
			if enc, encErr := EncryptCredential(key); encErr == nil {
				a.EncryptedAPIKey = enc
			}
		}
	}
	// The new credential has not been proven yet. Saying so is honest and keeps the
	// brain out of the pool until a probe or a real turn succeeds.
	a.State = "unknown"
	a.AuthRequired = false
	a.Message = "New connection details saved. Check the connection to verify them."
	a.VerifiedAt = nil
	a.QuotaRetryAt = nil
	a.CredentialsPresent = a.EncryptedAPIKey != ""
	a.ModelCooldowns = map[string]time.Time{}
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// SaveProviderAccountCredential persists an account's own key and endpoint. It
// is the write side of BYOKCredential and the reason two brains of one provider
// can disagree about their gateway without erasing each other.
func SaveProviderAccountCredential(a *ProviderAccount) error {
	if a == nil || a.ID == "" {
		return errors.New("an account is required")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	stored, err := GetProviderAccount(a.OwnerID, a.ID)
	if err != nil {
		return err
	}
	previousKey, _, _, _ := stored.BYOKCredential()
	nextKey, _ := DecryptCredential(a.EncryptedAPIKey)
	if previousKey != nextKey {
		stored.FreeModelID = ""
		stored.AllowMeteredRouting = false
	}
	stored.EncryptedAPIKey = a.EncryptedAPIKey
	baseURL := strings.TrimSpace(a.BaseURL)
	if stored.BaseURL != baseURL {
		stored.FreeModelID = ""
		stored.AllowMeteredRouting = false
	}
	stored.BaseURL = baseURL
	if a.ModelID != "" {
		if stored.ModelID != a.ModelID {
			stored.FreeModelID = ""
		}
		stored.ModelID = a.ModelID
	}
	stored.CredentialsPresent = stored.EncryptedAPIKey != "" || stored.CredentialsPresent
	if stored.State == "" || stored.State == "login_required" {
		now := time.Now().UTC()
		stored.State = "verified"
		stored.AuthRequired = false
		stored.VerifiedAt = &now
		stored.Message = "Provider connection verified"
	}
	return saveProviderAccount(stored)
}

// IsSoleBYOKBrain reports whether this provider has exactly one API-key brain for
// the owner. Only then may the shared per-provider store be overwritten: with
// several brains that write would erase whichever credential was saved last.
// It reads the account directory directly, so it is cheap enough to call on every
// save and never takes the profile mutex its callers already hold.
func IsSoleBYOKBrain(owner, providerType string) bool {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	if pType == "" {
		return false
	}
	entries, err := os.ReadDir(accountRoot())
	if err != nil {
		return true
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "byok_") {
			continue
		}
		a, err := GetProviderAccount(owner, entry.Name())
		if err != nil || a.Legacy || strings.ToLower(a.Provider) != pType {
			continue
		}
		count++
		if count > 1 {
			return false
		}
	}
	return true
}

// SeedLegacyBYOKAccountForTest writes a byok_<provider> account the way an older
// build did, before endpoint-only providers were refused. Tests need it to prove
// that records already on disk are still skipped by the router rather than
// leased for work they cannot do.
func SeedLegacyBYOKAccountForTest(owner, providerType, label, model string) *ProviderAccount {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	a := &ProviderAccount{
		ID:                 byokAccountIDFor(pType, label),
		OwnerID:            owner,
		Label:              label,
		Provider:           pType,
		ModelID:            model,
		CredentialsPresent: true,
		State:              "verified",
		CreatedAt:          time.Now().UTC(),
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	_ = saveProviderAccount(a)
	return a
}

// EnsureBYOKProviderAccount materializes the account record for an API-key
// brain. A provider may own several brains (two OpenCode gateways, say), so the
// account id is derived from the label and only falls back to the historical
// byok_<provider> when no label is given. Using the bare provider id for every
// call is what made a second brain silently overwrite the first.
func EnsureBYOKProviderAccount(owner, providerType, label, model string) (*ProviderAccount, error) {
	return ensureBYOKProviderAccount(owner, providerType, label, model, "", "")
}

// EnsureBYOKProviderAccountWithCredential is the Add-brain identity path. The
// Add form defaults the brain's name to the provider's own name ("OpenCode"),
// so the label-derived id of a second gateway collides with the first brain's
// bare byok_<provider> id even though it is a different brain: the existing
// record was reused, SaveProviderAccountCredential then overwrote its key and
// endpoint, and the first gateway silently ceased to exist. When the incoming
// credential, endpoint or model differs from the record the derived id points
// at, a distinct account is allocated instead (suffixed from the gateway host
// or the model prefix, e.g. byok_opencode_dahono), leaving the first brain
// untouched. An exact resubmission — a retry after a lost response — resolves
// to the same account, so Add stays idempotent.
func EnsureBYOKProviderAccountWithCredential(owner, providerType, label, model, baseURL, apiKey string) (*ProviderAccount, error) {
	return ensureBYOKProviderAccount(owner, providerType, label, model, baseURL, apiKey)
}

// byokLabelIsGeneric reports whether a label names the provider itself rather
// than distinguishing one brain from another ("OpenCode" for provider
// opencode, "" when the caller supplies no label at all).
func byokLabelIsGeneric(pType, label string) bool {
	slug := slugifyLabel(label)
	return slug == "" || slug == pType || slug == slugifyLabel(defaultProviderName(pType))
}

// byokCredentialMatches reports whether an existing account already runs the
// incoming key, endpoint and model. A dimension the caller did not supply
// does not distinguish a brain; a dimension the account cannot evidence
// (no key or endpoint on record) never matches a supplied value, so adding
// never adopts — and thereby overwrites — a brain it cannot prove is the
// same one.
func byokCredentialMatches(a *ProviderAccount, apiKey, baseURL, model string) bool {
	if a == nil {
		return false
	}
	key, base, effectiveModel, _ := a.BYOKCredential()
	if k := strings.TrimSpace(apiKey); k != "" && k != key {
		return false
	}
	if u := strings.TrimRight(strings.TrimSpace(baseURL), "/"); u != "" && u != base {
		return false
	}
	if m := strings.TrimSpace(model); m != "" && effectiveModel != "" && m != effectiveModel {
		return false
	}
	return true
}

// byokDiscriminatorSlug derives the distinguishing part of a second brain's
// account id from what actually differs: the gateway host ("gateway.dahono.com"
// -> "dahono", "openrouter.ai" -> "openrouter"), else the model's vendor
// prefix ("dahono/qwen4:unfiltered" -> "dahono").
func byokDiscriminatorSlug(baseURL, model string) string {
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		parts := strings.Split(parsed.Hostname(), ".")
		if len(parts) > 1 {
			parts = parts[:len(parts)-1] // drop the TLD
		}
		for _, part := range parts {
			slug := slugifyLabel(part)
			if slug == "" || slug == "api" || slug == "gateway" || slug == "www" {
				continue
			}
			numeric := true
			for _, r := range slug {
				if r < '0' || r > '9' {
					numeric = false
					break
				}
			}
			if numeric {
				continue
			}
			return slug
		}
	}
	if i := strings.Index(model, "/"); i > 0 {
		if slug := slugifyLabel(model[:i]); slug != "" {
			return slug
		}
	}
	return ""
}

func ensureBYOKProviderAccount(owner, providerType, label, model, baseURL, apiKey string) (*ProviderAccount, error) {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	if owner == "" || pType == "" {
		return nil, errors.New("an owner and provider are required")
	}
	// An endpoint-only provider cannot be a brain: it has no agent runtime, so it
	// cannot edit files, run commands or report completion. Materialising one put
	// a text-only entry in the pool that could be leased for task work and then
	// silently under-deliver. The key stays usable for chat and summaries through
	// the provider store; it just must not become an assignable brain.
	if !ProviderCanRunTasks(pType) {
		return nil, fmt.Errorf("%s is an API endpoint, not an agent harness: it can answer in chat but cannot run tasks. Add a coding-agent brain and point it at this endpoint instead", defaultProviderName(pType))
	}
	id := byokAccountIDFor(pType, label)
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	if existing, err := GetProviderAccount(owner, id); err == nil && existing != nil && !existing.Legacy {
		if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(baseURL) == "" {
			if label != "" {
				existing.Label = label
			}
			if model != "" {
				existing.ModelID = model
			}
			if err := saveProviderAccount(existing); err != nil {
				return nil, err
			}
			return existing, nil
		}
		if byokCredentialMatches(existing, apiKey, baseURL, model) {
			if label != "" && (!byokLabelIsGeneric(pType, label) || byokLabelIsGeneric(pType, existing.Label)) {
				existing.Label = label
			}
			if model != "" {
				existing.ModelID = model
			}
			if err := saveProviderAccount(existing); err != nil {
				return nil, err
			}
			return existing, nil
		}
		// A different key, endpoint or model under the same derived id is a new
		// brain, not an edit of the existing one: allocate a distinct account
		// instead of letting the caller overwrite the first brain's credential.
		slug := byokDiscriminatorSlug(baseURL, model)
		for n := 0; ; n++ {
			suffix := slug
			switch {
			case suffix == "":
				suffix = fmt.Sprintf("%d", n+2)
			case n > 0:
				suffix = fmt.Sprintf("%s-%d", slug, n+1)
			}
			cid := "byok_" + pType + "_" + suffix
			if cid == id {
				continue
			}
			if other, oErr := GetProviderAccount(owner, cid); oErr == nil && other != nil && !other.Legacy {
				if byokCredentialMatches(other, apiKey, baseURL, model) {
					if model != "" {
						other.ModelID = model
					}
					if err := saveProviderAccount(other); err != nil {
						return nil, err
					}
					return other, nil
				}
				continue
			}
			id = cid
			if byokLabelIsGeneric(pType, label) && slug != "" {
				label = defaultProviderName(pType) + " (" + slug + ")"
			}
			break
		}
	}
	a := &ProviderAccount{
		ID:                 id,
		OwnerID:            owner,
		Label:              defaultProviderName(pType),
		Provider:           pType,
		ModelID:            model,
		CredentialsPresent: true,
		State:              "verified",
		CreatedAt:          time.Now().UTC(),
		// A working brain should be usable without the owner hunting for a checkbox,
		// so both policies default on — but model switching only where the provider
		// can actually resolve a fallback by itself. On an API-key brain there is no
		// per-model catalog, so the policy starts off until the owner names a model;
		// enabling it earlier would promise a switch with nowhere to switch.
		AllowFailover:      true,
		AllowModelFallback: BrainResolvesModelFallbackFromCatalog(id, pType),
	}
	if label != "" {
		a.Label = label
	}
	now := time.Now().UTC()
	a.VerifiedAt = &now
	a.LastCheckedAt = &now
	dir, err := accountDirectory(id)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0700); err != nil {
		return nil, err
	}
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

func extractAccountEmail(home string) string {
	for _, file := range []string{AntigravityCredentialsFilePath(home), AntigravityLegacyCredentialsFilePath(home)} {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var root struct {
			IDToken string `json:"id_token"`
			Email   string `json:"email"`
		}
		if json.Unmarshal(raw, &root) == nil {
			var nested struct {
				Token struct {
					Email   string `json:"email"`
					IDToken string `json:"id_token"`
				} `json:"token"`
			}
			if json.Unmarshal(raw, &nested) == nil {
				if root.Email == "" {
					root.Email = nested.Token.Email
				}
				if root.IDToken == "" {
					root.IDToken = nested.Token.IDToken
				}
			}
			if root.Email != "" && strings.Contains(root.Email, "@") {
				return root.Email
			}
			if root.IDToken != "" {
				parts := strings.Split(root.IDToken, ".")
				if len(parts) >= 2 {
					payload, err := base64.RawURLEncoding.DecodeString(parts[1])
					if err != nil {
						payload, err = base64.URLEncoding.DecodeString(parts[1])
					}
					if err == nil {
						var claims struct {
							Email string `json:"email"`
						}
						if json.Unmarshal(payload, &claims) == nil && strings.Contains(claims.Email, "@") {
							return claims.Email
						}
					}
				}
			}
		}
	}
	return ""
}

func isBYOKProviderConfigured(providerID string) bool {
	cfg := DefaultAIProviderStore().GetConfig(providerID)
	if !cfg.Enabled || cfg.UpdatedAt.IsZero() {
		return false
	}
	key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(providerID)
	if key != "" {
		return true
	}
	if providerID == ProviderOllama && cfg.BaseURL != "" {
		return true
	}
	return false
}

func GetProviderAccount(owner, id string) (*ProviderAccount, error) {
	if id == "legacy" {
		if owner == "" {
			return nil, ErrAccountNotFound
		}
		return &ProviderAccount{ID: "legacy", OwnerID: owner, Label: "Akun server lama", Provider: "agy", Legacy: true, CredentialsPresent: IsAntigravityLoggedIn(), State: "unknown"}, nil
	}
	dir, err := accountDirectory(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "account.json"))
	if err != nil {
		if strings.HasPrefix(id, "byok_") && owner != "" {
			pType := strings.TrimPrefix(id, "byok_")
			if pType != ProviderOpenAI && pType != HarnessCodex && isBYOKProviderConfigured(pType) {
				cfg := DefaultAIProviderStore().GetConfig(pType)
				now := time.Now().UTC()
				return &ProviderAccount{
					ID:                 id,
					OwnerID:            owner,
					Label:              defaultProviderName(pType),
					Provider:           pType,
					ModelID:            cfg.DefaultModel,
					CredentialsPresent: true,
					State:              "verified",
					VerifiedAt:         &now,
					AllowFailover:      true,
					AllowModelFallback: BrainResolvesModelFallbackFromCatalog(id, pType),
					CreatedAt:          cfg.UpdatedAt,
				}, nil
			}
		}
		return nil, ErrAccountNotFound
	}
	var stored storedProviderAccount
	if json.Unmarshal(data, &stored) != nil || stored.Owner != owner || owner == "" || stored.ID != id {
		return nil, ErrAccountNotFound
	}
	a := stored.ProviderAccount
	a.OwnerID = stored.Owner
	// A display hint only, derived from this brain's own key. Two API-key brains of
	// one provider are otherwise indistinguishable in the UI.
	if key, err := DecryptCredential(a.EncryptedAPIKey); err == nil && key != "" {
		a.APIKeyMasked = MaskAPIKey(key)
	}
	// A brain saved before credentials lived on the account still resolves through
	// the shared store. Show that credential here too, or the drawer would look
	// empty and an owner could not see what the brain is actually using. The two
	// hints are filled independently: an edit may set one and leave the other.
	if strings.HasPrefix(a.ID, "byok_") || IsBYOKProvider(a.Provider) {
		if key, base, _, _ := a.BYOKCredential(); key != "" {
			if a.BaseURL == "" {
				a.BaseURL = base
			}
			if a.APIKeyMasked == "" {
				a.APIKeyMasked = MaskAPIKey(key)
			}
		}
	}
	if a.Provider == "agy" || a.Provider == "antigravity" || (a.Provider == "google" && !strings.HasPrefix(a.ID, "byok_")) {
		if a.Email == "" {
			a.Email = extractAccountEmail(filepath.Join(dir, "home"))
		}
		a.CredentialsPresent = IsAntigravityLoggedInInDir(filepath.Join(dir, "home"))
		if a.AuthRequired {
			// A provider refusal recorded from real execution outranks the
			// credential file still sitting on disk: revoked credentials keep
			// their file, so presence alone must not resurrect the account.
			a.State = "login_required"
			a.VerifiedAt = nil
			if a.Message == "" {
				a.Message = providerAuthRequiredMessage
			}
		} else if !a.CredentialsPresent {
			a.State = "login_required"
			a.Message = "Login Google diperlukan untuk akun ini"
			a.VerifiedAt = nil
		} else if a.State == "login_required" {
			a.State = "unknown"
			a.Message = "Availability has not been checked."
		} else if a.State == "quota_limited" && a.QuotaRetryAt != nil && !time.Now().Before(*a.QuotaRetryAt) {
			a.State = "unknown"
			a.Message = "Usage cooldown ended. Availability has not been checked."
		} else if a.State == "verified" && a.VerifiedAt == nil {
			a.State = "unknown"
			a.Message = "Availability has not been checked."
		}
	} else if strings.EqualFold(a.Provider, ProviderCommandCode) {
		// A CommandCode subscription signs in through the CLI into its own HOME
		// ($HOME/.commandcode/auth.json). A "byok_"-materialised CommandCode brain
		// instead holds its key in the provider store. Check both so neither is
		// wrongly reported login_required and kept out of the pool.
		if strings.HasPrefix(a.ID, "byok_") {
			key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(a.Provider)
			a.CredentialsPresent = isBYOKProviderConfigured(a.Provider) || key != ""
		} else {
			accountHome := filepath.Join(dir, "home")
			auth := readCommandCodeAuth(accountHome)
			a.CredentialsPresent = auth.loggedIn()
			a.AccountIdentifier = displayAccountIdentifier(auth.UserID)
		}
		if a.AuthRequired {
			a.State = "login_required"
			a.VerifiedAt = nil
			if a.Message == "" {
				a.Message = providerAuthRequiredMessage
			}
		} else if !a.CredentialsPresent {
			a.State = "login_required"
			a.Message = "Complete CommandCode sign-in for this brain"
			a.VerifiedAt = nil
		} else if a.State == "login_required" || a.State == "" || a.State == "unknown" {
			a.State = "verified"
			now := time.Now().UTC()
			a.VerifiedAt = &now
			a.Message = "CommandCode subscription is connected"
		} else if a.State == "quota_limited" && a.QuotaRetryAt != nil && !time.Now().Before(*a.QuotaRetryAt) {
			a.State = "verified"
			now := time.Now().UTC()
			a.VerifiedAt = &now
			a.Message = "Usage cooldown ended. Ready."
		}
	} else if a.Provider == HarnessCodex || a.Provider == ProviderOpenAI {
		key, _, err := a.CodexAPIConnection()
		a.CredentialsPresent = err == nil && key != ""
		if a.IsCodexSubscription() {
			info, err := os.Stat(filepath.Join(dir, codexSubscriptionFile))
			a.CredentialsPresent = err == nil && info.Mode().IsRegular() && info.Size() > 0
			if !a.CredentialsPresent {
				a.Email, a.AccountIdentifier = "", ""
			} else if a.Email == "" && a.AccountIdentifier == "" {
				// Existing connections predate identity metadata on the account.
				if raw, err := openSavedCodexSubscription(dir); err == nil {
					a.Email, a.AccountIdentifier = codexSubscriptionIdentity(raw)
				}
			}
		}
		if a.AuthRequired {
			a.State = "login_required"
			a.VerifiedAt = nil
			if a.Message == "" {
				a.Message = providerAuthRequiredMessage
			}
		} else if !a.CredentialsPresent {
			a.State = "login_required"
			a.Message = "Connect this Codex brain in AI Brain settings."
			a.VerifiedAt = nil
		}
	} else {
		// Non-Google / BYOK providers (OpenAI, Claude, DeepSeek, Groq, Ollama, etc.)
		// A brain's own credential counts first: the per-provider store can only
		// remember one key, so checking it alone reported every second brain of a
		// provider as having no credentials — and marked it login_required even
		// though its own key was sitting right there.
		key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(a.Provider)
		a.CredentialsPresent = a.EncryptedAPIKey != "" || isBYOKProviderConfigured(a.Provider) || key != ""
		if a.AuthRequired {
			a.State = "login_required"
			a.VerifiedAt = nil
			if a.Message == "" {
				a.Message = providerAuthRequiredMessage
			}
		} else if !a.CredentialsPresent {
			a.State = "login_required"
			a.Message = fmt.Sprintf("API key required for %s", a.Label)
			a.VerifiedAt = nil
		} else if a.State == "login_required" || a.State == "" || a.State == "unknown" {
			a.State = "verified"
			now := time.Now().UTC()
			a.VerifiedAt = &now
		} else if a.State == "quota_limited" && a.QuotaRetryAt != nil && !time.Now().Before(*a.QuotaRetryAt) {
			a.State = "verified"
			now := time.Now().UTC()
			a.VerifiedAt = &now
			a.Message = "Usage cooldown ended. Ready."
		}
	}
	return &a, nil
}

func ListProviderAccounts(owner string) ([]*ProviderAccount, error) {
	result := []*ProviderAccount{}
	seenIDs := make(map[string]bool)
	entries, err := os.ReadDir(accountRoot())
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if a, err := GetProviderAccount(owner, entry.Name()); err == nil {
				// A record left on disk by an older build may name an API-only
				// provider. It is not a brain and must not be listed as one.
				if !ProviderCanRunTasks(a.Provider) {
					continue
				}
				result = append(result, a)
				seenIDs[a.ID] = true
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	// Also discover configured BYOK providers in AIProviderStore.
	// Only agent harnesses are listed. DeepSeek, OpenRouter, Groq and Ollama are
	// API-key providers, not brains: they have no runtime, so they must never be
	// offered as one. Their key stays in the provider store and is used as the
	// endpoint behind a harness brain.
	if owner != "" {
		for _, pType := range []string{ProviderAnthropic, "google", ProviderGrok, ProviderOpenCode, ProviderCommandCode} {
			byokID := "byok_" + pType
			if seenIDs[byokID] {
				continue
			}
			if isBYOKProviderConfigured(pType) {
				a, err := GetProviderAccount(owner, byokID)
				if err != nil {
					// A configured key without an account record is still a usable
					// brain. Materialize it so the pool never reports capacity full
					// while the user's own key is stored (seen in production).
					a, err = EnsureBYOKProviderAccount(owner, pType, "", "")
				}
				if err == nil && a != nil {
					result = append(result, a)
					seenIDs[byokID] = true
				}
			}
		}
	}

	return result, nil
}

func ProviderAccountHome(owner, id string) (string, error) {
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return "", err
	}
	if a.Legacy {
		return "", nil
	}
	dir, err := accountDirectory(id)
	if err != nil {
		return "", err
	}
	home := filepath.Join(dir, "home")
	_ = os.MkdirAll(home, 0700)
	return home, nil
}

// DeleteProviderAccount removes a provider account and its stored credentials.
// When force is true, the busy-lease check is skipped: the account is removed
// even if an active session holds it. Active sessions will fail gracefully once
// their current tool call or exchange finishes.
func DeleteProviderAccount(owner, id string, force bool) error {
	if id == "" || id == "legacy" {
		return errors.New("cannot delete legacy server account")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	acct, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if strings.HasPrefix(id, "byok_") && acct.Provider != "" && IsSoleBYOKBrain(owner, acct.Provider) {
		// Only the provider's sole brain may clear the shared per-provider
		// store; clearing it for one of several brains would strip the
		// credential a sibling's legacy fallback resolves through. The
		// provider comes from the account, not the id: a distinguished
		// brain's id is byok_<provider>_<slug>, so parsing the provider off
		// it cleared a config that does not exist and left the real one.
		cfg := DefaultAIProviderStore().GetConfig(acct.Provider)
		cfg.EncryptedAPIKey = ""
		cfg.Enabled = false
		_ = DefaultAIProviderStore().SaveConfig(cfg)
	}
	if !force {
		release, err := TryLeaseProviderAccountRefresh(owner, id)
		if err != nil {
			return fmt.Errorf("account cannot be disconnected while in use: %w", ErrAccountBusy)
		}
		defer release()
	}
	authSessionsMu.Lock()
	var sessions []string
	for key, session := range authSessions {
		if session.OwnerID == owner && session.AccountID == id {
			sessions = append(sessions, key)
		}
	}
	authSessionsMu.Unlock()
	for _, session := range sessions {
		CancelAntigravityAuthSession(session)
	}
	dir, err := accountDirectory(id)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// ResolveHealthyAccountProfile finds an available verified or non-quota-limited provider account
// from the stored accounts directory and returns its home directory and account ID.
func ResolveHealthyAccountProfile(owner string) (string, *ProviderAccount, error) {
	if owner == "" {
		owner = "owner_admin"
	}
	home, profile, release, err := LeaseHealthyBrain(owner, nil)
	if err != nil {
		return "", nil, err
	}
	release()
	return home, profile, nil
}

// A filtered child environment avoids inherited provider credentials, config paths,
// cloud secrets, keyrings and fallback to another user's account. Never os.Setenv HOME.
func AntigravityProfileEnvironment(home string) []string {
	env := []string{}
	hasPath := false
	for _, key := range []string{"PATH", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "LD_LIBRARY_PATH", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			if key == "PATH" {
				hasPath = true
				paths := filepath.SplitList(value)
				pathSet := make(map[string]bool)
				for _, p := range paths {
					pathSet[p] = true
				}
				candidates := []string{}
				if home != "" {
					candidates = append(candidates, filepath.Join(home, ".local", "bin"))
				}
				candidates = append(candidates, "/usr/local/bin", "/opt/cuan/bin", "/usr/bin", "/bin")
				for _, cand := range candidates {
					if !pathSet[cand] {
						paths = append([]string{cand}, paths...)
						pathSet[cand] = true
					}
				}
				value = strings.Join(paths, string(filepath.ListSeparator))
			}
			env = append(env, key+"="+value)
		}
	}
	if !hasPath {
		defaultPaths := []string{}
		if home != "" {
			defaultPaths = append(defaultPaths, filepath.Join(home, ".local", "bin"))
		}
		defaultPaths = append(defaultPaths, "/usr/local/bin", "/opt/cuan/bin", "/usr/bin", "/bin")
		env = append(env, "PATH="+strings.Join(defaultPaths, string(filepath.ListSeparator)))
	}
	legacy := home == ""
	if legacy {
		home = ConfigHome()
	}
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local", "share"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "GEMINI_CLI_HOME="+home, "ANTIGRAVITY_CONFIG_DIR="+AntigravityConfigDirPath(home), "ANTIGRAVITY_TOKEN_PATH="+AntigravityCredentialsFilePath(home), "SSH_CONNECTION=127.0.0.1 22 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 22 22", "SSH_TTY=/dev/pts/0", "TERM=xterm-256color", "DBUS_SESSION_BUS_ADDRESS=", "GNOME_KEYRING_CONTROL=")
	// HOME is the AI account profile so one brain's credential store never sees
	// another's. That isolation is correct and stays. It also means $HOME/.ssh
	// points at the profile, not at the machine's keys, so a task asked to sign or
	// fetch with the owner's GitHub identity finds nothing and blocks.
	//
	// Point the SSH client at the real key directory and agent instead of copying
	// keys into the profile: a copy is a second copy of a private key, and these
	// tools only read. Paths are only exported when they actually exist, so a host
	// without keys keeps the previous behaviour rather than inheriting a broken
	// pointer.
	if !legacy {
		if sock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); sock != "" {
			env = append(env, "SSH_AUTH_SOCK="+sock)
		}
		if sshDir := ownerSSHDirectory(); sshDir != "" {
			env = append(env, "GIT_SSH_COMMAND=ssh -i "+filepath.Join(sshDir, "id_ed25519")+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new")
		}
	}
	// CommandCode keeps its sign-in in <home>/.commandcode/auth.json and resolves
	// that directory from HOME only (verified: COMMAND_CODE_HOME is ignored), so
	// the HOME above is what isolates one account's store from the service login.
	if legacy {
		// Retain explicitly configured paths only for the pre-existing service account.
		for _, key := range []string{"ANTIGRAVITY_TOKEN_PATH", "ANTIGRAVITY_CONFIG_DIR", "GEMINI_CLI_HOME"} {
			if value := os.Getenv(key); value != "" {
				env = append(env, key+"="+value)
			}
		}
	}
	return env
}

func StartProviderAccountAuth(ctx context.Context, owner, id string) (*AntigravityAuthSession, error) {
	home, err := ProviderAccountHome(owner, id)
	if err != nil {
		return nil, err
	}
	acct, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	// Existing credentials are never overwritten by a fresh login request —
	// unless the saved credential no longer works. An unavailable or
	// login-required account is exactly a reconnect: blocking it here left
	// broken accounts with no path back (the UI hid Reconnect behind the
	// facade's masked state and this guard refused the auth-init), while
	// verified and quota-limited accounts keep the protection, since a
	// quota-limited credential is healthy and simply waiting. The auth
	// session snapshots the old credential hash, so only a genuinely new
	// sign-in counts as success on submit.
	if id == "legacy" || (IsAntigravityLoggedInInDir(home) && acct.State != "unavailable" && acct.State != "login_required") {
		return nil, errors.New("This account already has credentials. Add a new account for a different sign-in.")
	}
	return startAntigravityAuthSession(ctx, home, owner, id)
}

func SubmitProviderAccountAuth(owner, id, session, code string, acceptTerms ...bool) error {
	if _, err := GetProviderAccount(owner, id); err != nil {
		return err
	}
	err := submitAntigravityAuthCode(session, code, owner, id, acceptTerms...)
	if err != nil {
		// Persist the sanitized failure reason on the account so the drawer
		// (and CLI diagnostics) show what the provider actually said instead
		// of a bare "authorization failed". State is untouched: a failed
		// attempt neither verifies nor condemns the saved credential.
		recordProviderAccountAuthFailure(owner, id, err.Error())
	}
	return err
}

func recordProviderAccountAuthFailure(owner, id, message string) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	current, err := GetProviderAccount(owner, id)
	if err != nil {
		return
	}
	reason := strings.Join(strings.Fields(message), " ")
	if runes := []rune(reason); len(runes) > 300 {
		reason = strings.TrimSpace(string(runes[:300]))
	}
	current.Message = "Last sign-in attempt failed: " + reason
	_ = saveProviderAccount(current)
}
func CancelProviderAccountAuth(owner, id, sessionID string) error {
	authSessionsMu.Lock()
	s := authSessions[sessionID]
	ok := s != nil && s.OwnerID == owner && s.AccountID == id
	authSessionsMu.Unlock()
	if !ok {
		return errors.New("Sign-in session is unavailable")
	}
	CancelAntigravityAuthSession(sessionID)
	return nil
}

// verifyBYOKAccount checks an API-key brain by asking its own endpoint, which is
// the only evidence that exists for one. A key rejection and an exhausted balance
// are different answers and must not be collapsed into a Google sign-in prompt.
func verifyBYOKAccount(ctx context.Context, a *ProviderAccount, owner string) (*ProviderAccount, error) {
	now := time.Now().UTC()
	a.LastCheckedAt = &now
	// Any reachable endpoint proves the key is configured; the probe says whether
	// it is usable right now.
	a.CredentialsPresent = true

	probe := ProbeBYOKBrain(ctx, a, true)
	a.Email = ""
	a.VerifiedAt = &now
	a.QuotaRetryAt = nil
	switch probe.State {
	case BYOKAvailable:
		a.State = "verified"
		a.AuthRequired = false
		a.Message = "Provider connection verified"
		if probe.Model != "" {
			a.Message = "Provider connection verified using " + probe.Model
		}
	case BYOKQuotaEmpty:
		a.State = "quota_limited"
		a.AuthRequired = false
		a.VerifiedAt = nil
		retry := now.Add(5 * time.Minute)
		a.QuotaRetryAt = &retry
		a.Message = "Provider quota is limited. Credentials are saved; wait for the quota to reset."
	case BYOKKeyRejected:
		a.State = "login_required"
		a.AuthRequired = true
		a.VerifiedAt = nil
		a.Message = "The provider rejected this API key. Enter a valid key for this brain."
	default:
		// Unreachable or unknown: not proof of a bad key, so keep it out of the pool
		// without asking the owner to re-enter anything.
		a.State = "unknown"
		if a.Provider == HarnessCodex || a.Provider == ProviderOpenAI {
			a.State = "unavailable"
		}
		a.VerifiedAt = nil
		a.Message = probe.Message
		if a.Message == "" {
			a.Message = "The endpoint could not be checked. Try again."
		}
	}

	accountProfileMu.Lock()
	current, readErr := GetProviderAccount(owner, a.ID)
	if readErr != nil {
		accountProfileMu.Unlock()
		return nil, readErr
	}
	// A probe must not overwrite a concurrent preference edit or a newer cooldown.
	if current.EncryptedAPIKey != a.EncryptedAPIKey || current.BaseURL != a.BaseURL || current.ModelID != a.ModelID ||
		(current.LastCheckedAt != nil && current.LastCheckedAt.After(now)) {
		accountProfileMu.Unlock()
		return current, nil
	}
	current.State = a.State
	current.AuthRequired = a.AuthRequired
	current.Message = a.Message
	current.VerifiedAt = a.VerifiedAt
	current.LastCheckedAt = a.LastCheckedAt
	current.QuotaRetryAt = a.QuotaRetryAt
	current.CredentialsPresent = a.CredentialsPresent
	if a.State == "verified" {
		current.ModelCooldowns = map[string]time.Time{}
	}
	err := saveProviderAccount(current)
	accountProfileMu.Unlock()
	if err != nil {
		return nil, err
	}
	return current, nil
}

func VerifyProviderAccount(ctx context.Context, owner, id string) (*ProviderAccount, error) {
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	home, err := ProviderAccountHome(owner, id)
	if err != nil {
		return nil, err
	}
	if a.IsCodexSubscription() {
		return verifyCodexAccount(ctx, owner, a, home)
	}

	if strings.EqualFold(a.Provider, ProviderCommandCode) {
		// A CommandCode brain verifies against its own HOME: the CLI sign-in and
		// the model catalog both come from there, so the Google profile probe
		// above would always fail and mark a working brain unavailable.
		return verifyCommandCodeAccount(a, owner, home)
	}
	// An API-key brain has no Google profile at all. Running the Antigravity probe
	// on one reported "Google login required" and printed that on an OpenCode
	// brain's card, which asked the owner to sign in to a provider the brain does
	// not use. Its only honest evidence is a real request to its own endpoint.
	if strings.HasPrefix(a.ID, "byok_") || IsBYOKProvider(a.Provider) {
		return verifyBYOKAccount(ctx, a, owner)
	}
	probeStarted := time.Now().UTC()
	model := ""
	if a.ModelID != "" && a.ModelID != "auto" {
		model = NormalizeModelAlias(a.ModelID)
	}
	// Verify the selected model, or provider default path if not explicitly set.
	probeErr := VerifyAntigravityProfile(ctx, home, model)

	now := time.Now().UTC()
	a.LastCheckedAt = &now
	a.CredentialsPresent = IsAntigravityLoggedInInDir(home)
	if a.Email == "" {
		a.Email = extractAccountEmail(home)
		if a.Email == "" && !a.Legacy {
			a.Email = lookupGoogleAccountEmail(ctx, home, http.DefaultClient)
		}
	}
	if a.Legacy {
		a.CredentialsPresent = IsAntigravityLoggedIn()
	}
	a.State = "verified"
	a.AuthRequired = false
	a.Message = "Provider connection verified"
	if model != "" {
		a.Message += " using " + model
	}
	a.VerifiedAt = &now
	if probeErr != nil {
		a.VerifiedAt = nil
		a.State = "unavailable"
		a.Message = probeErr.Error()
		if !a.CredentialsPresent {
			a.State = "login_required"
			a.AuthRequired = true
		} else if errors.Is(probeErr, context.DeadlineExceeded) {
			// A bounded readiness probe is not proof that saved credentials or
			// the provider are unavailable. Let an actual work attempt decide.
			a.State = "unknown"
		} else if IsAuthRefusal(a.Message) {
			a.State = "login_required"
			a.AuthRequired = true
		} else if strings.Contains(strings.ToLower(a.Message), "quota") {
			a.State = "quota_limited"
		}
	} else if a.CredentialsPresent {
		_ = prepareAntigravitySettings(home)
		_ = EnsureAntigravityOnboarding(home)
		if !a.Legacy && !antigravityOnboardingComplete(home) {
			a.VerifiedAt = nil
			a.State = "setup_incomplete"
			a.Message = "Google sign-in is saved, but provider setup is incomplete. Finish provider setup before using this account."
		}
	}
	if !a.Legacy {
		accountProfileMu.Lock()
		current, readErr := GetProviderAccount(owner, id)
		if readErr != nil {
			accountProfileMu.Unlock()
			return nil, readErr
		}
		// A probe must not overwrite a concurrent preference edit or newer runtime cooldown.
		if errors.Is(probeErr, context.DeadlineExceeded) && current.State == "quota_limited" && (current.QuotaRetryAt == nil || time.Now().Before(*current.QuotaRetryAt)) {
			accountProfileMu.Unlock()
			return current, nil
		}
		a.Label, a.ModelID = current.Label, current.ModelID
		a.FreeModelID = current.FreeModelID
		a.AllowMeteredRouting = current.AllowMeteredRouting
		a.AllowFailover = current.AllowFailover
		a.AllowModelFallback = current.AllowModelFallback
		a.ModelCooldowns = current.ModelCooldowns
		if probeErr == nil && a.ModelCooldowns != nil {
			// A readiness probe runs real inference in this brain's own HOME, so a
			// success is fresh proof the account can answer right now. An Antigravity
			// quota is account-wide (every model reports the same remaining
			// percentage), so a model cooldown is only a time-based backoff after an
			// account-level refusal — never evidence that this specific model is
			// dead. Clearing only the configured model's key left every working
			// catalog model cooled from one old exhaustion event: verify kept
			// passing while the pool still had no usable route, and retrying the
			// message changed nothing. A passing probe clears the whole backoff.
			a.ModelCooldowns = map[string]time.Time{}
		}
		a.AgentID = current.AgentID
		a.ConnectionID = current.ConnectionID
		if current.LastCheckedAt != nil && current.LastCheckedAt.After(probeStarted) {
			accountProfileMu.Unlock()
			return current, nil
		}
		a.QuotaRetryAt = nil
		if a.State == "quota_limited" {
			dur, _, ok := ParseProviderQuotaResetDuration(a.Message)
			if !ok || dur <= 0 {
				dur = 5 * time.Minute
			}
			retry := now.Add(dur)
			a.QuotaRetryAt = &retry
		}
		err = saveProviderAccount(a)
		accountProfileMu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	return a, nil
}

// Legacy API aliases cannot cancel an account-scoped OAuth session.
func CancelLegacyAntigravityAuthSession(id string) bool {
	authSessionsMu.Lock()
	s := authSessions[id]
	scoped := s != nil && (s.OwnerID != "" || s.AccountID != "")
	authSessionsMu.Unlock()
	if scoped {
		return false
	}
	CancelAntigravityAuthSession(id)
	return true
}

// BindProviderAccount makes the private CLI profile exclusive to one agent/connection.
func BindProviderAccount(owner, id, agentID, connectionID string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return errors.New("Complete agent sign-in first")
	}
	// A CommandCode brain is created before its CLI sign-in finishes: the connect
	// call binds the brain, then the browser login writes the credential into its
	// HOME. Requiring the credential here refused the binding and the signed-in
	// brain never reached the pool. Every other brain still proves its sign-in.
	if !a.CredentialsPresent && !strings.EqualFold(a.Provider, ProviderCommandCode) {
		return errors.New("Complete agent sign-in first")
	}
	if agentID == "" || !strings.HasPrefix(connectionID, "conn_profile_") {
		return errors.New("Invalid agent connection")
	}
	if a.ConnectionID != "" && (a.ConnectionID != connectionID || a.AgentID != agentID) {
		return errors.New("This connection is already used by another agent")
	}
	a.AgentID = agentID
	a.ConnectionID = connectionID
	return saveProviderAccount(a)
}
func UnbindProviderAccount(owner, id, agentID, connectionID string) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil || a.AgentID != agentID || a.ConnectionID != connectionID {
		return
	}
	a.AgentID = ""
	a.ConnectionID = ""
	_ = saveProviderAccount(a)
}
func ProviderAccountForConnection(owner, agentID, connectionID string) (*ProviderAccount, error) {
	list, err := ListProviderAccounts(owner)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if !a.Legacy && a.ConnectionID == connectionID && a.AgentID == agentID {
			return a, nil
		}
	}
	return nil, ErrAccountNotFound
}

// Backup participation is a policy flag. Primary account binding never changes.
func SetProviderAccountFailover(owner, id string, enabled bool) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy {
		return nil, errors.New("Only connected private accounts can be used as backups")
	}
	// Whether a brain may actually serve a given agent is decided when routes are
	// built, where the agent binding is checked against that agent. Requiring the
	// binding here made this flag a one-way door: a brain with no persona (every
	// API-key brain) could be switched off but never on, so an owner who turned it
	// off could not undo it.
	if enabled && !a.CredentialsPresent {
		return nil, errors.New("Complete this brain's sign-in before using it as a backup")
	}
	a.AllowFailover = enabled
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// Runtime observations update metadata only; credentials and primary binding are preserved.
func RecordProviderAccountQuotaWithDuration(owner, id string, dur time.Duration, resetStr string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	now := time.Now().UTC()
	if dur <= 0 {
		dur = 5 * time.Minute
	}
	retry := now.Add(dur)
	a.State = "quota_limited"
	a.VerifiedAt = nil
	a.LastCheckedAt = &now
	a.QuotaRetryAt = &retry
	if resetStr != "" {
		a.Message = fmt.Sprintf("Provider usage limit reached. Resets in %s.", resetStr)
	} else {
		a.Message = "Provider usage limit reached. This account is cooling down before another attempt."
	}
	return saveProviderAccount(a)
}

func RecordProviderAccountQuota(owner, id string) error {
	return RecordProviderAccountQuotaWithDuration(owner, id, 5*time.Minute, "")
}

func SetProviderAccountModelFallback(owner, id string, enabled bool) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy {
		return nil, errors.New("Private account required")
	}
	// A provider without a per-model catalog cannot resolve a fallback on its own,
	// so enabling the policy there requires a named model. Letting it through left
	// brains marked "switch model" with nowhere to switch, which only kept a
	// quota-limited brain in the pool.
	if enabled && a.FallbackModelID == "" && !BrainResolvesModelFallbackFromCatalog(a.ID, a.Provider) {
		return nil, errors.New("Choose a fallback model for this brain first")
	}
	a.AllowModelFallback = enabled
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// SetProviderAccountFallbackModel retains the primary model and its cooldown.
// Catalog membership is checked by the authenticated settings boundary.
func SetProviderAccountFallbackModel(owner, id, model string) (*ProviderAccount, error) {
	if len(model) > 200 || (model != "" && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`).MatchString(model)) {
		return nil, errors.New("Choose a valid fallback model")
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy || !a.CredentialsPresent || (model != "" && model == a.ModelID) {
		return nil, errors.New("Choose a connected account and a fallback different from its primary model")
	}
	a.FallbackModelID, a.AllowModelFallback = model, model != ""
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *ProviderAccount) ExecutionModelID() string {
	if a.RuntimeModelID != "" {
		return a.RuntimeModelID
	}
	return a.ModelID
}

// SetProviderAccountRouting records pricing for the selected gateway model and
// explicit permission to use metered models on that gateway automatically.
func SetProviderAccountRouting(owner, id string, freeModel *string, allowMetered *bool) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy || !strings.HasPrefix(a.ID, "byok_") || !a.CredentialsPresent {
		return nil, errors.New("Choose the active model of a connected API-key account")
	}
	if freeModel != nil {
		if *freeModel != "" && *freeModel != a.ModelID {
			return nil, errors.New("The selected model has changed")
		}
		a.FreeModelID = *freeModel
	}
	if allowMetered != nil {
		a.AllowMeteredRouting = *allowMetered
	}
	if err := saveProviderAccount(a); err != nil {
		return nil, errors.New("Could not save account routing settings")
	}
	return a, nil
}

// defaultProviderQuotaCooldown benches a route whose limit was observed
// without a stated reset. Thirty minutes mirrors Fural's usage-limit-exit
// cooldown: five minutes expired before the review ladder's next tick, so a
// fast-exiting exhausted brain was relaunched every cycle instead of being
// skipped until its window plausibly rolled over.
const defaultProviderQuotaCooldown = 30 * time.Minute

func RecordProviderModelQuota(owner, id, model string) error {
	return RecordProviderModelQuotaWithDuration(owner, id, model, defaultProviderQuotaCooldown)
}

// A quota reset belongs to the attempted route, not every model on its account.
// Empty model means only Auto/provider default; it cannot identify quota groups.
func RecordProviderModelQuotaWithDuration(owner, id, model string, duration time.Duration) error {
	if model != "" && !IsTextModel(model) {
		return errors.New("a supported text model or Auto is required")
	}
	if duration <= 0 {
		duration = defaultProviderQuotaCooldown
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	for key, until := range a.ModelCooldowns {
		if !time.Now().Before(until) {
			delete(a.ModelCooldowns, key)
		}
	}
	candidate := time.Now().Add(duration)
	if existing, ok := a.ModelCooldowns[model]; ok && existing.After(candidate) {
		// A proven limit window is never shortened by a later, weaker
		// observation — the same extend-only rule RecordProviderRouteStall
		// and the Auto-route recorder already apply. Without it the shortest
		// recording won and the exhausted route returned early.
		return saveProviderAccount(a)
	}
	a.ModelCooldowns[model] = candidate
	return saveProviderAccount(a)
}

// RecordProviderModelQualityFailure briefly demotes one model after its
// completed reply violates Cuan's response contract. This is not a
// quota or connection failure: other models on the account stay available, and
// the route remains a last resort while the cooldown is live.
func RecordProviderModelQualityFailure(owner, id, model string, duration time.Duration) error {
	model = NormalizeModelAlias(model)
	if model != "" && !IsTextModel(model) {
		return errors.New("a supported text model or Auto is required")
	}
	if duration <= 0 {
		duration = 10 * time.Minute
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	if a.ModelQualityCooldowns == nil {
		a.ModelQualityCooldowns = map[string]time.Time{}
	}
	now := time.Now()
	for key, until := range a.ModelQualityCooldowns {
		if !now.Before(until) {
			delete(a.ModelQualityCooldowns, key)
		}
	}
	candidate := now.Add(duration)
	if existing := a.ModelQualityCooldowns[model]; existing.After(candidate) {
		return saveProviderAccount(a)
	}
	a.ModelQualityCooldowns[model] = candidate
	return saveProviderAccount(a)
}

// A usage limit reported on an Auto route is evidence about the account itself,
// not about one named model: the provider refused the account's own default
// route. The empty ModelCooldowns key stays advisory (an unknown-route failure
// alone must never veto every model on a brain), so a confirmed Auto refusal
// also moves the account into its real reset window. Without this the same
// exhausted route was relaunched seconds later: three owner taps in six
// minutes, three doomed runs, and nothing on the board said why.
//
// The provider's stated reset time is honored as-is. Clamping it to 24h retried
// a confirmed multi-day exhaustion every morning, which is the same waste with
// a slower clock.
func RecordProviderAutoRouteQuotaWithDuration(owner, id string, duration time.Duration, resetStr string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	now := time.Now().UTC()
	if duration <= 0 {
		duration = defaultProviderQuotaCooldown
	}
	retry := now.Add(duration)
	// Only ever extend a live account-level window. A later observation from a
	// different route must not shorten the provider's own reset deadline, and
	// the message must keep describing the deadline that is actually enforced.
	keptEarlier := false
	if a.State == "quota_limited" && a.QuotaRetryAt != nil && a.QuotaRetryAt.After(retry) {
		retry = *a.QuotaRetryAt
		keptEarlier = true
	}
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	for key, until := range a.ModelCooldowns {
		if !now.Before(until) {
			delete(a.ModelCooldowns, key)
		}
	}
	a.ModelCooldowns[""] = retry
	a.State = "quota_limited"
	a.VerifiedAt = nil
	a.LastCheckedAt = &now
	a.QuotaRetryAt = &retry
	if keptEarlier && a.Message != "" {
		return saveProviderAccount(a)
	}
	if resetStr != "" {
		a.Message = fmt.Sprintf("Provider usage limit reached on the default route. Resets in %s.", resetStr)
	} else {
		a.Message = "Provider usage limit reached on the default route. This account is cooling down before another attempt."
	}
	return saveProviderAccount(a)
}

const providerAuthRequiredMessage = "Provider sign-in expired or was revoked. Please sign in again."

// RecordProviderAuthRequired marks an account login_required after the
// provider reports expired or revoked sign-in credentials during execution,
// keeping both task and inbox routing from relaunching the broken account.
func RecordProviderAuthRequired(owner, id, message string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = providerAuthRequiredMessage
	}
	now := time.Now().UTC()
	a.State = "login_required"
	a.AuthRequired = true
	a.VerifiedAt = nil
	a.LastCheckedAt = &now
	a.Message = msg
	// The sign-in is the problem now, not capacity: a leftover quota retry
	// made the drawer promise a "Next capacity check" for an account that
	// first needs to sign in again.
	a.QuotaRetryAt = nil
	delete(a.ModelCooldowns, "")
	return saveProviderAccount(a)
}

// RecordProviderRouteSuccess clears an account-level quota state after real
// inference succeeded on this account. A usage meter must never clear a live
// provider refusal (it measures a different quota dimension), but a turn that
// actually answered is stronger evidence than the meter: the account can
// serve. The success is scoped to the route that ran — when a named model
// answered while the Auto/default route is inside its provider reset window,
// the "" cooldown keeps that deadline so routing does not relaunch the refused
// default next turn; when Auto itself answered, its cooldown is stale and
// goes. Per-model cooldowns of other routes are untouched. Accounts not in
// quota_limited state are left completely alone (no write on the hot path).
func RecordProviderRouteSuccess(owner, id, model string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	model = NormalizeModelAlias(model)
	qualityCleared := false
	if a.ModelQualityCooldowns != nil {
		if _, ok := a.ModelQualityCooldowns[model]; ok {
			delete(a.ModelQualityCooldowns, model)
			qualityCleared = true
		}
	}
	if a.State != "quota_limited" {
		if qualityCleared {
			return saveProviderAccount(a)
		}
		return nil
	}
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	if model == "" {
		delete(a.ModelCooldowns, "")
		a.Message = "The provider default route answered successfully. Connection readiness has not been rechecked."
	} else {
		// Keep the Auto deadline: the default route was refused with a reset
		// window, and this named success says nothing about it.
		if a.QuotaRetryAt != nil && a.ModelCooldowns[""].Before(*a.QuotaRetryAt) {
			a.ModelCooldowns[""] = *a.QuotaRetryAt
		}
		a.Message = "A named model on this account answered successfully. The default (Auto) route remains in its provider reset window."
	}
	now := time.Now().UTC()
	a.State = "unknown"
	a.QuotaRetryAt = nil
	a.VerifiedAt = nil
	a.LastCheckedAt = &now
	return saveProviderAccount(a)
}

// RecordProviderRouteStall benches one route after an attempt stalled having
// produced no work output at all: the provider hung before doing any work,
// which is evidence about this route right now, not about the task. The
// cooldown is scoped to the attempted model (empty key for Auto) exactly like
// a quota cooldown, and it only ever extends a live window — a stall observed
// on one route must never shorten a provider reset recorded earlier for the
// same route. Callers record this only for zero-output stalls; a stall after
// real work earns no cooldown and resumes immediately.
func RecordProviderRouteStall(owner, id, model string, duration time.Duration) error {
	if duration <= 0 {
		duration = 5 * time.Minute
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	now := time.Now()
	candidate := now.Add(duration)
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	for key, until := range a.ModelCooldowns {
		if !now.Before(until) {
			delete(a.ModelCooldowns, key)
		}
	}
	if existing, ok := a.ModelCooldowns[model]; ok && existing.After(candidate) {
		return saveProviderAccount(a)
	}
	a.ModelCooldowns[model] = candidate
	return saveProviderAccount(a)
}

// A location failure applies to the selected route, not every model on an
// account. The empty key represents Auto/provider default. This is backoff,
// never a claim that provider eligibility will change when the timer expires.
func RecordProviderModelRestriction(owner, id, model string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return nil
	}
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	for key, until := range a.ModelCooldowns {
		if !time.Now().Before(until) {
			delete(a.ModelCooldowns, key)
		}
	}
	a.ModelCooldowns[model] = time.Now().Add(5 * time.Minute)
	return saveProviderAccount(a)
}

// UpdateProviderAccountSettings edits metadata only; credentials and bindings stay intact.
func UpdateProviderAccountSettings(owner, id, label, model string) (*ProviderAccount, error) {
	return UpdateProviderAccountModelSettings(context.Background(), owner, id, label, model, nil)
}

func UpdateProviderAccountModelSettings(ctx context.Context, owner, id, label, model string, effort *string) (*ProviderAccount, error) {
	label = strings.TrimSpace(label)
	model = strings.TrimSpace(model)
	if label == "" || len([]rune(label)) > 100 || strings.ContainsAny(label, "\r\n\x00") {
		return nil, errors.New("Enter a name of 1–100 characters")
	}
	if len(model) > 200 || (model != "" && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`).MatchString(model)) {
		return nil, errors.New("Enter a valid model ID or leave it empty for Auto")
	}
	if effort != nil && *effort != "" {
		account, err := GetProviderAccount(owner, id)
		if err != nil {
			return nil, err
		}
		if !account.IsCodexSubscription() || model == "" {
			return nil, errors.New("Choose a Codex subscription model before setting reasoning effort")
		}
		if model != account.ModelID || *effort != account.ReasoningEffort {
			models, err := ProviderAccountModels(ctx, owner, id)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(models, func(entry ModelInfo) bool {
				return entry.ID == model && slices.Contains(entry.SupportedReasoningEfforts, *effort)
			}) {
				return nil, errors.New("Choose a reasoning effort supported by this Codex model")
			}
		}
	}
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy {
		return nil, errors.New("Legacy connection settings are managed by the server")
	}
	if a.ModelID != model {
		a.ReasoningEffort = ""
		a.FreeModelID = ""
	}
	if effort != nil {
		a.ReasoningEffort = *effort
	}
	a.Label, a.ModelID = label, model
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// ownerSSHDirectory returns the machine's SSH directory when it actually holds a
// usable key. It deliberately reads the real user home, not a profile home: the
// owner's GitHub identity lives with the account that owns the host, and a bound
// task has to use it without receiving a copy of the private key.
func ownerSSHDirectory() string {
	base := ConfigHome()
	if base == "" {
		return ""
	}
	dir := filepath.Join(base, ".ssh")
	for _, name := range []string{"id_ed25519", "id_rsa"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return dir
		}
	}
	return ""
}
