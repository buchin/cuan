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
	ModelID            string               `json:"model_id,omitempty"`
	FallbackModelID    string               `json:"fallback_model_id,omitempty"`
	RuntimeModelID     string               `json:"-"`
	AllowModelFallback bool                 `json:"allow_model_fallback"`
	ModelCooldowns     map[string]time.Time `json:"model_cooldowns,omitempty"`
	AllowFailover      bool                 `json:"allow_failover"`
	QuotaRetryAt       *time.Time           `json:"quota_retry_at,omitempty"`
	AgentID            string               `json:"agent_id,omitempty"`
	ConnectionID       string               `json:"connection_id,omitempty"`
	ID                 string               `json:"id"`
	OwnerID            string               `json:"-"`
	Label              string               `json:"label"`
	Email              string               `json:"email,omitempty"`
	Provider           string               `json:"provider"`
	Legacy             bool                 `json:"legacy"`
	CredentialsPresent bool                 `json:"credentials_present"`
	State              string               `json:"state"`
	Message            string               `json:"message,omitempty"`
	LastCheckedAt      *time.Time           `json:"last_checked_at,omitempty"`
	VerifiedAt         *time.Time           `json:"verified_at,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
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
	a := &ProviderAccount{ID: "acct_" + hex.EncodeToString(nonce[:]), OwnerID: owner, Label: label, Provider: "agy", State: "login_required", CreatedAt: time.Now().UTC()}
	dir, _ := accountDirectory(a.ID)
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(accountRoot(), 0700); err != nil {
		return nil, err
	}
	if err := saveProviderAccount(a); err != nil {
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
	if strings.HasPrefix(a.ID, "byok_") {
		pType := strings.TrimPrefix(a.ID, "byok_")
		cfg := DefaultAIProviderStore().GetConfig(pType)
		if a.ModelID != "" {
			cfg.DefaultModel = a.ModelID
		}
		_ = DefaultAIProviderStore().SaveConfig(cfg)
	}
	data, err := json.Marshal(storedProviderAccount{ProviderAccount: *a, Owner: a.OwnerID})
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

// EnsureBYOKProviderAccount materializes the account record for an API-key
// brain (e.g. byok_opencode). The provider store already holds the credential;
// this record is what lets the brain keep its label, model and agent binding
// across restarts instead of being reconstructed with a default label.
func EnsureBYOKProviderAccount(owner, providerType, label, model string) (*ProviderAccount, error) {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	if owner == "" || pType == "" {
		return nil, errors.New("an owner and provider are required")
	}
	id := "byok_" + pType
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	if existing, err := GetProviderAccount(owner, id); err == nil && existing != nil && !existing.Legacy {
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
	a := &ProviderAccount{
		ID:                 id,
		OwnerID:            owner,
		Label:              defaultProviderName(pType),
		Provider:           pType,
		ModelID:            model,
		CredentialsPresent: true,
		State:              "verified",
		CreatedAt:          time.Now().UTC(),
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
			if isBYOKProviderConfigured(pType) {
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
	if a.Provider == "agy" || a.Provider == "antigravity" || (a.Provider == "google" && !strings.HasPrefix(a.ID, "byok_")) {
		if a.Email == "" {
			a.Email = extractAccountEmail(filepath.Join(dir, "home"))
		}
		a.CredentialsPresent = IsAntigravityLoggedInInDir(filepath.Join(dir, "home"))
		if !a.CredentialsPresent {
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
			a.CredentialsPresent = IsCommandCodeLoggedInInDir(accountHome)
		}
		if !a.CredentialsPresent {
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
	} else {
		// Non-Google / BYOK providers (OpenAI, Claude, DeepSeek, Groq, Ollama, etc.)
		key, _ := DefaultAIProviderStore().GetDecryptedAPIKey(a.Provider)
		a.CredentialsPresent = isBYOKProviderConfigured(a.Provider) || key != ""
		if !a.CredentialsPresent {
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
				result = append(result, a)
				seenIDs[a.ID] = true
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	// Also discover configured BYOK providers in AIProviderStore
	if owner != "" {
		for _, pType := range []string{ProviderOpenAI, ProviderAnthropic, "google", ProviderDeepSeek, ProviderGroq, ProviderOpenRouter, ProviderOllama, ProviderGrok, ProviderOpenCode, ProviderCommandCode} {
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
	if _, err := GetProviderAccount(owner, id); err != nil {
		return err
	}
	if strings.HasPrefix(id, "byok_") {
		pType := strings.TrimPrefix(id, "byok_")
		cfg := DefaultAIProviderStore().GetConfig(pType)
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
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local", "share"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "GEMINI_CLI_HOME="+home, "ANTIGRAVITY_CONFIG_DIR="+AntigravityConfigDirPath(home), "ANTIGRAVITY_TOKEN_PATH="+AntigravityCredentialsFilePath(home), "SSH_CONNECTION=127.0.0.1 22 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 22 22", "SSH_TTY=/dev/pts/0", "TERM=xterm-256color", "CI=", "DBUS_SESSION_BUS_ADDRESS=", "GNOME_KEYRING_CONTROL=")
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
	// Existing credentials are never overwritten by a fresh login request.
	if id == "legacy" || IsAntigravityLoggedInInDir(home) {
		return nil, errors.New("This account already has credentials. Add a new account for a different sign-in.")
	}
	return startAntigravityAuthSession(ctx, home, owner, id)
}

func SubmitProviderAccountAuth(owner, id, session, code string, acceptTerms ...bool) error {
	if _, err := GetProviderAccount(owner, id); err != nil {
		return err
	}
	return submitAntigravityAuthCode(session, code, owner, id, acceptTerms...)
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

func VerifyProviderAccount(ctx context.Context, owner, id string) (*ProviderAccount, error) {
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	home, err := ProviderAccountHome(owner, id)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(a.Provider, ProviderCommandCode) {
		// A CommandCode brain verifies against its own HOME: the CLI sign-in and
		// the model catalog both come from there, so the Google profile probe
		// above would always fail and mark a working brain unavailable.
		return verifyCommandCodeAccount(a, owner, home)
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
		} else if errors.Is(probeErr, context.DeadlineExceeded) {
			// A bounded readiness probe is not proof that saved credentials or
			// the provider are unavailable. Let an actual work attempt decide.
			a.State = "unknown"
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

// Backup participation is an explicit owner choice. Primary account binding never changes.
func SetProviderAccountFailover(owner, id string, enabled bool) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if a.Legacy || (enabled && (!a.CredentialsPresent || a.AgentID == "" || a.ConnectionID == "")) {
		return nil, errors.New("Only connected private accounts can be used as backups")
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
func RecordProviderModelQuota(owner, id, model string) error {
	return RecordProviderModelQuotaWithDuration(owner, id, model, 5*time.Minute)
}

// A quota reset belongs to the attempted route, not every model on its account.
// Empty model means only Auto/provider default; it cannot identify quota groups.
func RecordProviderModelQuotaWithDuration(owner, id, model string, duration time.Duration) error {
	if model != "" && !IsTextModel(model) {
		return errors.New("a supported text model or Auto is required")
	}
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
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	for key, until := range a.ModelCooldowns {
		if !time.Now().Before(until) {
			delete(a.ModelCooldowns, key)
		}
	}
	a.ModelCooldowns[model] = time.Now().Add(duration)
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
	label = strings.TrimSpace(label)
	model = strings.TrimSpace(model)
	if label == "" || len([]rune(label)) > 100 || strings.ContainsAny(label, "\r\n\x00") {
		return nil, errors.New("Enter a name of 1–100 characters")
	}
	if len(model) > 200 || (model != "" && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`).MatchString(model)) {
		return nil, errors.New("Enter a valid model ID or leave it empty for Auto")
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
	a.Label, a.ModelID = label, model
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}
