package agent

import (
	"sort"
	"strings"
)

// A provider can publish one brain in several thinking-effort tiers, named by an
// id suffix: gemini-4-hydrogen-low / -medium / -high / -xhigh. Those ids are the
// same brain at different depth and cost, so their order is a product decision,
// never alphabet.
//
// Alphabetical order put "high" first ("-high" < "-low" < "-medium" < "-xhigh"),
// so every time a route had to fall back across the catalog it silently picked
// the most expensive tier, and the model picker marked it as the default. The
// middle tier is the balanced chat default: fast enough to answer a conversation
// and strong enough for coordination work.

// modelTierRank ranks a thinking-effort suffix. A balanced tier ranks lowest so
// it precedes the extremes; an id without a tier suffix ranks lowest of all,
// keeping single-model providers in their own alphabetical order.
func modelTierRank(id string) int {
	lower := strings.ToLower(strings.TrimSpace(id))
	_, tier := splitModelTier(lower)
	switch tier {
	case "":
		return 0
	case "medium":
		return 1
	case "high":
		return 2
	case "low":
		return 3
	case "xhigh", "max":
		return 4
	default:
		return 2
	}
}

// splitModelTier separates a trailing effort token from the id. It only treats a
// suffix as a tier when it is one of the known tokens, so unrelated ids that
// merely end in a similar word keep their own identity.
func splitModelTier(id string) (family, tier string) {
	switch {
	case strings.HasSuffix(id, "-xhigh"):
		return strings.TrimSuffix(id, "-xhigh"), "xhigh"
	case strings.HasSuffix(id, "-medium"):
		return strings.TrimSuffix(id, "-medium"), "medium"
	case strings.HasSuffix(id, "-high"):
		return strings.TrimSuffix(id, "-high"), "high"
	case strings.HasSuffix(id, "-low"):
		return strings.TrimSuffix(id, "-low"), "low"
	case strings.HasSuffix(id, "-max"):
		return strings.TrimSuffix(id, "-max"), "max"
	}
	return id, ""
}

// SortModelsForUse orders model ids so a balanced tier is considered before the
// extremes, with a stable alphabetical order inside one rank. Every consumer that
// picks "the first usable model" must use this instead of a plain sort: the
// catalog is a preference list, not a dictionary.
func SortModelsForUse(ids []string) {
	sort.SliceStable(ids, func(i, j int) bool {
		left, right := modelTierRank(ids[i]), modelTierRank(ids[j])
		if left != right {
			return left < right
		}
		return ids[i] < ids[j]
	})
}

// retiredModelAliases are ids earlier builds shipped as defaults and the
// installed CLIs no longer serve. They must never be written as a model again:
// the CLI rejects them with "invalid model selection" before any inference runs,
// which is how a whole Inbox room became unanswerable. They are matched as
// aliases too, so NormalizeModelAlias folds them into the same bucket.
var retiredModelAliases = map[string]bool{
	"gemini-3.8-flash-high":   true,
	"gemini-3.8-flash-medium": true,
	"gemini-3.8-flash-low":    true,
	"gemini-1.5-pro":          true,
	"gemini-1.5-flash":        true,
	"gemini-2.5-pro":          true,
	"gemini-2.5-flash":        true,
}

// IsFreeModelID reports whether a catalog id names a provider-hosted free
// model: a ":free" variant suffix (OpenRouter and CommandCode style), a
// "/free" router alias ("openrouter/free"), or a "-free" suffix. It is a
// naming convention of the published catalogs, not a quota promise — callers
// use it only to order otherwise-unmeasured fallback candidates.
func IsFreeModelID(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return lower == "free" ||
		strings.HasSuffix(lower, ":free") ||
		strings.HasSuffix(lower, "/free") ||
		strings.HasSuffix(lower, "-free")
}

// ModelRoutePriority orders an account's actual model, including a custom
// gateway model the owner has identified as free. Auto remains on the signed-in
// plan for native accounts and has unknown cost on API-key accounts.
func (a *ProviderAccount) ModelRoutePriority(model string, preferFree bool) int {
	free := IsFreeModelID(model) || (a.FreeModelID != "" && a.FreeModelID == a.ModelID && NormalizeModelAlias(model) == NormalizeModelAlias(a.FreeModelID))
	if free {
		if preferFree {
			return 0
		}
		return 1
	}
	if strings.HasPrefix(a.ID, "byok_") {
		return 2
	}
	if preferFree {
		return 1
	}
	return 0
}

// AllowsAutomaticModel requires billing consent for metered routes. Only a
// saved primary (including Auto) or fallback can spend against an API key.
func (a *ProviderAccount) AllowsAutomaticModel(model string) bool {
	if a.ModelRoutePriority(model, false) != 2 {
		return true
	}
	id := NormalizeModelAlias(model)
	return a.AllowMeteredRouting &&
		(id == NormalizeModelAlias(a.ModelID) || (a.AllowModelFallback && id == NormalizeModelAlias(a.FallbackModelID)))
}

// IsRetiredModelID reports whether a model id is one of the ids above. Callers
// that would otherwise pin a default model use it to choose Auto instead, so a
// release that drops an id can never be re-introduced by Cuan itself.
func IsRetiredModelID(id string) bool {
	return retiredModelAliases[strings.ToLower(strings.TrimSpace(id))]
}

// CatalogModelIDs returns the model ids the provider's published catalog holds,
// or nil when the catalog has not been probed. It exists so callers never embed
// a model id they only know from this build: the catalog is the release the user
// actually runs.
func CatalogModelIDs(provider string) []string {
	models, ok := DefaultCatalogCache().Get(provider)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// BalancedModelID reports the preferred model among ids, or "" when the ids do
// not describe a tiered family and the caller should keep its own choice.
func BalancedModelID(ids []string) string {
	ordered := append([]string(nil), ids...)
	SortModelsForUse(ordered)
	for _, id := range ordered {
		if _, tier := splitModelTier(strings.ToLower(strings.TrimSpace(id))); tier == "medium" {
			return id
		}
	}
	return ""
}
