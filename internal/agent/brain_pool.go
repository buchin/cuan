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

func init() {
	// Avoid always restarting at alphabetical account index 0 after a runner
	// restart or deploy.
	brainCursor.Store(uint64(time.Now().UnixNano()))
}
var ErrBrainCapacity = errors.New("AI capacity is temporarily full. Your work is saved and waiting for capacity.")

// LeaseHealthyBrain selects only explicitly connected profiles owned by this user.
// Cross-process leases prevent oversubscribing a brain; cooldowns prevent repeatedly
// routing to an exhausted account. Identity and conversation stay in Cuan.
func LeaseHealthyBrain(owner string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	return leaseHealthyBrain(owner, excluded, TryLeaseProviderAccount, false, requiresVision...)
}

func LeaseHealthyBrainForTask(owner string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	return leaseHealthyBrain(owner, excluded, TryLeaseProviderAccountForTask, true, requiresVision...)
}

// LeaseHealthyBrainForTaskFailover leases only from accounts the owner allowed
// to act as backups (AllowFailover). A task pinned to one brain may continue
// on another provider's brain only through this lease: the pinned account's
// own AllowFailover choice is the owner's consent, and accounts that never
// opted in are never borrowed silently. Health, cooldown and vision filtering
// are exactly the healthy pool's.
func LeaseHealthyBrainForTaskFailover(owner string, excluded map[string]bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	if owner == "" {
		return "", nil, nil, ErrBrainCapacity
	}
	profiles, err := ListProviderAccounts(owner)
	if err != nil {
		return "", nil, nil, ErrBrainCapacity
	}
	eligible := make([]*ProviderAccount, 0, len(profiles))
	for _, p := range profiles {
		if p == nil || p.Legacy || !p.AllowFailover {
			continue
		}
		eligible = append(eligible, p)
	}
	if len(eligible) == 0 {
		return "", nil, nil, ErrBrainCapacity
	}
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].ID < eligible[j].ID })
	return leaseHealthyBrainWithStart(owner, eligible, brainCursor.Add(1)-1, excluded, TryLeaseProviderAccountForTask, true, requiresVision...)
}

// HasHealthyFailoverBrain reports whether some account other than excludeID
// may act as a backup right now: opted in via AllowFailover, credentials
// present, not signed out/unavailable, and neither its account quota window
// nor the executing route's cooldown is live. It mirrors the healthy pool's
// admission predicates so launch requeue timing and runner leasing agree on
// whether a failover continuation can start immediately.
func HasHealthyFailoverBrain(owner string, excludeID string, requiresVision ...bool) bool {
	if owner == "" {
		return false
	}
	profiles, err := ListProviderAccounts(owner)
	if err != nil {
		return false
	}
	now := time.Now()
	needVision := len(requiresVision) > 0 && requiresVision[0]
	for _, p := range profiles {
		if p == nil || p.Legacy || p.Provider == "" || p.ID == excludeID || !p.AllowFailover || !p.CredentialsPresent {
			continue
		}
		if p.State == "login_required" || p.State == "unavailable" || p.State == "setup_incomplete" {
			continue
		}
		model := p.ModelID
		if !p.AllowsAutomaticModel(model) {
			continue
		}
		normModel := NormalizeModelAlias(model)
		if needVision && model != "" && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, model) && !AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normModel) {
			continue
		}
		if p.State == "quota_limited" && !p.AllowModelFallback && (p.QuotaRetryAt == nil || now.Before(*p.QuotaRetryAt)) {
			continue
		}
		if now.Before(p.ModelCooldowns[model]) || now.Before(p.ModelCooldowns[normModel]) {
			continue
		}
		if model == "" && now.Before(p.ModelCooldowns[""]) {
			continue
		}
		return true
	}
	return false
}

