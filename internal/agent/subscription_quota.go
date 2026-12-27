package agent

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// subscriptionLowQuotaThresholdPercent is the remaining share of a
// subscription account's binding quota window below which the account is
// treated as nearly exhausted for auto-selection. LeaseHealthyBrain used to
// pick purely by deterministic seed order among "healthy" accounts and never
// read remaining quota, so a project terminal could be spawned on an account
// with 3% of its weekly window left while a second subscription account sat
// idle at 54% (production, 2026-12-13). One substantial turn can burn the
// last few percent and hit a 429 mid-work; new spawns belong on the account
// with room.
const subscriptionLowQuotaThresholdPercent = 10.0

// subscriptionRemainingForAccount reads one subscription account's remaining
// quota percent on its binding window. It is a package-level seam so tests can
// stub the network/process reads; production behaviour is
// defaultSubscriptionRemaining. Unknown (unreadable) quota reports ok=false
// and callers must fail open to the pre-existing selection order.
var subscriptionRemainingForAccount = defaultSubscriptionRemaining

type subscriptionQuotaCacheEntry struct {
	at        time.Time
	remaining float64
	known     bool
}

var subscriptionQuotaCacheMu sync.Mutex
var subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}

// subscriptionRemainingCached bounds how often lease-time quota checks spawn
// a Codex app-server RPC or an Antigravity quota call: successful reads are
// reused for a minute, failed reads for 30s so an unavailable quota endpoint
// cannot stampede every lease. The cache lock is never held across a fetch.
func subscriptionRemainingCached(ctx context.Context, owner string, p *ProviderAccount) (float64, bool) {
	key := owner + "\x00" + p.ID
	subscriptionQuotaCacheMu.Lock()
	if entry, ok := subscriptionQuotaCache[key]; ok {
		ttl := 30 * time.Second
		if entry.known {
			ttl = time.Minute
		}
		if time.Since(entry.at) < ttl {
			subscriptionQuotaCacheMu.Unlock()
			return entry.remaining, entry.known
		}
	}
	subscriptionQuotaCacheMu.Unlock()

	remaining, known := subscriptionRemainingForAccount(ctx, owner, p)

	subscriptionQuotaCacheMu.Lock()
	if len(subscriptionQuotaCache) >= 256 {
		subscriptionQuotaCache = map[string]subscriptionQuotaCacheEntry{}
	}
	subscriptionQuotaCache[key] = subscriptionQuotaCacheEntry{at: time.Now(), remaining: remaining, known: known}
	subscriptionQuotaCacheMu.Unlock()
	return remaining, known
}

func defaultSubscriptionRemaining(ctx context.Context, owner string, p *ProviderAccount) (float64, bool) {
	if p == nil {
		return 0, false
	}
	if p.IsCodexSubscription() {
		usage := FetchCodexSubscriptionUsage(ctx, owner, p)
		if !usage.Available {
			return 0, false
		}
		return subscriptionRemainingFromWindows(usage.Windows)
	}
	if p.IsCommandCodeSubscription() {
		usage := FetchCommandCodeSubscriptionUsage(ctx, owner, p)
		if !usage.Available {
			return 0, false
		}
		return subscriptionRemainingFromWindows(usage.Windows)
	}
	if isAntigravitySubscriptionAccount(p) {
		usage := FetchAccountModelUsage(ctx, owner, p.ID)
		if !usage.Available {
			return 0, false
		}
		return subscriptionRemainingForAntigravity(usage, p.Provider, p.ModelID)
	}
	return 0, false
}

// SubscriptionRemainingPercent reports one subscription account's remaining
// quota percent on its binding window (cached like the lease-time reads).
// ok=false means unreadable/outside the subscription groups; callers must
// treat it as unknown, never as zero. It backs the terminal brain menu,
// which orders candidates by the same metric auto-selection deprioritizes by.
func SubscriptionRemainingPercent(ctx context.Context, owner string, p *ProviderAccount) (float64, bool) {
	return subscriptionRemainingCached(ctx, owner, p)
}

// IsSubscriptionQuotaAccount reports whether the account's quota is a
// readable subscription window (see subscriptionQuotaGroup).
func IsSubscriptionQuotaAccount(p *ProviderAccount) bool {
	_, ok := subscriptionQuotaGroup(p)
	return ok
}

