package server

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// Shared preflight for new Inbox turns and task launches; no process is started here.
func (s *Server) providerRoutes(ctx context.Context, owner string, registered *db.Agent, home string, limited bool) []inboxAccountRoute {
	probeCtx, cancelProbes := context.WithTimeout(ctx, 8*time.Second)
	defer cancelProbes()
	primary, _ := agent.ProviderAccountForConnection(owner, registered.ID, registered.ConnectionID)
	isCuanFacade := isPublicCuanIdentity(registered)
	preferFree := inboxPrefersFree(ctx)
	profiles, err := agent.ListProviderAccounts(owner)
	if err != nil {
		profiles = nil
	}
	sort.Slice(profiles, func(i, j int) bool {
		// Fallback order follows the same cost rule as the primary: an included
		// brain before a metered one, so a failover does not jump to paid capacity
		// while a paid-for subscription is still usable.
		left, right := profiles[i].ModelRoutePriority(profiles[i].ModelID, preferFree), profiles[j].ModelRoutePriority(profiles[j].ModelID, preferFree)
		if left != right {
			return left < right
		}
		return profiles[i].ID < profiles[j].ID
	})

	// The room's previous brain is a preference, not a lock: it only wins when it
	// can still serve this turn in the same cost class. A read error or a missing
	// record just means the turn ranks the pool normally.
	stickyAccountID, stickyModel := "", ""
	if isCuanFacade {
		if brain, ok := s.inboxRoomBrain(ctx, owner); ok {
			stickyAccountID, stickyModel = brain.AccountID, brain.Model
		}
	}
	// ownedBrain marks a route that names no account: it runs on the agent's own
	// configured runtime instead of a connected brain.
	ownedBrain := false
	usageByAccount := make(map[string]agent.AccountModelUsage)
	if isCuanFacade {
		// @cuan is the owner-facing identity, not a specific harness. Its brain is
		// whichever pool member is healthiest, so it must not be tied to the
		// account record of a previous turn. Resolve a fresh primary instead of
		// reusing a stored connection binding.
		picked, pickedHome, observed := s.cuanPoolPrimary(probeCtx, owner, profiles, stickyAccountID)
		usageByAccount = observed
		if picked != nil {
			primary, home = picked, pickedHome
		} else if own, _ := agent.ProviderAccountForConnection(owner, registered.ID, registered.ConnectionID); own != nil {
			// No pooled brain has room right now. The account this identity is
			// itself bound to is still a real brain, so it stays the last resort.
			primary, home = own, ""
			home, _ = agent.ProviderAccountHome(owner, own.ID)
		} else {
			// Not bound to any account either: the only brain left is the one the
			// owner configured on the identity itself.
			primary, home, ownedBrain = nil, "", true
		}
	} else if primary == nil {
		// A dedicated agent that names no account runs on its own runtime: a
		// runner task or a shell agent owns exactly the harness the owner picked,
		// so it must not borrow another persona's account.
		ownedBrain = true
	}
	if !isCuanFacade && primary == nil && !ownedBrain {
		if _, healthyAcct, err := agent.ResolveHealthyAccountProfile(owner); err == nil && healthyAcct != nil {
			primary = healthyAcct
			// Account metadata and native HOME must be selected together. A previous
			// load-balancer lookup may have returned another healthy brain.
			home, _ = agent.ProviderAccountHome(owner, primary.ID)
		} else {
			for _, p := range profiles {
				if !p.Legacy && p.CredentialsPresent && p.State != "login_required" && p.State != "unavailable" && p.State != "setup_incomplete" {
					primary = p
					// Account metadata and native HOME must be selected together.
					// Reusing the caller's home handed every route the same brain,
					// so a fallback account ran with another account's credentials.
					home, _ = agent.ProviderAccountHome(owner, p.ID)
					break
				}
			}
		}
	}

	type candidateRoute struct {
		profile *agent.ProviderAccount
		home    string
		primary bool
	}
	candidates := []candidateRoute{}
	// pooledRoutes counts the brains the owner actually connected, whether or
	// not they can serve this turn. It decides whether an account-less route is
	// honest: with a pool, an exhausted pool must report no capacity rather than
	// quietly run the identity's own default.
	pooledRoutes := 0
	headHarness := ""
	if primary != nil {
		headHarness = primary.Provider
	}
	if headHarness == "" {
		headHarness = registered.Provider
	}
	ownedOnly := false
	if primary != nil && brainHandlesTurnItself(headHarness) {
		candidates = append(candidates, candidateRoute{primary, home, true})
		pooledRoutes++
	} else if !isCuanFacade {
		// A dedicated agent runs the harness the owner picked on its own runtime.
		// That brain needs no pool account record, and dropping it here would
		// report capacity full for an agent that works.
		candidates = append(candidates, candidateRoute{primary, home, true})
	} else {
		// The identity is not bound to any account: run the brain configured on
		// itself, which is only honest when the owner connected nothing.
		ownedOnly = ownedBrain
		candidates = append(candidates, candidateRoute{primary, home, true})
	}
	for _, candidate := range profiles {
		if len(candidates) >= 8 {
			break
		}
		isEligible := candidate.AllowFailover || isCuanFacade
		if candidate.Legacy || !isEligible || !candidate.CredentialsPresent || candidate.State == "login_required" || candidate.State == "unavailable" || candidate.State == "setup_incomplete" || (!isCuanFacade && (candidate.AgentID == "" || candidate.ConnectionID == "")) || (primary != nil && primary.ID == candidate.ID) || s.agentRepo == nil {
			continue
		}
		if !isCuanFacade && candidate.Provider != registered.Provider {
			// A dedicated agent is bound to the brain the user picked. Switching
			// it to another harness would answer as a different brain than the
			// one chosen, so only the public @cuan identity spans harnesses.
			continue
		}
		if !brainHandlesTurnItself(candidate.Provider) {
			// A brain without its own runtime cannot open a checkout, so it can
			// never be a fallback for a turn that needs one. Offering it would
			// hand the model a workspace it cannot read and invite invented
			// file evidence.
			continue
		}
		pooledRoutes++
		if candidate.State == "quota_limited" && !candidate.AllowModelFallback && (candidate.QuotaRetryAt == nil || time.Now().Before(*candidate.QuotaRetryAt)) {
			continue
		}
		candidateHome, err := s.inboxAccountProfileHome(ctx, owner, registered, candidate)
		if err == nil && candidateHome != "" {
			if candidate.Provider == registered.Provider || candidate.Provider == "" || candidate.Provider == "agy" || candidate.Provider == "antigravity" {
				_ = agent.PrepareAntigravitySettings(candidateHome)
				_ = agent.PrepareAntigravityReadOnlyPermissions(candidateHome)
				_ = agent.EnsureAntigravityOnboarding(candidateHome)
			}
			candidates = append(candidates, candidateRoute{candidate, candidateHome, false})
		}
	}
	// Reuse the evidence from choosing the primary. Only candidates that
	// were outside the pool need another probe, under the same deadline.
	accountIDs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.profile != nil {
			accountIDs = append(accountIDs, candidate.profile.ID)
		}
	}
	probeInboxUsage(probeCtx, owner, accountIDs, usageByAccount)
	usages := make([]agent.AccountModelUsage, len(candidates))
	for i, candidate := range candidates {
		if candidate.profile != nil {
			usages[i] = usageByAccount[candidate.profile.ID]
		}
	}
	for i := range candidates {
		if candidates[i].profile != nil && candidates[i].profile.State == "quota_limited" && usages[i].Available {
			if reconciled, recErr := agent.ReconcileQuotaLimitedFromUsage(owner, candidates[i].profile.ID, usages[i]); recErr == nil && reconciled != nil {
				candidates[i].profile = reconciled
			}
		}
	}
	routes := []inboxAccountRoute{}
	add := func(profile *agent.ProviderAccount, profileHome string, isPrimary bool, usage agent.AccountModelUsage) {
		model := registered.ModelID
		// A retired id is not a preference this build can honour, so the route
		// launches Auto instead of failing on the CLI's "invalid model selection".
		if !agent.IsTextModel(model) || isCuanFacade || agent.IsRetiredModelID(model) {
			model = ""
		}
		if isCuanFacade && profile != nil && profile.ModelID != "" {
			// @cuan spans harnesses, so a route's model must come from the brain
			// that will actually run it. The facade's own record names a Gemini
			// model that means nothing to an OpenCode account.
			model = profile.ModelID
		}
		quotaLive := accountQuotaWindowLive(profile, time.Now())
		// The facade can select a different account from the one that supplied
		// the caller's quota flag. Only the selected account's own evidence
		// can block a pooled route.
		blocked := (isPrimary && limited && (!isCuanFacade || profile == nil)) || (quotaLive && !profile.AllowModelFallback)
		// The provider's default route was refused. Even when the account is
		// allowed to fall back to a named model, Auto must not be offered again
		// until its reset window passes; the explicit models below still are.
		autoBlocked := quotaLive
		addModel := func(id string, remaining float64, fallback ...bool) bool {
			normID := agent.NormalizeModelAlias(id)
			if profile != nil && (autoRouteCooledDown(profile.ModelCooldowns, id, time.Now()) || (id != "" && time.Now().Before(profile.ModelCooldowns[normID]))) {
				return false
			}
			accountID := ""
			provider := ""
			priority := 0
			costPriority := 0
			qualityDeprioritized := false
			if profile != nil {
				if isCuanFacade && !profile.AllowsAutomaticModel(id) {
					return false
				}
				accountID = profile.ID
				provider = profile.Provider
				costPriority = profile.ModelRoutePriority(normID, preferFree)
				if costPriority == 2 {
					costPriority = 3
				}
				if isCuanFacade {
					priority = inboxRoutePriority(profile, id, preferFree)
				} else if strings.HasPrefix(accountID, "byok_") {
					priority = 3
				}
				qualityDeprioritized = time.Now().Before(profile.ModelQualityCooldowns[normID])
			}
			routes = append(routes, inboxAccountRoute{
				accountID:            accountID,
				home:                 profileHome,
				model:                normID,
				provider:             provider,
				costPriority:         costPriority,
				priority:             priority,
				automatic:            isCuanFacade,
				remaining:            remaining,
				primary:              isPrimary,
				fallback:             len(fallback) > 0 && fallback[0],
				qualityDeprioritized: qualityDeprioritized,
				sticky:               isCuanFacade && accountID != "" && accountID == stickyAccountID && normID == agent.NormalizeModelAlias(stickyModel),
			})
			return true
		}
		// An explicit fallback is a fallback from a primary model. With Auto as the
		// primary there is nothing for it to fall back from, and running this
		// branch anyway both invented an empty-model route and returned before the
		// Auto branch below, so a brain configured for Auto silently kept launching
		// a stale fallback id — the retired one that started this whole failure.
		if profile != nil && profile.ModelID != "" && profile.FallbackModelID != "" {
			if blocked {
				return
			}
			addExact := func(id string, fallback bool) bool {
				remaining := -1.0 // Catalog membership does not establish quota.
				found := false
				normID := agent.NormalizeModelAlias(id)
				for _, item := range usage.Models {
					if item.Model == id || item.Model == normID || agent.NormalizeModelAlias(item.Model) == normID || agent.NormalizeModelAlias(item.Model) == id {
						found = true
						remaining = item.Remaining
						id = normID
						break
					}
				}
				// A brain whose usage list is not a catalog must not have its
				// explicit fallback vetoed by absence from that list. Two cases:
				// an API-key brain reports only the model its last probe ran, and a
				// subscription brain (CommandCode, Claude, …) reports nothing at
				// all because it has no quota RPC in this build. In both, the
				// owner's chosen fallback is the only real evidence.
				noCatalogUsage := profile != nil &&
					(strings.HasPrefix(profile.ID, "byok_") ||
						agent.IsBYOKProvider(profile.Provider) ||
						(!strings.EqualFold(profile.Provider, "agy") && !strings.EqualFold(profile.Provider, "antigravity") && !strings.EqualFold(profile.Provider, "google")))
				if usage.Available && !found && !noCatalogUsage {
					return false
				}
				if remaining == 0 {
					return false
				}
				return addModel(id, remaining, fallback)
			}
			addedPrimary := addExact(profile.ModelID, false)
			addedFallback := false
			if profile.AllowModelFallback && profile.FallbackModelID != profile.ModelID {
				addedFallback = addExact(profile.FallbackModelID, true)
			}
			if !addedPrimary && !addedFallback && profile.AllowModelFallback && usage.Available {
				for _, item := range usage.Models {
					if item.Model != profile.ModelID && item.Model != profile.FallbackModelID && (item.Remaining > 0 || item.Remaining == -1) && agent.IsTextModel(item.Model) {
						addModel(item.Model, item.Remaining, true)
					}
				}
			}
			if !addedPrimary && !addedFallback && profile.AllowModelFallback && !usage.Available {
				// Both pinned routes are gone (typically the pinned model is in
				// cooldown) and this brain has no usage RPC, so usage.Models is
				// empty — the enumeration above never runs and the account
				// silently vanishes from the pool even though its catalog holds
				// usable (including free) models. Prod: CommandCode pinned to a
				// quota-cooled muse model, usage probe unavailable, other brains
				// quota-limited, and the room reported no capacity. Catalog
				// membership is not quota evidence, so these routes carry the
				// unmeasured -1 and rank below every measured route.
				if catalogCtx, cancel := context.WithTimeout(ctx, 5*time.Second); cancel != nil {
					defer cancel()
					if catalog, catErr := agent.ProviderAccountModels(catalogCtx, owner, profile.ID); catErr == nil && len(catalog) > 0 {
						ids := make([]string, 0, len(catalog))
						for _, m := range catalog {
							ids = append(ids, m.ID)
						}
						agent.SortModelsForUse(ids)
						// Free models first: this enumeration runs precisely
						// because the pinned routes are gone and no usage
						// evidence exists, and a subscription catalog can hold
						// a hundred paid ids ahead of its ":free" entries in
						// alphabetical order. The owner already permitted
						// catalog fallback on this brain; within the route
						// cap the free models are the ones that can still
						// answer while paid quotas are exhausted.
						freeFirst := make([]string, 0, len(ids))
						for _, id := range ids {
							if agent.IsFreeModelID(id) {
								freeFirst = append(freeFirst, id)
							}
						}
						for _, id := range ids {
							if !agent.IsFreeModelID(id) {
								freeFirst = append(freeFirst, id)
							}
						}
						ids = freeFirst
						added := 0
						for _, id := range ids {
							if added >= 8 {
								break
							}
							if id == profile.ModelID || id == profile.FallbackModelID || !agent.IsTextModel(id) || agent.IsRetiredModelID(id) {
								continue
							}
							if addModel(id, -1, true) {
								added++
							}
						}
					}
				}
			}
			return
		}
		// Auto delegates initial model choice to the CLI/provider: omit --model.
		// Explicit fallback remains a separate account permission. The 101 sentinel
		// exists so an unknown-availability Auto route still ranks above a measured
		// one within its own harness; across the @cuan pool it must not beat a
		// brain that was actually observed with room to spare.
		if model == "" {
			if !blocked && !autoBlocked {
				score := 101.0
				if isCuanFacade && profile != nil {
					// The pool already probed this brain, so its Auto route must
					// carry that evidence. A probe that proved there is no room
					// must not degrade to the unmeasured sentinel and be offered
					// as usable capacity.
					score = -1
					if usage.Available {
						positive := 0.0
						hasUnmeasured := false
						for _, item := range usage.Models {
							if item.Remaining > positive {
								positive = item.Remaining
							} else if item.Remaining == -1 {
								hasUnmeasured = true
							}
						}
						if len(usage.Models) > 0 && positive <= 0 && !hasUnmeasured {
							return
						}
						if positive > 0 {
							score = positive
						}
					}
				}
				addModel("", score)
			}
			if profile == nil || !profile.AllowModelFallback {
				return
			}
		}
		if !blocked && profile != nil && profile.AllowModelFallback && usage.Available {
			// An Auto brain has no primary to fall back from, so a leftover
			// FallbackModelID is a preference from an older configuration, not a
			// route this turn may take. Offering it here put a retired id back in
			// front of the owner every time the catalog was walked.
			staleFallback := ""
			if profile.ModelID == "" {
				staleFallback = profile.FallbackModelID
			}
			for _, item := range usage.Models {
				if agent.NormalizeModelAlias(item.Model) == agent.NormalizeModelAlias(staleFallback) {
					continue
				}
				if (item.Remaining > 0 || item.Remaining == -1) && agent.IsTextModel(item.Model) {
					addModel(item.Model, item.Remaining)
				}
			}
			return
		}
		// An account-wide legacy failure does not establish which alternative model
		// is healthy. Without fresh model evidence, do not guess around that limit.
		if blocked {
			return
		}
		if usage.Available && model == "" && len(usage.Models) > 0 {
			positive := false
			hasUnmeasured := false
			for _, item := range usage.Models {
				if item.Remaining > 0 {
					positive = true
				} else if item.Remaining == -1 {
					hasUnmeasured = true
				}
			}
			if !positive && !hasUnmeasured {
				return
			}
		}
		foundModel := false
		for _, item := range usage.Models {
			if model != "" && item.Model == model {
				foundModel = true
				if item.Remaining > 0 {
					addModel(model, item.Remaining)
				}
				break
			}
		}
		if !foundModel {
			score := -2.0
			if isPrimary {
				score = -1
			}
			addModel(model, score)
		}
		fallbackModel := registered.FallbackModelID
		if isCuanFacade && profile != nil {
			// The facade's fallback names a model only its own harness understands.
			// A pooled brain must fall back within its own model list.
			fallbackModel = profile.FallbackModelID
		}
		if fallbackModel != "" && agent.IsTextModel(fallbackModel) && fallbackModel != model {
			fbFound := false
			fbScore := -2.5
			if isPrimary {
				fbScore = -1.5
			}
			for _, item := range usage.Models {
				if item.Model == fallbackModel {
					fbFound = true
					if item.Remaining > 0 {
						addModel(fallbackModel, item.Remaining-0.05)
					}
					break
				}
			}
			if !fbFound {
				addModel(fallbackModel, fbScore)
			}
		}
	}
	for i, candidate := range candidates {
		add(candidate.profile, candidate.home, candidate.primary, usages[i])
	}
	// A connected brain that is unused only because it is refusing turns right
	// now still counts as the pool (pooledRoutes), so @cuan reports capacity
	// instead of quietly running on its own configured default.
	if isCuanFacade && !(ownedOnly && pooledRoutes == 0) {
		// A pooled brain is always better evidence than the identity's own
		// default. Only when the owner connected no brain at all may @cuan run the
		// brain configured on itself; otherwise every route must name a real
		// account, so an exhausted pool reports no capacity instead of offering
		// Cuan's defaults as if they were a healthy brain.
		runnable := routes[:0]
		for _, route := range routes {
			if route.accountID != "" && route.provider != "" {
				runnable = append(runnable, route)
			}
		}
		routes = runnable
	}
	// Cost outranks model preference: a metered key route always reports ~100%
	// room, so ranking on quota alone let it overtake the subscription the owner
	// had already paid for. Cost even outranks a preferred model, because a
	// subscription serving a permitted fallback model still costs nothing while
	// the key bills every request. Inside a cost class, a healthy model beats a
	// quality-cooled model; route preference, continuity, fallback status, and
	// remaining quota order the rest.
	//
	// Room continuity sits inside the cost class too: the route that answered the
	// previous turn leaps two brains trading places every minute, which made a
	// follow-up land on a brain that never saw the earlier answer. Continuity
	// must never outbid cost, so it is checked after the class, not before it.
	sort.SliceStable(routes, func(i, j int) bool { return inboxRouteLess(routes[i], routes[j]) })

	return routes
}