// specificBrainRouteBlocked reports whether a specifically leased brain must
// refuse this lease: no credentials, an unhealthy account state, a live
// account quota window, or a cooldown still running on the route that would
// execute. LeaseSpecificBrain's contract has always said "healthy", but it
// checked nothing: a brain pinned to a task was relaunched seconds after its
// own quota refusal or zero-output stall recorded a cooldown, because the
// pinned lease path never read the cooldown the healthy pool path honours.
// Legacy singleton accounts keep the old behaviour — they carry no route
// cooldowns to honour.
func specificBrainRouteBlocked(p *ProviderAccount) bool {
	if p == nil || p.Legacy {
		return false
	}
	if !p.CredentialsPresent || p.State == "login_required" || p.State == "unavailable" || p.State == "setup_incomplete" {
		return true
	}
	now := time.Now()
	if p.State == "quota_limited" && (p.QuotaRetryAt == nil || now.Before(*p.QuotaRetryAt)) {
		return true
	}
	model := p.ExecutionModelID()
	if now.Before(p.ModelCooldowns[model]) || now.Before(p.ModelCooldowns[NormalizeModelAlias(model)]) {
		return true
	}
	// An Auto route executes under the empty key; its stall/quota cooldowns
	// land there and nowhere else.
	if model == "" && now.Before(p.ModelCooldowns[""]) {
		return true
	}
	return false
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
	if specificBrainRouteBlocked(p) {
		return "", nil, nil, ErrBrainCapacity
	}
	release, err := TryLeaseProviderAccountForTask(owner, p.ID)
	if err != nil {
		return "", nil, nil, err
	}
	// A cooldown recorded by another process between the read above and the
	// lease must still refuse the lease, mirroring the healthy pool's
	// post-lease recheck.
	if current, err := GetProviderAccount(owner, p.ID); err != nil || specificBrainRouteBlocked(current) {
		release()
		return "", nil, nil, ErrBrainCapacity
	} else {
		p = current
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
	return leaseHealthyBrainWithStart(owner, profiles, uint64(seed)+uint64(offset), excluded, TryLeaseProviderAccountForTask, true, requiresVision...)
}

func leaseHealthyBrain(owner string, excluded map[string]bool, lease func(string, string) (func(), error), ranked bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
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
	return leaseHealthyBrainWithStart(owner, profiles, brainCursor.Add(1)-1, excluded, lease, ranked, requiresVision...)
}

// catalogFallbackCandidates orders one account's catalog for tier-1 fallback
// selection. This mirrors the chat route builder's enumeration
// (inbox_failover.go) and extends it with the lesson of 2026-12-12: a
// subscription catalog can hold a hundred paid ids ahead of its ":free"
// entries alphabetically, and a fallback that runs precisely because the
// pinned routes are gone must not silently jump to paid capacity —
// production leased claude-opus-4-7 (alphabetically first vision id, outside
// the account's plan) and every attempt hung at "Elaborating…" for the full
// stall window while flash-class vision models sat later in the same list.
//
// Buckets, each internally in SortModelsForUse order:
//  0. provider-hosted free ids (":free" & friends)
//  1. the provider's own defaults (IsDefault) — the models the plan is
//     known to serve out of the box
//  2. flash/fast-class ids — the cheap, fast tier a fallback should reach
//     for before frontier models
//  3. everything else
func catalogFallbackCandidates(models []ModelInfo) []string {
	ids := make([]string, 0, len(models))
	isDefault := make(map[string]bool, len(models))
	for _, m := range models {
		if m.ID != "" {
			ids = append(ids, m.ID)
			isDefault[m.ID] = m.IsDefault
		}
	}
	SortModelsForUse(ids)
	bucketOf := func(id string) int {
		switch {
		case IsFreeModelID(id):
			return 0
		case isDefault[id]:
			return 1
		case isFlashClassModelID(id):
			return 2
		default:
			return 3
		}
	}
	buckets := make([][]string, 4)
	for _, id := range ids {
		b := bucketOf(id)
		buckets[b] = append(buckets[b], id)
	}
	out := ids[:0]
	for _, bucket := range buckets {
		out = append(out, bucket...)
	}
	return out
}

// isFlashClassModelID reports whether a catalog id names a provider's fast /
// cheap tier (flash, fast, mini, lite/light, small, haiku). Fallback
// discovery prefers these over frontier ids: they are the models a plan
// most likely serves, and a fallback exists to keep work moving, not to
// upgrade it.
func isFlashClassModelID(id string) bool {
	lower := strings.ToLower(id)
	for _, marker := range []string{"flash", "fast", "mini", "lite", "light", "small", "haiku"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// pickCatalogFallbackModel chooses the first catalog model this account may
// run as a tier-1 fallback: not the primary, not retired, not cooling, and
// vision-capable when the request needs vision. Vision is asked of the
// catalog entry first and of AccountModelReadsImages second, so a gateway
// model whose endpoint declares image input is not skipped for lacking a
// name signal — the same failure AccountModelReadsImages exists to close.
func pickCatalogFallbackModel(owner string, p *ProviderAccount, models []ModelInfo, needsVision bool) string {
	if p == nil {
		return ""
	}
	byID := make(map[string]ModelInfo, len(models))
	for _, m := range models {
		byID[m.ID] = m
		byID[NormalizeModelAlias(m.ID)] = m
	}
	for _, candidate := range catalogFallbackCandidates(models) {
		normCand := NormalizeModelAlias(candidate)
		if candidate == p.ModelID || normCand == NormalizeModelAlias(p.ModelID) || IsRetiredModelID(candidate) {
			continue
		}
		if time.Now().Before(p.ModelCooldowns[candidate]) || time.Now().Before(p.ModelCooldowns[normCand]) {
			continue
		}
		if needsVision {
			m := byID[candidate]
			if !m.SupportsVision && !m.Capabilities.Vision && !m.Capabilities.SupportsVision &&
				!AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, candidate) &&
				!AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normCand) {
				continue
			}
		}
		return candidate
	}
	return ""
}

// catalogFallbackModel loads the account's live catalog and picks a tier-1
// fallback from it. Discovery failure is not a credential failure: the
// caller simply keeps the configured-fallback behaviour.
func catalogFallbackModel(owner string, p *ProviderAccount, needsVision bool) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := ProviderAccountModels(ctx, owner, p.ID)
	if err != nil || len(models) == 0 {
		return ""
	}
	return pickCatalogFallbackModel(owner, p, models, needsVision)
}