// subscriptionRemainingFromWindows reduces Codex rate-limit windows to the
// binding (lowest) remaining percent. Every returned window must clear a
// turn's work, so the minimum — not the daily 5h window alone — is the
// honest remaining capacity (production: primary 100% vs secondary 3%).
func subscriptionRemainingFromWindows(windows []AccountUsageWindow) (float64, bool) {
	if len(windows) == 0 {
		return 0, false
	}
	binding := windows[0].Remaining
	for _, w := range windows[1:] {
		if w.Remaining < binding {
			binding = w.Remaining
		}
	}
	return binding, true
}

// IsLowQuotaRemainingPercent reports whether a measured route is below the
// subscription pool's shared low-quota threshold. Negative values are unknown
// sentinels and must never be treated as exhausted.
func IsLowQuotaRemainingPercent(remaining float64) bool {
	return remaining >= 0 && remaining < subscriptionLowQuotaThresholdPercent
}

// subscriptionRemainingFromModelUsage reads the remaining percent for one
// model route, trying the normalized alias and tier family prefix (e.g.
// gemini-4-hydrogen-medium -> gemini-4-hydrogen-sonar) the way runnable usage
// checks do. A missing or negative entry is unknown, not zero.
func subscriptionRemainingFromModelUsage(usage AccountModelUsage, model string) (float64, bool) {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return 0, false
	}
	norm := NormalizeModelAlias(trimmed)
	for _, m := range usage.Models {
		if m.Remaining >= 0 && (m.Model == trimmed || m.Model == norm || NormalizeModelAlias(m.Model) == norm) {
			return m.Remaining, true
		}
	}
	family, tier := splitModelTier(strings.ToLower(norm))
	if tier != "" && family != "" {
		prefix := family + "-"
		for _, m := range usage.Models {
			if m.Remaining >= 0 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.Model)), prefix) {
				return m.Remaining, true
			}
		}
	}
	return 0, false
}

