package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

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

var providerModelIDRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

// SetProviderAccountFallbackModel retains the primary model and its cooldown.
// Catalog membership is checked by the authenticated settings boundary.
func SetProviderAccountFallbackModel(owner, id, model string) (*ProviderAccount, error) {
	if len(model) > 200 || (model != "" && !providerModelIDRegex.MatchString(model)) {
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

// RecordProviderUnavailable marks an account unavailable after the provider
// refuses the account standing (e.g. Antigravity eligibility refusal). Unlike
// RecordProviderAuthRequired, saved sign-in credentials remain valid.
func RecordProviderUnavailable(owner, id, message string) error {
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
		msg = AntigravityIneligibleMessage
	}
	now := time.Now().UTC()
	a.State = "unavailable"
	a.AuthRequired = false
	a.VerifiedAt = nil
	a.LastCheckedAt = &now
	a.Message = msg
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
	if len(model) > 200 || (model != "" && !providerModelIDRegex.MatchString(model)) {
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
