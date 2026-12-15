package agent

import "time"

// liveProviderRefusal reports an explicit account-level quota refusal whose
// provider reset deadline has not passed. Per-model usage percentages can still
// read 100% because they describe a different quota dimension (observed:
// Antigravity reports 100% for every model while real inference returns
// "Individual quota reached"). Only a real inference (verify) or the stated
// deadline may clear it; otherwise the pool re-admits an account that fails
// every turn.
func liveProviderRefusal(a *ProviderAccount, now time.Time) bool {
	return a != nil && a.State == "quota_limited" && a.QuotaRetryAt != nil && now.Before(*a.QuotaRetryAt)
}

// ReconcileSelectedModelQuota applies fresh provider capacity evidence to an
// older, unscoped account cooldown. It does not certify login or runnable models.
func ReconcileSelectedModelQuota(owner, id string, usage AccountModelUsage) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if a.Legacy || !a.CredentialsPresent || a.State != "quota_limited" || a.ModelID == "" ||
		a.QuotaRetryAt == nil || a.LastCheckedAt == nil || !now.Before(*a.QuotaRetryAt) ||
		!usage.Available || usage.CheckedAt.IsZero() || !usage.CheckedAt.After(*a.LastCheckedAt) ||
		now.Sub(usage.CheckedAt) > time.Minute || usage.CheckedAt.After(now.Add(5*time.Second)) ||
		now.Before(a.ModelCooldowns[a.ModelID]) {
		return a, nil
	}
	available := false
	for _, model := range usage.Models {
		if (model.Model == a.ModelID || NormalizeModelAlias(model.Model) == NormalizeModelAlias(a.ModelID)) && model.Remaining > 0 {
			available = true
			break
		}
	}
	if !available {
		return a, nil
	}
	// The original failed route is unknown. Keep its deadline on Auto rather
	// than guessing Gemini/Claude quota groups or discarding the observation.
	if a.ModelCooldowns == nil {
		a.ModelCooldowns = map[string]time.Time{}
	}
	if a.ModelCooldowns[""].Before(*a.QuotaRetryAt) {
		a.ModelCooldowns[""] = *a.QuotaRetryAt
	}
	a.State = "unknown"
	a.QuotaRetryAt = nil
	a.VerifiedAt = nil
	a.LastCheckedAt = &usage.CheckedAt
	a.Message = "Selected model has available quota. Connection readiness has not been rechecked."
	if err := saveProviderAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// ReconcileQuotaLimitedFromUsage clears a stale account-level quota_limited
// state when fresh provider usage proves capacity has returned. For an explicit
// selected model it delegates to ReconcileSelectedModelQuota (preserving any
// historical Auto cooldown). For an Auto (empty ModelID) account, it reconciles
// only when fresh usage is available, has at least one text model with positive
// remaining quota, and reports zero exhausted text models.
func ReconcileQuotaLimitedFromUsage(owner, id string, usage AccountModelUsage) (*ProviderAccount, error) {
	accountProfileMu.Lock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		accountProfileMu.Unlock()
		return nil, err
	}
	now := time.Now().UTC()
	if a.ModelID != "" && a.QuotaRetryAt != nil && now.Before(*a.QuotaRetryAt) {
		accountProfileMu.Unlock()
		return ReconcileSelectedModelQuota(owner, id, usage)
	}
	// An Auto account's refusal is account-level: the provider rejected its own
	// default route with an explicit reset deadline. Per-model usage can still
	// read 100% because it measures another quota dimension, so it must not
	// re-admit an account that real inference fails on until the deadline.
	if a.ModelID == "" && liveProviderRefusal(a, now) {
		accountProfileMu.Unlock()
		return a, nil
	}
	if a.Legacy || !a.CredentialsPresent || a.State != "quota_limited" ||
		!usage.Available || usage.CheckedAt.IsZero() ||
		(a.LastCheckedAt != nil && !usage.CheckedAt.After(*a.LastCheckedAt)) ||
		now.Sub(usage.CheckedAt) > time.Minute || usage.CheckedAt.After(now.Add(5*time.Second)) {
		accountProfileMu.Unlock()
		return a, nil
	}
	if a.ModelID != "" {
		if now.Before(a.ModelCooldowns[a.ModelID]) {
			accountProfileMu.Unlock()
			return a, nil
		}
		available := false
		for _, model := range usage.Models {
			if (model.Model == a.ModelID || NormalizeModelAlias(model.Model) == NormalizeModelAlias(a.ModelID)) && model.Remaining > 0 {
				available = true
				break
			}
		}
		if !available {
			accountProfileMu.Unlock()
			return a, nil
		}
	} else {
		positive := 0
		exhausted := 0
		for _, model := range usage.Models {
			if !IsTextModel(model.Model) {
				continue
			}
			if model.Remaining > 0 {
				positive++
			} else if model.Remaining == 0 {
				exhausted++
			}
		}
		if positive == 0 || exhausted > 0 {
			accountProfileMu.Unlock()
			return a, nil
		}
		delete(a.ModelCooldowns, "")
	}
	a.State = "unknown"
	a.QuotaRetryAt = nil
	a.VerifiedAt = nil
	a.LastCheckedAt = &usage.CheckedAt
	a.Message = "Provider quota is available. Connection readiness has not been rechecked."
	if err := saveProviderAccount(a); err != nil {
		accountProfileMu.Unlock()
		return nil, err
	}
	accountProfileMu.Unlock()
	return a, nil
}