func (s *Server) leaseProviderRoute(ctx context.Context, owner string, registered *db.Agent, route inboxAccountRoute) (func(), error) {
	lease := agent.TryLeaseProviderAccount
	if review, _ := ctx.Value(inboxTaskReviewKey{}).(bool); review {
		lease = agent.TryLeaseProviderAccountForReview
	}
	release, err := lease(owner, route.accountID)
	if err != nil {
		return nil, err
	}
	if route.accountID == "" {
		return release, nil
	}
	profile, err := agent.GetProviderAccount(owner, route.accountID)
	if err != nil || profile == nil || !profile.CredentialsPresent || profile.State == "login_required" || profile.State == "unavailable" || profile.State == "setup_incomplete" {
		release()
		return nil, agent.ErrBrainCapacity
	}
	if route.automatic && (!profile.AllowsAutomaticModel(route.model) ||
		inboxRoutePriority(profile, route.model, inboxPrefersFree(ctx)) != route.priority) {
		release()
		return nil, agent.ErrBrainCapacity
	}
	isCuanFacade := isPublicCuanIdentity(registered)
	allowed := (route.primary && ((profile.AgentID == registered.ID && profile.ConnectionID == registered.ConnectionID) || isCuanFacade)) ||
		(!route.primary && (profile.AllowFailover || isCuanFacade))
	normRouteModel := agent.NormalizeModelAlias(route.model)
	normProfileModel := agent.NormalizeModelAlias(profile.ModelID)
	normFallbackModel := agent.NormalizeModelAlias(profile.FallbackModelID)

	if allowed && isCuanFacade && route.model != profile.ModelID && normRouteModel != normProfileModel {
		// The route builder only emits models from the account's own catalog, so
		// a permitted catalog fallback is a real choice for a pooled brain.
		// Rejecting it here contradicted the builder: the subscription route was
		// dropped at lease time and the turn silently went to the metered key.
		allowed = profile.AllowModelFallback &&
			(profile.FallbackModelID == "" || route.model == profile.FallbackModelID ||
				normRouteModel == normFallbackModel || (route.fallback && agent.IsTextModel(route.model)))
	}
	if allowed && route.fallback && (!profile.AllowModelFallback || (profile.FallbackModelID != "" && route.model != profile.FallbackModelID && normRouteModel != normFallbackModel)) {
		// If explicit fallback model is set and matches, allow. If it doesn't match fallback ID, but model fallback is allowed and it's a valid text model, allow.
		allowed = profile.AllowModelFallback && agent.IsTextModel(route.model)
	}
	if allowed && !isCuanFacade && route.model != "" && route.model != registered.ModelID && normRouteModel != agent.NormalizeModelAlias(registered.ModelID) && route.model != registered.FallbackModelID && normRouteModel != agent.NormalizeModelAlias(registered.FallbackModelID) && agent.IsTextModel(registered.ModelID) && !profile.AllowModelFallback {
		allowed = false
	}
	// A route honours its own cooldown key only: a named model is vetoed by
	// its own entry (or its alias), and the Auto route by the "" entry that
	// records a refused provider default. Neither vetoes the other. See
	// autoRouteCooledDown above.
	if allowed && (autoRouteCooledDown(profile.ModelCooldowns, route.model, time.Now()) || (route.model != "" && time.Now().Before(profile.ModelCooldowns[normRouteModel]))) {
		allowed = false
	}
	if allowed && accountQuotaWindowLive(profile, time.Now()) {
		// A confirmed account-level limit blocks every route by default. When the
		// account may fall back to a named model, that model can still serve the
		// turn, but Auto (the provider default that was refused) must not.
		if route.model == "" || !profile.AllowModelFallback {
			allowed = false
		}
	}
	if allowed {
		home, e := s.inboxAccountProfileHome(ctx, owner, registered, profile)
		allowed = e == nil && home == route.home
	}

	if !allowed {
		release()
		return nil, fmt.Errorf("Provider route is no longer allowed")
	}
	return release, nil
}