// subscriptionRemainingForAntigravity resolves an Antigravity subscription's
// remaining quota for both pinned models and Auto (empty/"auto" ModelID).
func subscriptionRemainingForAntigravity(usage AccountModelUsage, provider, model string) (float64, bool) {
	if !usage.Available || len(usage.Models) == 0 {
		return 0, false
	}
	trimmed := strings.TrimSpace(model)
	if trimmed != "" && !strings.EqualFold(trimmed, "auto") {
		return subscriptionRemainingFromModelUsage(usage, trimmed)
	}
	if defaultModel := BalancedModelID(CatalogModelIDs(provider)); defaultModel != "" {
		if v, ok := subscriptionRemainingFromModelUsage(usage, defaultModel); ok {
			return v, true
		}
	}
	best := -1.0
	for _, m := range usage.Models {
		if m.Remaining >= 0 && m.Remaining > best {
			best = m.Remaining
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

// isAntigravitySubscriptionAccount mirrors the lease loop's own test for a
// Google/Antigravity subscription brain (never a BYOK-materialised one).
func isAntigravitySubscriptionAccount(p *ProviderAccount) bool {
	if p == nil || strings.HasPrefix(p.ID, "byok_") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.Provider)) {
	case "agy", "antigravity", "gemini":
		return true
	case "google":
		return true
	}
	return false
}

// subscriptionQuotaGroup buckets accounts by the subscription whose quota
// window is being read. Only subscription brains with a readable quota RPC
// belong; BYOK/API-key brains (saldo, bukan window) and explicit pins never
// enter. Deprioritization itself compares across groups (see below).
func subscriptionQuotaGroup(p *ProviderAccount) (string, bool) {
	if p == nil {
		return "", false
	}
	if p.IsCodexSubscription() {
		return "codex-subscription", true
	}
	if p.IsCommandCodeSubscription() {
		return "commandcode-subscription", true
	}
	if isAntigravitySubscriptionAccount(p) {
		return "antigravity-subscription", true
	}
	return "", false
}

// lowSubscriptionQuotaAccounts returns the subscription accounts whose
// binding window is provably nearly exhausted (known remaining below
// subscriptionLowQuotaThresholdPercent). Known-low is absolute evidence on
// its own and needs no second subscription account at or above the
// threshold to take effect. The earlier peer-relative version required
// exactly that peer, which failed open in production on 2026-12-15:
// terminal rotation excluded the current brain, every remaining
// subscription peer was unreadable (login-required Codex brains, an
// empty-model Antigravity Auto route whose binding percent is unknown), and
// the healthy brain that could have served was a BYOK free brain outside
// the subscription groups entirely — so the CommandCode brain at ~0%
// remaining won its priority-0 pass on every "next healthy brain" click,
// ahead of the priority-1 free brain the rotation never reached. Callers
// defer these accounts behind every non-low candidate (any provider, any
// route pass) but still lease them when nothing else can serve, so
// single-brain setups keep working. Unreadable quota is never low: unknown
// fails open to the previous selection order, never a fabricated zero.
// Explicit pins never reach this check (LeaseSpecificBrain does not call
// it), so an owner-named brain leases exactly as before.
func lowSubscriptionQuotaAccounts(owner string, profiles []*ProviderAccount, excluded map[string]bool) map[string]bool {
	low, _ := subscriptionQuotaSnapshot(owner, profiles, excluded)
	return low
}

// subscriptionQuotaSnapshot fetches (with cache) remaining quota percentages
// for eligible subscription accounts in parallel, returning both the set of
// nearly-exhausted accounts and the known remaining percentages for healthy
// load-balancing inside brain_pool.go without issuing duplicate quota calls.
func subscriptionQuotaSnapshot(owner string, profiles []*ProviderAccount, excluded map[string]bool) (map[string]bool, map[string]float64) {
	members := make([]*ProviderAccount, 0, len(profiles))
	candidates := 0
	for _, p := range profiles {
		if p == nil || p.Legacy || p.Provider == "" || excluded[p.ID] {
			continue
		}
		// A caller that already retired this account's primary route for the
		// current lease has made the routing decision: when the account has
		// no permitted fallback model, there is no remaining route whose
		// quota could change the choice. Probing it anyway can relaunch the
		// provider (for Codex, its app-server) immediately after that route
		// failed, so treat the route exclusion like an account exclusion.
		if !p.AllowModelFallback && (excluded[BrainRouteKey(p.ID, p.ModelID)] || excluded[BrainRouteKey(p.ID, NormalizeModelAlias(p.ModelID))]) {
			continue
		}
		candidates++
		if !p.CredentialsPresent {
			continue
		}
		if _, ok := subscriptionQuotaGroup(p); ok {
			members = append(members, p)
		}
	}
	low := map[string]bool{}
	remaining := make(map[string]float64, len(members))
	// With no other candidate to defer behind, the low set would change
	// nothing — skip the quota reads entirely and lease as before.
	if len(members) == 0 || candidates < 2 {
		return low, remaining
	}
	known := make(map[string]bool, len(members))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range members {
		wg.Add(1)
		go func(p *ProviderAccount) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			value, ok := subscriptionRemainingCached(ctx, owner, p)
			mu.Lock()
			if ok {
				remaining[p.ID] = value
				known[p.ID] = true
			}
			mu.Unlock()
		}(p)
	}
	wg.Wait()

	for _, p := range members {
		if known[p.ID] && IsLowQuotaRemainingPercent(remaining[p.ID]) {
			low[p.ID] = true
			log.Printf("[brain-pool] deferring subscription account %s (%s, %.0f%% remaining) behind non-low candidates; it leases only if nothing else can serve", p.ID, p.Provider, remaining[p.ID])
		}
	}
	return low, remaining
}

// subscriptionQuotaBucket maps a known remaining percentage into coarse 20%
// bands (0..4, with 80..100% sharing band 4) so healthy accounts with similar
// headroom still round-robin evenly instead of pinning to the single highest
// account. Unknown quota fails open to band 4.
func subscriptionQuotaBucket(remaining map[string]float64, accountID string) int {
	pct, ok := remaining[accountID]
	if !ok {
		return 4
	}
	if pct >= 80 {
		return 4
	}
	if pct <= 0 {
		return 0
	}
	return int(pct / 20)
}
