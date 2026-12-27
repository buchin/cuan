package server

import (
	"context"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

func inboxPrefersFree(context.Context) bool {
	// Inbox turns can carry real work and user-visible actions. Use already
	// included provider capacity first; a free model behind a user API key is a
	// fallback, since its router and availability are outside Cuan's control.
	// Paid-by-request API models remain last and require their saved consent.
	return false
}

func inboxRoutePriority(profile *agent.ProviderAccount, model string, preferFree bool) int {
	priority := profile.ModelRoutePriority(model, preferFree)
	if priority == 2 {
		return 3
	}
	id := agent.NormalizeModelAlias(model)
	if id != agent.NormalizeModelAlias(profile.ModelID) &&
		(!profile.AllowModelFallback || id != agent.NormalizeModelAlias(profile.FallbackModelID)) {
		// Catalog discovery must not supersede the owner's active model.
		return 2
	}
	return priority
}

type inboxAccountRoute struct {
	accountID, home, model, provider string
	remaining                        float64
	primary                          bool
	fallback                         bool
	costPriority                     int
	priority                         int
	qualityDeprioritized             bool
	automatic                        bool
	// sticky marks the route that answered this room's previous turn. It wins
	// ties inside its own cost class, not across one.
	sticky bool
}

func inboxRouteLess(left, right inboxAccountRoute) bool {
	// Cost is an invariant across all routing preferences: a quality cooldown
	// may choose a healthier model inside the same cost class, but must never
	// move a free API-key model ahead of capacity already included in a plan.
	if left.costPriority != right.costPriority {
		return left.costPriority < right.costPriority
	}
	leftLowQuota := agent.IsLowQuotaRemainingPercent(left.remaining)
	rightLowQuota := agent.IsLowQuotaRemainingPercent(right.remaining)
	if leftLowQuota != rightLowQuota {
		return !leftLowQuota
	}
	if left.qualityDeprioritized != right.qualityDeprioritized {
		return !left.qualityDeprioritized
	}
	if left.priority != right.priority {
		return left.priority < right.priority
	}
	if left.sticky != right.sticky {
		return left.sticky
	}
	if left.fallback != right.fallback {
		return !left.fallback
	}
	if left.remaining != right.remaining {
		return left.remaining > right.remaining
	}
	return left.primary && !right.primary
}

// inboxRouteExecutionLess applies the per-request preferences around the
// stable route order. Measured low-quota routes stay behind healthier routes
// within the same cost class, even when they are sticky or use the preferred
// model. A subscription route still stays ahead of free or metered API keys.
func inboxRouteExecutionLess(left, right inboxAccountRoute, leftFailed, rightFailed, leftTried, rightTried bool) bool {
	if leftFailed != rightFailed {
		return !leftFailed
	}
	if left.costPriority != right.costPriority {
		return left.costPriority < right.costPriority
	}
	leftLowQuota := agent.IsLowQuotaRemainingPercent(left.remaining)
	rightLowQuota := agent.IsLowQuotaRemainingPercent(right.remaining)
	if leftLowQuota != rightLowQuota {
		return !leftLowQuota
	}
	if left.qualityDeprioritized != right.qualityDeprioritized {
		return !left.qualityDeprioritized
	}
	if left.priority != right.priority {
		return left.priority < right.priority
	}
	if leftTried != rightTried {
		return !leftTried
	}
	return inboxRouteLess(left, right)
}

func inboxRouteSelectionReason(route inboxAccountRoute, attempts int) string {
	if attempts > 1 {
		return "An earlier provider route did not complete; Cuan is continuing with the next permitted route."
	}
	switch {
	case route.costPriority <= 0:
		return "Using an included subscription route before free or metered account routes."
	case route.costPriority == 1:
		return "No eligible included subscription route can handle this request; using a free connected provider route."
	default:
		return "No eligible included or free route can handle this request; using the metered model saved for this account."
	}
}

// autoRouteCooledDown reports whether a route is blocked by its own recorded
// cooldown.
//
// The empty key is evidence about the Auto route specifically: it is where a
// refusal of the provider's default route is recorded when no model was named.
// It must therefore block the Auto route — the exact route just refused — and
// nothing else. The earlier blanket reading ("" blocks every model on the
// brain) removed healthy brains from the pool: three verified agy accounts sat
// out an inbox turn because their "" cooldown ran to the next day and the room
// reported "no alternate brain remained (routes=0)" while the owner had
// several brains connected. The opposite reading ("" blocks nothing, not even
// Auto) was just as wasteful: a location/quota refusal recorded under ""
// relaunched the same refused default route on the next turn, every turn.
// A concrete model honours only its own key; the Auto route honours only "".
// The native task pool (agent.LeaseHealthyBrainForTask) already applies this
// rule; inbox routing now matches it.
func autoRouteCooledDown(cooldowns map[string]time.Time, model string, now time.Time) bool {
	return now.Before(cooldowns[model])
}

// accountQuotaWindowLive reports whether an account-level usage limit still
// applies. The state alone is sticky: it survives the reset time until a probe
// certifies the account again. Routing must follow the deadline, never the flag,
// or a brain that recovered overnight stays excluded until someone re-verifies
// it by hand.
func accountQuotaWindowLive(a *agent.ProviderAccount, now time.Time) bool {
	if a == nil || a.State != "quota_limited" {
		return false
	}
	return a.QuotaRetryAt == nil || now.Before(*a.QuotaRetryAt)
}
