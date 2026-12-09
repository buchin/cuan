package agent

import (
	"context"
	"errors"
	"hash/crc32"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var brainCursor atomic.Uint64
var ErrBrainCapacity = errors.New("AI capacity is temporarily full. Your work is saved and waiting for capacity.")

// LeaseHealthyBrain selects only explicitly connected profiles owned by this user.
// Cross-process leases prevent oversubscribing a brain; cooldowns prevent repeatedly
// routing to an exhausted account. Identity and conversation stay in Cuan.
func LeaseHealthyBrain(owner string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	return leaseHealthyBrain(owner, excluded, TryLeaseProviderAccount, requiresVision...)
}

func LeaseHealthyBrainForTask(owner string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	return leaseHealthyBrain(owner, excluded, TryLeaseProviderAccountForTask, requiresVision...)
}

// LeaseSpecificBrain leases a specific provider account if it exists and is healthy.
func LeaseSpecificBrain(owner, accountID string) (string, *ProviderAccount, func(), error) {
	if owner == "" || accountID == "" {
		return "", nil, nil, ErrBrainCapacity
	}
	p, err := GetProviderAccount(owner, accountID)
	if err != nil || p == nil {
		return "", nil, nil, err
	}
	release, err := TryLeaseProviderAccountForTask(owner, p.ID)
	if err != nil {
		return "", nil, nil, err
	}
	home, err := ProviderAccountHome(owner, p.ID)
	if err != nil {
		release()
		return "", nil, nil, err
	}
	return home, p, release, nil
}

// LeaseHealthyBrainForProject leases a consistent brain profile for a project to ensure account stickiness
// across project terminal sessions rather than rotating accounts randomly on each reconnect or spawn.
func LeaseHealthyBrainForProject(owner, projectID string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	return LeaseHealthyBrainForProjectWithOffset(owner, projectID, 0, excluded, requiresVision...)
}

// LeaseHealthyBrainForProjectWithOffset leases a healthy brain profile for a project starting from
// a deterministic hash plus an explicit rotation offset.
func LeaseHealthyBrainForProjectWithOffset(owner, projectID string, offset int, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	if owner == "" {
		return "", nil, nil, ErrBrainCapacity
	}
	profiles, err := ListProviderAccounts(owner)
	if err != nil || len(profiles) == 0 {
		return "", nil, nil, ErrBrainCapacity
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })
	var seed uint32
	if strings.TrimSpace(projectID) != "" {
		seed = crc32.ChecksumIEEE([]byte(strings.TrimSpace(projectID)))
	}
	if offset < 0 {
		offset = 0
	}
	start := (int(seed) + offset) % len(profiles)
	return leaseHealthyBrainWithStart(owner, profiles, start, excluded, TryLeaseProviderAccountForTask, requiresVision...)
}

func leaseHealthyBrain(owner string, excluded map[string]bool, lease func(string, string) (func(), error), requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	if owner == "" {
		return "", nil, nil, ErrBrainCapacity
	}
	profiles, err := ListProviderAccounts(owner)
	if err != nil {
		return "", nil, nil, ErrBrainCapacity
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ID < profiles[j].ID })
	if len(profiles) == 0 {
		return "", nil, nil, ErrBrainCapacity
	}
	start := int(brainCursor.Add(1)-1) % len(profiles)
	return leaseHealthyBrainWithStart(owner, profiles, start, excluded, lease, requiresVision...)
}