func leaseHealthyBrainWithStart(owner string, profiles []*ProviderAccount, seed uint64, excluded map[string]bool, lease func(string, string) (func(), error), ranked bool, requiresVision ...bool) (string, *ProviderAccount, func(), error) {
	// Try every preferred-model route before any explicitly configured fallback.
	// A quota failure excludes a model route, not all models on that account.
	// Configured fallbacks (tier 1) outrank catalog discovery (tier 2) across
	// ALL accounts: an owner-configured fallback is a deliberate route, while
	// a catalog guess may name a paid model outside the plan that hangs until
	// the stall watchdog benches it — production 2026-12-12 burned a full
	// 7-minute stall on a paywalled CommandCode catalog pick while the
	// owner's own BYOK vision fallback sat unconfigured/unreached.
	// Auto-selection only: subscription accounts provably on the last few
	// percent of their binding quota window are deferred behind every
	// non-low candidate across all passes and providers, and lease only
	// when nothing else can serve (see subscription_quota.go). The earlier
	// within-pass partition let a 0% priority-0 subscription brain beat a
	// healthy priority-1 free brain on every terminal rotation
	// (production 2026-12-15). Explicit pins never reach this function, and
	// explicit user picks inside terminal handlers lease through
	// LeaseSpecificBrain instead.
	lowQuota, remainingQuota := subscriptionQuotaSnapshot(owner, profiles, excluded)
	type routePass struct {
		tier, priority int
		// includeLow marks the second round of passes, reached only when
		// the first round found nothing leasable among non-low candidates.
		includeLow bool
	}
	basePasses := []routePass{{0, -1, true}, {1, -1, true}, {2, -1, true}}
	if ranked {
		// Saved subscription models and explicit fallbacks come first. Discovery
		// follows known free routes. An API-key model with unknown cost needs
		// billing permission and must be one of the account's saved choices.
		basePasses = []routePass{{0, 0, true}, {1, 0, true}, {0, 1, true}, {1, 1, true}, {2, -1, true}, {0, 2, true}, {1, 2, true}}
	}
	passes := make([]routePass, 0, len(basePasses)*2)
	if len(lowQuota) > 0 {
		for _, pass := range basePasses {
			pass.includeLow = false
			passes = append(passes, pass)
		}
	}
	passes = append(passes, basePasses...)
	for _, pass := range passes {
		tier := pass.tier
		group := make([]*ProviderAccount, 0, len(profiles))
		for _, p := range profiles {
			model := p.ModelID
			if tier == 1 {
				model = p.FallbackModelID
			}
			if pass.priority < 0 || (p.ModelRoutePriority(model, false) == pass.priority && p.AllowsAutomaticModel(model)) {
				group = append(group, p)
			}
		}
		if len(group) > 0 {
			rotated := make([]*ProviderAccount, len(group))
			for i := range group {
				rotated[i] = group[(int(seed%uint64(len(group)))+i)%len(group)]
			}
			// Prefer healthier 20% quota bands while preserving round-robin
			// order among accounts in the same band (or with unknown quota).
			if len(remainingQuota) > 0 && len(rotated) > 1 {
				sort.SliceStable(rotated, func(i, j int) bool {
					return subscriptionQuotaBucket(remainingQuota, rotated[i].ID) > subscriptionQuotaBucket(remainingQuota, rotated[j].ID)
				})
			}
			group = rotated
		}
		for _, p := range group {
			if p.Legacy || p.Provider == "" {
				continue
			}
			// First round of passes serves only candidates that are not
			// provably near-exhausted; the repeated passes below (reached
			// only when the first round found nothing leasable) run the
			// full pool unchanged, so a low-quota account still leases
			// when it is the only option that can serve.
			if !pass.includeLow && lowQuota[p.ID] {
				continue
			}
			model := p.ModelID
			catalogFallback := false
			if tier >= 1 && !p.AllowModelFallback {
				continue
			}
			if tier == 1 {
				needsVisionTier := len(requiresVision) > 0 && requiresVision[0]
				// The configured fallback serves tier 1 only when it can serve
				// this very request. A text-only configured fallback facing a
				// vision request must not veto the account: the owner already
				// consented to model fallback on this brain, and its catalog
				// holds vision-capable models (production: CommandCode pinned
				// to a text muse model + text free fallback, vision tasks
				// reported "capacity full" for days while deepseek-v4.1-flash
				// sat in the same account's catalog). Fall through to catalog
				// discovery in that case, for every provider.
				configuredUsable := p.FallbackModelID != "" && p.FallbackModelID != p.ModelID &&
					(!needsVisionTier || AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, p.FallbackModelID) ||
						AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, NormalizeModelAlias(p.FallbackModelID)))
				if !configuredUsable {
					continue
				}
				model = p.FallbackModelID
			} else if tier == 2 {
				needsVisionTier := len(requiresVision) > 0 && requiresVision[0]
				if p.Provider == "agy" || p.Provider == "antigravity" || (p.Provider == "google" && !strings.HasPrefix(p.ID, "byok_")) {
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
					catalogFallback = true
				} else if found := catalogFallbackModel(owner, p, needsVisionTier); found != "" {
					// Subscription/BYOK brains (CommandCode, OpenCode, ...)
					// discover fallback models from their own catalog
					// exactly like the agy native catalog above. Without
					// this branch a missing or text-only configured
					// fallback vetoed accounts whose catalogs hold usable
					// — including free, vision-capable — models.
					model = found
					catalogFallback = true
				} else {
					continue
				}
			}
			normModel := NormalizeModelAlias(model)
			if ranked && !p.AllowsAutomaticModel(model) {
				continue
			}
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
			if tier >= 1 && (p.Provider == "agy" || p.Provider == "antigravity" || (p.Provider == "google" && !strings.HasPrefix(p.ID, "byok_"))) {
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
			if ranked && ((pass.priority >= 0 && current.ModelRoutePriority(model, false) != pass.priority) ||
				!current.AllowsAutomaticModel(model)) {
				release()
				continue
			}
			if tier >= 1 && (!current.AllowModelFallback || current.ModelID == model) {
				release()
				continue
			}
			// A catalog-discovered fallback deliberately differs from the
			// configured one (missing, or text-only against a vision
			// request); the mismatch recheck guards the configured route,
			// not the discovery that replaced it under the same
			// AllowModelFallback consent.
			if tier >= 1 && !catalogFallback && current.FallbackModelID != "" && current.FallbackModelID != current.ModelID && current.FallbackModelID != model && NormalizeModelAlias(current.FallbackModelID) != normModel {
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
		primaryUsable := p.AllowsAutomaticModel(model) && (!needVision || model == "" || AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, model) || AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normModel))
		// A configured vision fallback the owner permitted (AllowModelFallback)
		// is available capacity for a vision request exactly like the lease's
		// tier 1 — including when the primary model itself is cooling.
		fallbackUsable := false
		if p.AllowModelFallback && p.FallbackModelID != "" && p.FallbackModelID != model && p.AllowsAutomaticModel(p.FallbackModelID) {
			fb := p.FallbackModelID
			normFb := NormalizeModelAlias(fb)
			if (!needVision || AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, fb) || AccountModelReadsImages(context.Background(), owner, p.ID, p.Provider, normFb)) &&
				!now.Before(p.ModelCooldowns[fb]) && !now.Before(p.ModelCooldowns[normFb]) {
				fallbackUsable = true
			}
		}
		if !primaryUsable && !fallbackUsable {
			continue
		}
		accountBlocked := p.State == "quota_limited" && !p.AllowModelFallback && (p.QuotaRetryAt == nil || now.Before(*p.QuotaRetryAt))
		modelBlocked := (now.Before(p.ModelCooldowns[model]) || now.Before(p.ModelCooldowns[normModel])) && !fallbackUsable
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
