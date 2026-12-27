package agent

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
				// Preserve caller/runner PATH precedence (e.g. go-build-gate,
				// /usr/local/go/bin, ~/.local/go/bin). Prepend only the isolated
				// profile bin, and append missing system fallback directories so
				// an older /usr/bin tool never shadows a newer toolchain on PATH.
				if home != "" {
					localBin := filepath.Join(home, ".local", "bin")
					if !pathSet[localBin] {
						paths = append([]string{localBin}, paths...)
						pathSet[localBin] = true
					}
				}
				for _, cand := range []string{"/usr/local/bin", "/opt/cuan/bin", "/usr/bin", "/bin"} {
					if !pathSet[cand] {
						paths = append(paths, cand)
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