// New account onboarding connects a brain to the assistant, without creating a
// public persona. Legacy bound accounts still obey their agent enablement and
// binding checks; partially bound metadata must never bypass those checks.
func (s *Server) inboxAccountProfileHome(ctx context.Context, owner string, registered *db.Agent, profile *agent.ProviderAccount) (string, error) {
	if profile == nil || profile.Legacy || !profile.CredentialsPresent || profile.State == "login_required" || profile.State == "unavailable" || profile.State == "setup_incomplete" {
		return "", errors.New("Account is not ready for this provider")
	}
	regHarness := db.NormalizeHarness(registered.Harness, registered.Provider)
	profHarness := db.NormalizeHarness(profile.Provider, profile.Provider)
	// Only the real public identity is privileged. Display names are user input,
	// so a persona that merely calls itself "@cuan" must never reach another
	// brain's credentials and must stay bound to its own harness.
	isFacade := registered.ID == db.AgentIDCuan
	// @cuan spans the pool, so a pooled brain may legitimately run a different
	// harness than the identity record. Any other agent stays bound to its own.
	// CommandCode is a real brain with its own runtime, so it participates in the
	// pool exactly like every other harness instead of being special-cased out.
	if regHarness != "" && profHarness != "" && regHarness != profHarness {
		if !isFacade {
			return "", errors.New("Account provider does not match agent harness")
		}
	}
	// A pooled brain may only answer as the provider it can actually run. A
	// CommandCode brain proves that with a CLI sign-in in its own HOME; an agy
	// account relabeled as CommandCode has one but not the other, and must be
	// rejected rather than launched as a brain that cannot authenticate.
	if profHarness == "commandcode" && !strings.HasPrefix(profile.ID, "byok_") {
		profileHome, homeErr := agent.ProviderAccountHome(owner, profile.ID)
		if homeErr != nil || !agent.IsCommandCodeLoggedInInDir(profileHome) {
			return "", errors.New("CommandCode brain has no CLI sign-in in its profile")
		}
	}
	if isFacade && (profile.AgentID == "" || strings.HasPrefix(profile.ID, "byok_")) {
		return agent.ProviderAccountHome(owner, profile.ID)
	}
	if s.agentRepo == nil || profile.AgentID == "" || profile.ConnectionID == "" {
		return "", errors.New("Account binding is incomplete")
	}
	if isFacade && (profile.AgentID == db.AgentIDCuan || profile.AgentID == registered.ID || profile.AllowFailover) {
		return agent.ProviderAccountHome(owner, profile.ID)
	}
	bound, err := s.agentRepo.GetAgentByID(ctx, profile.AgentID)
	if err != nil || bound == nil {
		cleanID := strings.TrimPrefix(profile.AgentID, "@")
		bound, err = s.agentRepo.GetAgentByID(ctx, "agent_"+cleanID)
	}
	boundRunnable := bound != nil && (bound.Enabled || bound.Status == db.AgentStatusActive || bound.Status == "" || (isFacade && bound.Status == db.AgentStatusArchived))
	if err != nil || !boundRunnable || (bound.ConnectionID != "" && bound.ConnectionID != profile.ConnectionID) {
		return "", errors.New("Account binding is not runnable")
	}
	boundHarness := db.NormalizeHarness(bound.Harness, bound.Provider)
	if boundHarness != "" && profHarness != "" && boundHarness != profHarness {
		return "", errors.New("Account provider does not match its binding")
	}
	// A resolved account is that account's own brain, whichever agent requested
	// it: the route must run with its own credentials. Resolving through the
	// requesting agent's generic profile home handed later routes the first
	// agent's home, so two accounts answered as one brain.
	return agent.ProviderAccountHome(owner, profile.ID)
}