func leaseHealthyBrainWithStart(owner string, profiles []*ProviderAccount, start int, excluded map[string]bool, lease func(string, string) (func(), error), requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	// Try every preferred-model route before any explicitly configured fallback.
	// A quota failure excludes a model route, not all models on that account.
	for tier := 0; tier < 2; tier++ {
		for i := 0; i < len(profiles); i++ {
			p := profiles[(start+i)%len(profiles)]
			if p.Legacy || p.Provider == "" {
				continue
			}
			model := p.ModelID
			if tier == 1 {
				if !p.AllowModelFallback {
					continue
				}
				if p.FallbackModelID != "" && p.FallbackModelID != p.ModelID {
					model = p.FallbackModelID
				} else if p.Provider == "agy" || p.Provider == "antigravity" || (p.Provider == "google" && !strings.HasPrefix(p.ID, "byok_")) {
					catalog, ok := nativeAccountModelCatalog(context.Background(), owner, p.ID)
					if !ok {
						continue
					}
					found := ""
					candidates := make([]string, 0, len(catalog))
					for candidate := range catalog {
						candidates = append(candidates, candidate)
					}
					// Iterating the map directly made the chosen fallback random per
					// call, so two turns on the same brain could run different tiers.
					SortModelsForUse(candidates)
					for _, candidate := range candidates {
						normCand := NormalizeModelAlias(candidate)
						if candidate == p.ModelID || normCand == NormalizeModelAlias(p.ModelID) {
							continue
						}
						if time.Now().Before(p.ModelCooldowns[candidate]) || time.Now().Before(p.ModelCooldowns[normCand]) {
							continue
						}
						if len(requiresVision) > 0 && requiresVision[0] && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, candidate) && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normCand) {
							continue
						}
						found = candidate
						break
					}
					if found == "" {
						continue
					}
					model = found
				} else {
					continue
				}
			}
			normModel := NormalizeModelAlias(model)
			if p.Legacy || excluded[p.ID] || excluded[BrainRouteKey(p.ID, model)] || excluded[BrainRouteKey(p.ID, normModel)] || !p.CredentialsPresent || p.State == "login_required" || p.State == "unavailable" || p.State == "setup_incomplete" {
				continue
			}
			// Ask the same question every other path asks, so a brain is never
			// skipped because its provider is missing from a name-inference chain.
			if len(requiresVision) > 0 && requiresVision[0] && model != "" && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, model) && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normModel) {
				continue
			}
			if p.State == "quota_limited" && !p.AllowModelFallback && (p.QuotaRetryAt == nil || time.Now().Before(*p.QuotaRetryAt)) {
				continue
			}
			if time.Now().Before(p.ModelCooldowns[model]) || time.Now().Before(p.ModelCooldowns[normModel]) {
				continue
			}
			if tier == 1 && (p.Provider == "agy" || p.Provider == "antigravity" || (p.Provider == "google" && !strings.HasPrefix(p.ID, "byok_"))) {
				// Discover supported IDs, never infer runnable models from quota labels.
				catalog, ok := nativeAccountModelCatalog(context.Background(), owner, p.ID)
				if !ok || (!catalog[model] && !catalog[normModel]) {
					continue
				}
				if !catalog[model] && catalog[normModel] {
					model = normModel
				}
			}
			release, err := lease(owner, p.ID)
			if err != nil {
				continue
			}
			current, err := GetProviderAccount(owner, p.ID)
			if err != nil || !current.CredentialsPresent || current.State == "quota_limited" || current.State == "unavailable" || current.State == "login_required" || current.State == "setup_incomplete" || time.Now().Before(current.ModelCooldowns[model]) || time.Now().Before(current.ModelCooldowns[normModel]) {
				release()
				continue
			}
			if tier == 0 && current.ModelID != model && current.ModelID != normModel {
				release()
				continue
			}
			if tier == 1 && (!current.AllowModelFallback || current.ModelID == model) {
				release()
				continue
			}
			if tier == 1 && current.FallbackModelID != "" && current.FallbackModelID != current.ModelID && current.FallbackModelID != model && NormalizeModelAlias(current.FallbackModelID) != normModel {
				release()
				continue
			}
			home, err := ProviderAccountHome(owner, p.ID)
			if err != nil {
				release()
				continue
			}
			if p.Provider == "agy" || p.Provider == "antigravity" || (p.Provider == "google" && !strings.HasPrefix(p.ID, "byok_")) {
				if !IsAntigravityLoggedInInDir(home) {
					release()
					continue
				}
			}
			// The selected preference is immutable; only this lease chooses fallback.
			current.RuntimeModelID = model
			return home, current, release, nil
		}
	}
	return "", nil, nil, ErrBrainCapacity
}

// BrainRouteKey keeps a failed model from suppressing another permitted model
// on the same account. Account-only exclusions remain supported for callers.
func BrainRouteKey(account, model string) string { return account + "\x00" + model }

// EarliestHealthyBrainRetryAt reports whether any capable brain route is
// immediately available for owner, or the earliest known cooldown reset time.
func EarliestHealthyBrainRetryAt(owner string, requiresVision ...bool) (time.Time, bool) {
	now := time.Now().UTC()
	if owner == "" {
		return now.Add(5 * time.Minute), false
	}
	profiles, err := ListProviderAccounts(owner)
	if err != nil || len(profiles) == 0 {
		return now.Add(5 * time.Minute), false
	}
	needVision := len(requiresVision) > 0 && requiresVision[0]
	var earliest time.Time
	for _, p := range profiles {
		if p == nil || p.Legacy || p.Provider == "" || !p.CredentialsPresent || p.State == "login_required" || p.State == "unavailable" || p.State == "setup_incomplete" {
			continue
		}
		model := p.ModelID
		normModel := NormalizeModelAlias(model)
		if needVision && model != "" && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, model) && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normModel) {
			continue
		}
		accountBlocked := p.State == "quota_limited" && !p.AllowModelFallback && (p.QuotaRetryAt == nil || now.Before(*p.QuotaRetryAt))
		modelBlocked := now.Before(p.ModelCooldowns[model]) || now.Before(p.ModelCooldowns[normModel])
		if !accountBlocked && !modelBlocked {
			return now, true
		}
		var candidate time.Time
		if accountBlocked && p.QuotaRetryAt != nil {
			candidate = p.QuotaRetryAt.UTC()
		}
		for _, m := range []string{model, normModel} {
			if m == "" {
				continue
			}
			if until := p.ModelCooldowns[m]; until.After(now) && (candidate.IsZero() || until.After(candidate)) {
				candidate = until.UTC()
			}
		}
		if candidate.After(now) && (earliest.IsZero() || candidate.Before(earliest)) {
			earliest = candidate
		}
	}
	if earliest.IsZero() {
		return now.Add(5 * time.Minute), false
	}
	return earliest, false
}
