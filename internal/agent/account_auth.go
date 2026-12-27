package agent

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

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
			a.Email = lookupGoogleAccountEmail(ctx, home, &http.Client{Timeout: 15 * time.Second})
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
