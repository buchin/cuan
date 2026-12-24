package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

const inboxQuotaNoBackup = "AI capacity is temporarily full. Your message is saved and will continue automatically."

type inboxModelKey struct{}
type inboxWorkRouteKey struct{}
type inboxHasAlternateRouteKey struct{}
type inboxRequestFailedAccountsKey struct{}

type inboxRequestFailedAccounts struct {
	mu       sync.Mutex
	accounts map[string]bool
}

func withInboxRequestFailedAccounts(ctx context.Context) context.Context {
	if _, ok := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); ok {
		return ctx
	}
	return context.WithValue(ctx, inboxRequestFailedAccountsKey{}, &inboxRequestFailedAccounts{accounts: map[string]bool{}})
}

func markInboxRequestFailedAccount(ctx context.Context, accountID string) {
	if accountID == "" {
		return
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		state.accounts[accountID] = true
		state.mu.Unlock()
	}
}

func isInboxRequestFailedAccount(ctx context.Context, accountID string) bool {
	if accountID == "" {
		return false
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		failed := state.accounts[accountID]
		state.mu.Unlock()
		return failed
	}
	return false
}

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

var fetchInboxModelUsage = agent.FetchRunnableAccountModelUsage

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

// filterVisionCapableRoutes keeps only routes that can read an image. Each route
// is judged by its own provider: asking the "agy" table about a CommandCode model
// applied Gemini rules to a different provider, so vision-capable models were
// dropped and a text-only fallback could look acceptable.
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

func filterVisionCapableRoutes(ctx context.Context, owner string, routes []inboxAccountRoute) []inboxAccountRoute {
	review, _ := ctx.Value(inboxTaskReviewKey{}).(bool)
	filtered := make([]inboxAccountRoute, 0, len(routes))
	for _, r := range routes {
		// An Auto route names no model, so the provider's own default decides.
		if r.model == "" {
			filtered = append(filtered, r)
			continue
		}
		// A CommandCode review turn is text-only by design: executeInboxCLIWithSafety
		// strips its attachments and judges from the delivered report, which already
		// carries the observed visual evidence. Dropping its text-only routes here
		// (e.g. stealth/crux-alpha:free in prod) left a review whose only vision route
		// was the openrouter/free alias, whose behind-the-router model repeatedly
		// returned no verdict — while a healthy free brain sat unused.
		if review && strings.EqualFold(r.provider, "commandcode") {
			filtered = append(filtered, r)
			continue
		}
		// AccountModelReadsImages falls back to a BYOK brain's own endpoint
		// catalog when the generic catalog cannot name the model, so a
		// gateway/router id declaring image input there ("openrouter/free")
		// survives instead of stranding the turn on a false capacity wait.
		if routeReadsImages(r.provider, r.model) || agent.AccountModelReadsImages(ctx, owner, r.accountID, r.provider, r.model) {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

// routeReadsImages answers with the provider's own catalog when it knows the
// model, and only falls back to name inference when it does not.
func routeReadsImages(provider, model string) bool {
	if model == "" {
		return true
	}
	if declared, ok := agent.DeclaredModelVision(provider, model); ok {
		return declared
	}
	return agent.IsModelVisionCapable(provider, model)
}

// pickVisionFallback chooses a model that can read an image when the current one
// cannot. Two fallbacks exist and either may qualify: the agent's own setting and
// the brain-level fallback the owner names in the drawer. Only the first was
// consulted, so a text-only primary with a vision-capable brain fallback still
// failed the turn. An empty result means no fallback can read images.
func pickVisionFallback(owner, agentID, connectionID, provider, current, agentFallback string, step func(string, string)) string {
	trimHash := func(s string) string {
		if idx := strings.Index(s, "#"); idx != -1 {
			return s[idx+1:]
		}
		return s
	}
	reads := func(model string) bool {
		if model == "" || model == current {
			return false
		}
		if declared, ok := agent.DeclaredModelVision(provider, model); ok {
			return declared
		}
		return agent.IsModelVisionCapable(provider, model)
	}
	if chosen := trimHash(strings.TrimSpace(agentFallback)); reads(chosen) {
		return chosen
	}
	if owner == "" {
		return ""
	}
	bound, err := agent.ProviderAccountForConnection(owner, agentID, connectionID)
	if err != nil || bound == nil || !bound.AllowModelFallback {
		return ""
	}
	if chosen := trimHash(strings.TrimSpace(bound.FallbackModelID)); reads(chosen) {
		if step != nil {
			step("model_fallback", fmt.Sprintf("Using fallback model %s so this turn can read its image.", chosen))
		}
		return chosen
	}
	return ""
}

// Only read-only Inbox turns can fail over. Execution tasks are never replayed.
// No native conversation is resumed under a different profile: the same durable
// Cuan conversation context is supplied to a fresh CLI turn, with the same agent.
func (s *Server) executeInboxWithFailover(ctx context.Context, owner string, registered *db.Agent, prompt, home, workspace string, limited bool, step func(string, string), attachments ...string) (string, string) {
	ctx = context.WithValue(ctx, tasteMemberKey{}, owner)
	isCuanFacade := isPublicCuanIdentity(registered)
	hasImageAttachment := false
	for _, file := range attachments {
		ext := strings.ToLower(filepath.Ext(file))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
			hasImageAttachment = true
			break
		}
	}

	normHarness := db.NormalizeHarness(registered.Harness, registered.Provider)
	// brainStep records the brain that actually produced the reply. It is emitted
	// on success only, so it cannot name a route that failed before answering.
	//
	// An Auto route names no model, and the CLI does not report which model it
	// picked (agy's init event omits it). Falling back to the bare brand
	// ("Antigravity") told the owner nothing at the exact moment they needed to
	// know which brain answered, and dropped the model tier that the picker and
	// the cooldown ledger both work with. Name the provider's balanced tier
	// instead: it is the documented default of an Auto route, so the label stays
	// truthful and specific.
	brainStep := func(provider, model string) {
		if step == nil {
			return
		}
		name := agent.ModelDisplayName(provider, model)
		if name == "" && autoDefaultModel(provider) != "" {
			name = agent.ModelDisplayName(provider, autoDefaultModel(provider))
		}
		if name == "" {
			name = agent.HarnessDisplayName(provider)
		}
		if name != "" {
			step("brain_answered", name)
		}
	}
	if !isCuanFacade && normHarness != "agy" && normHarness != "antigravity" {
		execCtx := ctx
		if normHarness == "commandcode" {
			var conn *db.AgentConnection
			if registered.ConnectionID != "" {
				conn, _ = s.agentRepo.GetConnectionByID(ctx, registered.ConnectionID)
			}
			if (conn == nil || conn.CredentialsEncrypted == "") && owner != "" {
				if userConn, err := s.agentRepo.GetConnectionByUserAndProvider(ctx, owner, "commandcode"); err == nil && userConn != nil && userConn.CredentialsEncrypted != "" {
					conn = userConn
				}
			}
			if conn != nil && conn.CredentialsEncrypted != "" {
				if key, err := agent.DecryptCredential(conn.CredentialsEncrypted); err == nil {
					execCtx = context.WithValue(execCtx, commandCodeAPIKeyContext{}, key)
				}
			}
		}
		modelID := registered.ModelID
		if idx := strings.Index(modelID, "#"); idx != -1 {
			modelID = modelID[idx+1:]
		}
		// Judge each model by the provider that will run it. This branch is a
		// dedicated agent running its own harness, so that harness is the provider:
		// normHarness is the identity's harness, which can be a different CLI.
		brainProvider := normHarness
		if registered.Provider != "" {
			brainProvider = registered.Provider
		}
		visionCapable := func(model string) bool {
			// The catalog's own declaration wins over a guess from the model name.
			if declared, ok := agent.DeclaredModelVision(brainProvider, model); ok {
				return declared
			}
			return agent.IsModelVisionCapable(brainProvider, model)
		}
		// A CommandCode review turn is text-only by design (see
		// filterVisionCapableRoutes): executeInboxCLIWithSafety strips its
		// attachments, so rejecting it here for lacking image input stranded
		// every image-carrying review on the dedicated-agent path.
		snapshotReview, _ := ctx.Value(inboxTaskReviewKey{}).(bool)
		if hasImageAttachment && !visionCapable(modelID) && !(snapshotReview && normHarness == "commandcode") {
			if chosen := pickVisionFallback(owner, registered.ID, registered.ConnectionID, brainProvider, modelID, strings.TrimSpace(registered.FallbackModelID), step); chosen != "" {
				modelID = chosen
			} else {
				return "", fmt.Sprintf("Model %s does not support image input (vision). Remove image attachments or switch to a vision-capable model.", modelID)
			}
		}
		if modelID != "" && !strings.HasPrefix(modelID, "conn_") && modelID != "commandcode-default" && modelID != "default" {
			execCtx = context.WithValue(execCtx, inboxModelKey{}, modelID)
		}
		var safe bool
		out, fail := s.executeInboxCLIWithSafety(execCtx, registered.Name, normHarness, prompt, home, workspace, step, &safe, attachments...)
		if out != "" {
			brainStep(normHarness, modelID)
			return out, ""
		}
		fallbackID := strings.TrimSpace(registered.FallbackModelID)
		if idx := strings.Index(fallbackID, "#"); idx != -1 {
			fallbackID = fallbackID[idx+1:]
		}
		if fallbackID != "" && fallbackID != modelID {
			if step != nil {
				step("model_fallback", fmt.Sprintf("Primary model %s encountered limit or error. Routing to fallback model %s.", modelID, fallbackID))
			}
			fbCtx := context.WithValue(execCtx, inboxModelKey{}, fallbackID)
			var fbSafe bool
			fbOut, fbFail := s.executeInboxCLIWithSafety(fbCtx, registered.Name, normHarness, prompt, home, workspace, step, &fbSafe, attachments...)
			if fbOut != "" {
				brainStep(normHarness, fallbackID)
				return fbOut, ""
			}
			fail = fbFail
			safe = fbSafe
		}
		// A read-only attempt that produced no output did no work by contract.
		// Fall through to the pool so another permitted brain can answer instead
		// of stranding the room on a fast provider exit. CommandCode inbox turns
		// run in --permission-mode plan, so an empty fast exit is replay-safe.
		// A reply that failed validation was never applied (validateReply is the
		// gate), so re-asking another permitted brain cannot duplicate an action
		// even when the harness-safety flag could not prove the attempt read-only.
		// The capacity/review sentinels belong here too: executeInboxCLIWithSafety
		// only emits them for a proven tool-free stage, never for a mutating turn.
		if !(replyFailureCanFailover(ctx, fail) || fail == inboxProviderCapacityWait || fail == inboxReviewProviderWaiting || ((safe || normHarness == "commandcode") && isRetryableProviderFailure(fail))) {
			return out, fail
		}
		if step != nil {
			step("response_recovery", "This brain could not answer this read-only turn. Trying another available brain.")
		}
	}
	routes := s.providerRoutes(ctx, owner, registered, home, limited)
	if hasImageAttachment {
		routes = filterVisionCapableRoutes(ctx, owner, routes)
	}
	attempts := 0
	busyRoutes := 0
	seen := map[string]bool{}
	triedAccounts := map[string]bool{}
	hadQuotaFailure := limited && !isCuanFacade
	var lastNonQuotaFailure string
	var restriction string
	// A reply that violates the coordinator contract is a brain-quality signal,
	// not a broken pool, so only a bounded number of other brains are tried.
	const maxReplyRetries = 2
	replyRetries := 0
	for len(routes) > 0 {
		if attempts >= 8 || ctx.Err() != nil {
			break
		}
		if lastNonQuotaFailure == inboxReviewProviderWaiting {
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < inboxToolFreeBudget(ctx)+10*time.Second {
				if step != nil {
					step("review_budget_wait", "Waiting to review the saved result rather than starting a provider stage beyond this turn's remaining budget.")
				}
				return "", inboxReviewProviderWaiting
			}
		}
		// Try accounts that have not failed earlier in this same request first,
		// then prefer lower-cost and healthier routes, and finally prefer another
		// permitted account over more models on an account already tried here.
		sort.SliceStable(routes, func(i, j int) bool {
			return inboxRouteExecutionLess(
				routes[i], routes[j],
				isInboxRequestFailedAccount(ctx, routes[i].accountID),
				isInboxRequestFailedAccount(ctx, routes[j].accountID),
				triedAccounts[routes[i].accountID], triedAccounts[routes[j].accountID],
			)
		})
		route := routes[0]
		routes = routes[1:]
		key := route.accountID + ":" + route.model
		if seen[key] {
			continue
		}
		seen[key] = true
		release, leaseErr := s.leaseProviderRoute(ctx, owner, registered, route)
		if leaseErr != nil {
			if errors.Is(leaseErr, agent.ErrAccountBusy) {
				busyRoutes++
			}
			continue
		}
		attempts++
		triedAccounts[route.accountID] = true
		if step != nil {
			routeReason := inboxRouteSelectionReason(route, attempts)
			// A lower-ranked route can legitimately be first: the pool spends an
			// included brain before a metered key, and that brain may not be the
			// nominal primary. Only a change after a failed attempt is a failover.
			if !route.primary && attempts > 1 {
				step("account_failover", "Continuing the reply with available AI capacity.")
			}
			if route.model == "" {
				step("model_auto", "Using Auto: the AI provider chooses its default model. "+routeReason)
			}
			if route.model != "" {
				if registered.FallbackModelID != "" && route.model == registered.FallbackModelID && route.model != registered.ModelID {
					step("model_fallback", fmt.Sprintf("Using fallback model %s based on agent configuration. %s", route.model, routeReason))
				} else if route.remaining == -1 {
					step("model_selected", fmt.Sprintf("Using supported model %s; remaining usage has not been verified. %s", route.model, routeReason))
				} else {
					step("model_selected", fmt.Sprintf("Using model %s based on the allowed model policy and available usage evidence. %s", route.model, routeReason))
				}
			}
		}
		attemptCtx := context.WithValue(ctx, inboxModelKey{}, route.model)
		attemptCtx = context.WithValue(attemptCtx, inboxProviderAccountTraceKey{}, route.accountID)
		if len(filterOutAccountRoutes(routes, route.accountID)) > 0 {
			attemptCtx = context.WithValue(attemptCtx, inboxHasAlternateRouteKey{}, true)
		}
		targetHarness := normHarness
		if route.provider != "" {
			targetHarness = route.provider
		}
		safe := false
		output, failure := func() (string, string) {
			defer release()
			if route.home != "" {
				if workspace != "" {
					_ = agent.PrepareAntigravitySettings(route.home, workspace)
				}
				_ = agent.PrepareAntigravityReadOnlyPermissions(route.home)
			}
			executionHome := route.home
			executionWorkspace := workspace
			if !brainHandlesTurnItself(route.provider) {
				// A brain with its own CLI runtime runs in the account home so it
				// reads that account's credentials. A brain without one cannot read
				// a workspace: the only honest task for it is describing the turn
				// from the context Cuan already resolved, so it gets no checkout.
				executionHome = ""
				executionWorkspace = ""
			}
			return s.executeInboxCLIWithSafety(attemptCtx, registered.Name, targetHarness, prompt, executionHome, executionWorkspace, step, &safe, attachments...)
		}()
		if ctx.Err() != nil {
			// A stopped request cannot publish a late result or treat the
			// interrupted provider's transcript as new account health evidence.
			return "", safeInboxProviderFailure(ctx.Err(), "")
		}
		if output != "" {
			if step != nil && (!route.primary || attempts > 1) {
				step("account_failover_complete", "The reply is ready.")
			}
			brainStep(targetHarness, route.model)
			if route.accountID != "" {
				// Real inference answered on this account. When an earlier
				// route on the same account was refused at account level
				// (Auto quota), that state must not keep reporting the whole
				// account exhausted while a named model just served the turn
				// — but the Auto deadline itself survives in the "" cooldown.
				_ = agent.RecordProviderRouteSuccess(owner, route.accountID, route.model)
			}
			if isCuanFacade {
				// The room remembers this brain, so the next turn continues on it
				// instead of on whichever brain happens to probe higher.
				s.rememberInboxRoomBrain(ctx, owner, route)
			}
			return output, ""
		}
		if failure == inboxProviderCapacityWait {
			// The provider ended its own turn on a deadline. Spend the remaining
			// allowed routes before surfacing anything to the user: a single slow
			// account must not discard an otherwise answerable message. Only retry
			// when the turn is safe to repeat; a stage that already performed
			// tool activity must not be replayed on another account.
			if safe {
				markInboxRequestFailedAccount(ctx, route.accountID)
				lastNonQuotaFailure = inboxProviderCapacityWait
				routes = filterOutAccountRoutes(routes, route.accountID)
				continue
			}
			return "", inboxProviderCapacityWait
		}
		if retryableInboxReviewProvider(ctx, failure, safe, len(attachments)) {
			markInboxRequestFailedAccount(ctx, route.accountID)
			lastNonQuotaFailure = inboxReviewProviderWaiting
			if step != nil {
				step("review_provider_wait", "Review provider did not return a decision. Trying another allowed account or waiting to review the saved result; no task execution is repeated.")
			}
			routes = filterOutAccountRoutes(routes, route.accountID)
			continue
		}
		if strings.Contains(failure, "location restriction") && safe {
			// A regional rejection can be model-specific (for example Gemini
			// may fail where Sonnet succeeds). Only pre-authorized alternatives
			// already in the route list may be tried.
			restriction = failure
			if route.accountID != "" {
				if err := agent.RecordProviderModelRestriction(owner, route.accountID, route.model); err != nil {
					return "", "Provider location restriction could not be saved. Your message and approved work are preserved."
				}
			}
			if step != nil {
				step("provider_restricted", "This model route is restricted by the provider. Checking allowed alternatives without repeating work.")
			}
			continue
		}
		if !isInboxQuotaFailure(failure) {
			if route.accountID != "" && strings.HasPrefix(failure, "Check the provider's sign-in status") {
				_ = agent.RecordProviderAuthRequired(owner, route.accountID, "")
			}
			lastNonQuotaFailure = failure
			if !hadQuotaFailure {
				// A brain that started, finished cleanly and produced a reply that
				// still failed the reply contract is not evidence that the turn is
				// unanswerable: another brain in the same pool may answer correctly.
				// A validation failure qualifies on its own: the rejected reply was
				// never applied, so replaying cannot duplicate an action — the
				// harness-safety flag only ever proved this for native/read-only
				// attempts, and its absence (e.g. a non-native review with images,
				// safe=false in prod traces) stranded the turn on one bad reply.
				// The bounded budget stops the pool from being walked on every
				// malformed reply.
				if isReplyContractFailure(failure) && route.accountID != "" {
					if err := agent.RecordProviderModelQualityFailure(owner, route.accountID, route.model, 10*time.Minute); err != nil {
						if step != nil {
							step("provider_quality_cooldown_failed", "The reply was rejected, but its model-quality cooldown could not be saved.")
						}
					} else if step != nil {
						step("provider_quality_cooldown", "This model will be tried after healthier response routes for a short period; it remains available as a fallback.")
					}
				}
				if replyFailureCanFailover(ctx, failure) && replyRetries < maxReplyRetries {
					markInboxRequestFailedAccount(ctx, route.accountID)
					remainingRoutes := filterOutAccountRoutes(routes, route.accountID)
					if len(remainingRoutes) > 0 {
						replyRetries++
						if step != nil {
							step("response_recovery", "This brain's reply did not match the chat contract. Trying another available brain for a read-only reply.")
						}
						routes = remainingRoutes
						continue
					}
				}
				// A read-only attempt that produced no output did no work by
				// contract. A generic provider failure (fast exit, empty response,
				// auth hiccup) is therefore safe to replay on another permitted
				// brain instead of stranding the room. CommandCode inbox runs in
				// --permission-mode plan, so an empty fast exit is replay-safe.
				cmdSafe := safe || (routeLaunchHarness(route.provider) == "commandcode" && isRetryableProviderFailure(failure))
				if cmdSafe && isRetryableProviderFailure(failure) && replyRetries < maxReplyRetries {
					markInboxRequestFailedAccount(ctx, route.accountID)
					remainingRoutes := filterOutAccountRoutes(routes, route.accountID)
					if len(remainingRoutes) > 0 {
						replyRetries++
						if step != nil {
							step("response_recovery", "This brain could not answer this read-only turn. Trying another available brain.")
						}
						routes = remainingRoutes
						continue
					}
					if step != nil {
						step("failover_exhausted", fmt.Sprintf("No alternate brain remained after %s failed (safe=%v cmdSafe=%v retryable=%v routes=%d).", route.provider, safe, cmdSafe, isRetryableProviderFailure(failure), len(routes)))
					}
				} else if isRetryableProviderFailure(failure) && step != nil {
					step("failover_skipped", fmt.Sprintf("Provider %s failed but failover not taken (safe=%v cmdSafe=%v retries=%d/%d routes=%d).", route.provider, safe, cmdSafe, replyRetries, maxReplyRetries, len(routes)))
				} else if step != nil {
					step("failover_skipped", fmt.Sprintf("Provider %s failed (non-retryable-class) safe=%v hadQuota=%v retries=%d/%d routes=%d failure=%q", route.provider, safe, hadQuotaFailure, replyRetries, maxReplyRetries, len(routes), failure[:min(120, len(failure))]))
				}
				return "", failure
			}
			// A validation failure is replay-safe even here: hadQuota must not
			// turn one brain's malformed review reply into a dead end while
			// other permitted routes remain (prod: quota on CommandCode muse,
			// then openrouter/free answered invalid JSON and the room stopped).
			if !safe && !replyFailureCanFailover(ctx, failure) {
				if step != nil {
					step("failover_skipped", fmt.Sprintf("Provider %s failed after quota failover but attempt not replay-safe (hadQuota=%v routes=%d).", route.provider, hadQuotaFailure, len(routes)))
				}
				return "", failure
			}
			// When failover to a backup account fails with a non-quota error,
			// drop remaining routes for this same account so we don't repeat
			// the same technical issue on different models of the same profile.
			markInboxRequestFailedAccount(ctx, route.accountID)
			routes = filterOutAccountRoutes(routes, route.accountID)
			if len(routes) > 0 {
				if step != nil {
					step("response_recovery", "This brain could not answer after quota failover. Trying another available brain.")
				}
				continue
			}
			if step != nil {
				step("failover_exhausted", fmt.Sprintf("No alternate brain remained after %s failed post-quota.", route.provider))
			}
			return "", failure
		}
		hadQuotaFailure = true
		if route.accountID != "" {
			dur, reset, _ := agent.ParseProviderQuotaResetDuration(failure)
			var coolErr error
			if route.model == "" {
				// The provider refused this account's own default route, which
				// is account-level evidence. A per-model "" backoff is advisory
				// and routing deliberately ignores it, so recording only that
				// would relaunch the same exhausted route on the next attempt.
				coolErr = agent.RecordProviderAutoRouteQuotaWithDuration(owner, route.accountID, dur, reset)
			} else {
				coolErr = agent.RecordProviderModelQuotaWithDuration(owner, route.accountID, route.model, dur)
			}
			if coolErr != nil {
				return "", "The provider reached a usage limit, but its cooldown could not be saved. Your message is saved. Check the account status."
			}
		}
		if !safe {
			return "", "The provider reached a usage limit after tool activity that cannot be safely repeated. Your message is saved. No automatic account retry was started. Open Details to check the previous activity."
		}
		if step != nil {
			step("provider_cooldown", "The selected account/model reached a usage limit. Checking the next allowed route.")
		}
	}
	if ctx.Err() != nil {
		return "", safeInboxProviderFailure(ctx.Err(), "")
	}
	if attempts == 0 && busyRoutes > 0 {
		if step != nil {
			step("recovery_safe", "No provider execution was started; account session slots are full.")
		}
		if step != nil {
			step("capacity_wait", "Eligible brains are busy with other sessions. This message will retry automatically.")
		}
		return "", inboxQuotaNoBackup
	}
	if lastNonQuotaFailure == inboxProviderCapacityWait {
		// Every permitted route ended on the provider's own deadline. Report the
		// capacity wait in user terms and keep the message saved for retry.
		if step != nil {
			step("capacity_wait", "The available brain routes did not reply in time. This message will retry automatically.")
		}
		return "", inboxQuotaNoBackup
	}
	if lastNonQuotaFailure != "" {
		return "", lastNonQuotaFailure
	}
	if restriction != "" {
		return "", restriction
	}
	if len(routes) > 0 {
		if step != nil {
			step("recovery_safe", "The bounded route check ended after safe reply activity; remaining allowed routes will be checked later.")
			step("capacity_wait", "Waiting to check remaining AI capacity.")
		}
		return "", inboxQuotaNoBackup
	}
	if step != nil {
		step("recovery_safe", "Only safe reply activity occurred; no unfinished external operation will be replayed.")
		if attempts > 0 && hadQuotaFailure {
			step("capacity_wait", "The routes tried reached a usage limit and no alternate route could serve this message. It will retry automatically.")
		} else {
			step("capacity_wait", "No eligible brain route was ready for this Inbox message. It will retry automatically.")
		}
	}
	return "", inboxQuotaNoBackup
}

// autoDefaultModel is the model an Auto route is expected to select. It is read
// from the provider's published catalog, never from a hardcoded id: the id this
// used to name was later dropped by the installed CLI. An empty result means the
// provider has no tiered catalog to describe, so the caller keeps its own label.
func autoDefaultModel(provider string) string {
	return agent.BalancedModelID(agent.CatalogModelIDs(provider))
}

// isRetryableReplyFailure reports failures where the brain ran and finished but
// its reply did not satisfy the chat contract. Those are safe to re-ask of
// another brain; transport, quota and timeout failures have their own handling.
// The task-review prefix belongs here for the same reason: validateReply is
// the only gate before a verdict is applied, so an unvalidated review reply
// changed nothing. Omitting it made the pool log "non-retryable-class" and
// return immediately — no other brain was ever asked — in the prod traces.
func isRetryableReplyFailure(failure string) bool {
	switch {
	case strings.HasPrefix(failure, "The agent's response could not be validated"),
		strings.HasPrefix(failure, "The coordinator response could not be validated"),
		strings.HasPrefix(failure, "The task review response could not be validated"),
		strings.HasPrefix(failure, "The regenerated draft could not be validated"),
		strings.HasPrefix(failure, "The retry response could not be validated"),
		strings.HasPrefix(failure, "Could not read the agent's result"),
		strings.HasPrefix(failure, "Invalid runtime final result"):
		return true
	}
	return false
}

// replyFailureCanFailover gates reply-contract failover by stage. A retry
// reconciliation that already produced a reply, failed format repair, and
// still cannot be validated must end there: failing over re-runs the whole
// reconciliation evaluation on another brain, which is exactly the replay of
// uncertain actions the stage exists to prevent (one evaluation + one format
// repair, then the saved request waits for the owner). Other reply failures
// keep the bounded pool retry.
func replyFailureCanFailover(ctx context.Context, failure string) bool {
	if !isRetryableReplyFailure(failure) {
		return false
	}
	if reconcile, _ := ctx.Value(inboxRetryReconcileKey{}).(bool); reconcile && strings.HasPrefix(failure, "The retry response could not be validated") {
		return false
	}
	return true
}

func isReplyContractFailure(failure string) bool {
	return strings.Contains(failure, "response could not be validated") &&
		!strings.Contains(failure, "retry response could not be validated")
}

// isRetryableProviderFailure reports a generic provider failure from a turn the
// caller already proved safe to replay. A read-only attempt that exited without
// output did no work, so the room should try another permitted brain rather than
// surface a dead end.
func isRetryableProviderFailure(failure string) bool {
	switch {
	case strings.HasPrefix(failure, "The provider could not reply"),
		strings.HasPrefix(failure, "The provider returned an empty response"),
		strings.HasPrefix(failure, "The provider reported a failure"),
		strings.HasPrefix(failure, "Runtime process failed"),
		strings.HasPrefix(failure, "The runtime stopped without a final result"),
		strings.HasPrefix(failure, "The runtime returned no final result"),
		strings.HasPrefix(failure, "Could not validate runtime events"),
		strings.HasPrefix(failure, "Runtime activity size limit reached"),
		// The direct BYOK inference path is tool-free by construction (its
		// retrySafe flag is set before generation), so its generic error
		// string is a proven-safe failure the pool may re-ask elsewhere.
		strings.HasPrefix(failure, "AI provider ("),
		strings.HasPrefix(failure, "Check the provider's sign-in status"):
		return true
	}
	return false
}

func isInboxQuotaFailure(failure string) bool {
	return strings.HasPrefix(failure, "Provider quota is limited")
}

// isInboxCreditFailure recognizes an endpoint refusal caused by an empty
// credit/billing balance rather than a rate limit. OpenAI-compatible routers
// (OpenRouter and its clones) answer with HTTP 402 and a body like
// "insufficient credits for this request, please top up", and some harnesses
// print exactly that line on stderr instead of surfacing a status code. It
// belongs in the quota class so the route is cooled down and the next permitted
// brain answers, instead of being reported as an unreadable provider failure.
func isInboxCreditFailure(lower string) bool {
	for _, needle := range []string{
		"insufficient credit",
		"insufficient funds",
		"insufficient balance",
		"insufficient_credit",
		"insufficient_quota",
		"payment required",
		"please top up",
		"top up your",
		"out of credit",
		"credit balance is",
		"exceeded your current quota",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// isInboxQuotaDiagnostic reports whether raw provider output is a quota/credit
// refusal rather than a turn that may have done work. It is used to decide that
// an attempt is safe to repeat on another brain: the provider declined before
// inference, so no workspace action can have happened.
func isInboxQuotaDiagnostic(raw string) bool {
	lower := strings.ToLower(raw)
	return agent.IsQuotaRefusal(raw) ||
		strings.Contains(lower, "quota") ||
		strings.Contains(lower, "429") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "usage limit") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "too many requests") ||
		isInboxCreditFailure(lower)
}

func filterOutAccountRoutes(routes []inboxAccountRoute, accountID string) []inboxAccountRoute {
	if accountID == "" {
		return routes
	}
	filtered := make([]inboxAccountRoute, 0, len(routes))
	for _, r := range routes {
		if r.accountID != accountID {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

// isPublicCuanIdentity reports whether an agent is the owner-facing @cuan role.
// It is one definition so the pool decision and the profile-home check cannot
// disagree about who is allowed to span harnesses.
func isPublicCuanIdentity(a *db.Agent) bool {
	return a != nil && a.ID == db.AgentIDCuan
}

// brainHandlesTurnItself reports whether a harness runs the turn through its own
// CLI runtime (native session, tools, workspace). Every other brain only writes
// text, so it must not be handed an execution environment it cannot use.
func brainHandlesTurnItself(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "agy", "antigravity", "commandcode":
		return true
	}
	// Provider ids and harness names differ (anthropic runs the claude CLI,
	// openai runs codex); the canonical mapping keeps this in one place so a
	// provider is not mistaken for a text-only brain.
	return agent.ProviderHasAccountHarness(provider)
}

// routeLaunchHarness maps a pooled brain's provider to the CLI that must run it.
// The @cuan identity spans harnesses, so a route's provider — not the identity's
// own record — decides which binary executes the turn. An empty result for a
// named provider means this launcher has no harness for that brain, and the
// route must never be handed to another CLI that does not own its credentials.
func routeLaunchHarness(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy", "antigravity", "google", "gemini", "cuan":
		return "agy"
	case "anthropic", "claude":
		return "claude"
	case "openai", "codex":
		return "codex"
	case "grok", "xai":
		return "grok"
	case "opencode":
		return agent.HarnessOpenCode
	case "commandcode", "command_code":
		return "commandcode"
	}
	return ""
}

// poolRunnable reports whether a brain can serve a turn at all. A quota-limited
// account with a known future retry is excluded now; it is not "unavailable
// forever", so the probe below still judges it on fresh evidence when it can.
func poolRunnable(p *agent.ProviderAccount) bool {
	if p == nil || p.Legacy || !p.CredentialsPresent {
		return false
	}
	switch p.State {
	case "login_required", "unavailable", "setup_incomplete":
		return false
	}
	return true
}

// probeInboxUsage collects account evidence within the caller's preflight budget.
// A failed or unsupported probe is also an observation for this preflight.
func probeInboxUsage(ctx context.Context, owner string, accountIDs []string, usage map[string]agent.AccountModelUsage) {
	pending := make([]string, 0, len(accountIDs))
	for _, id := range accountIDs {
		if _, ok := usage[id]; id != "" && !ok {
			usage[id] = agent.AccountModelUsage{}
			pending = append(pending, id)
		}
	}
	if len(pending) == 0 || ctx.Err() != nil {
		return
	}
	results := make([]agent.AccountModelUsage, len(pending))
	jobs := make(chan int, len(pending))
	for i := range pending {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(4, len(pending)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				results[i] = fetchInboxModelUsage(ctx, owner, pending[i])
			}
		}()
	}
	wg.Wait()
	for i, id := range pending {
		usage[id] = results[i]
	}
}

// cuanPoolPrimary chooses the brain for a @cuan turn. @cuan is a role, not a
// harness, so the choice must reflect real capacity rather than the account
// order on disk. It probes the pool and prefers the brain with the most
// remaining quota, treating an unmeasured brain as evidence of nothing. Ties
// keep account order, so a healthy pool keeps serving the same brain.
func (s *Server) cuanPoolPrimary(ctx context.Context, owner string, profiles []*agent.ProviderAccount, stickyAccountID string) (*agent.ProviderAccount, string, map[string]agent.AccountModelUsage) {
	usages := make(map[string]agent.AccountModelUsage)
	accountIDs := make([]string, 0, len(profiles))
	runnable := make([]*agent.ProviderAccount, 0, len(profiles))
	for _, p := range profiles {
		// Rank only brains that can actually run a @cuan turn: a text-only brain
		// has no runtime to open a checkout, so including it would let it win the
		// ranking and then be rejected, hiding the usable brain behind it.
		if poolRunnable(p) && brainHandlesTurnItself(p.Provider) {
			runnable = append(runnable, p)
			accountIDs = append(accountIDs, p.ID)
		}
	}
	probeInboxUsage(ctx, owner, accountIDs, usages)

	// Rank on the evidence each brain actually gives us, in this order:
	//   2  proven room (a positive remaining figure)
	//   1  unverified (no usage signal) — the account may well work, but nothing
	//      proves it, so it must not outrank a brain that was measured
	//   0  no capacity (proven zero)
	// A recorded refusal (quota-limited state or a live model cooldown) removes
	// the brain entirely: it was refused minutes ago, so it is not a candidate.
	best := -1
	bestPriority := 3
	bestTier := -1
	bestRemaining := 0.0
	// Per-brain evidence is kept so continuity can only choose a brain that is
	// runnable on its own measurements.
	tiers := make([]int, len(runnable))
	priorities := make([]int, len(runnable))
	preferFree := inboxPrefersFree(ctx)
	for i, p := range runnable {
		usage := usages[p.ID]
		if p.State == "quota_limited" && usage.Available {
			if reconciled, recErr := agent.ReconcileQuotaLimitedFromUsage(owner, p.ID, usage); recErr == nil && reconciled != nil && reconciled.State != "quota_limited" {
				p = reconciled
				runnable[i] = reconciled
			}
		}
		measured := false
		hasRoom := false
		unmeasured := false
		remaining := 0.0
		for _, m := range usage.Models {
			// An account without a recorded model lets its runtime choose, so its
			// measured model is the brain's model; only a pinned model must match.
			if p.ModelID != "" && m.Model != p.ModelID && agent.NormalizeModelAlias(m.Model) != agent.NormalizeModelAlias(p.ModelID) {
				continue
			}
			measured = true
			switch {
			case m.Remaining > 0:
				hasRoom = true
				if m.Remaining > remaining {
					remaining = m.Remaining
				}
			case m.Remaining == -1:
				// Catalog membership with no quota metadata. It is evidence of
				// nothing, not evidence of zero, so it must not be dropped.
				unmeasured = true
			}
		}
		if p.State == "quota_limited" && remaining <= 0 {
			continue
		}
		coolingDown := false
		for model, until := range p.ModelCooldowns {
			if time.Now().Before(until) && (model == p.ModelID || agent.NormalizeModelAlias(model) == agent.NormalizeModelAlias(p.ModelID)) {
				coolingDown = true
				break
			}
		}
		if coolingDown {
			// The model the account is configured to use was refused recently.
			// The brain is still usable when another permitted model can run, so
			// drop it only when nothing else is left. Production lost all three
			// subscriptions this way and fell through to the metered key.
			if !p.AllowModelFallback {
				continue
			}
			// Only drop the brain on evidence. A probe that timed out or could
			// not list the catalog says nothing about the other models; treating
			// it as "nothing else works" made the pool disagree with the route
			// builder, which still offered those models.
			if usage.Available && len(usage.Models) > 0 {
				alternative := false
				for _, m := range usage.Models {
					if m.Model == p.ModelID || agent.NormalizeModelAlias(m.Model) == agent.NormalizeModelAlias(p.ModelID) {
						continue
					}
					if time.Now().Before(p.ModelCooldowns[m.Model]) || time.Now().Before(p.ModelCooldowns[agent.NormalizeModelAlias(m.Model)]) {
						continue
					}
					if m.Remaining > 0 || m.Remaining == -1 {
						alternative = true
						break
					}
				}
				if !alternative {
					continue
				}
			}
			// Rank on the alternative model's unknown capacity; the preferred
			// model's stale figure is no evidence for it.
			measured, hasRoom, unmeasured = false, false, false
		}
		tier := 1
		switch {
		case !measured:
			tier = 1
		case hasRoom:
			tier = 2
		case unmeasured:
			// The model is runnable but publishes no quota. Treating it as empty
			// dropped every subscription brain whose model has no percentage,
			// which silently pushed @cuan onto a metered API key.
			tier = 1
		default:
			// Measured, and the probe proved there is no room on this brain.
			tier = 0
		}
		if tier == 0 {
			continue
		}
		score := remaining
		if tier == 1 {
			score = 0
		}
		// Cost outranks remaining quota. A metered API-key brain reports ~100%
		// room on every probe, so ranking by quota alone made it beat a paid-for
		// subscription each turn and billed the owner's key for capacity they had
		// already bought. A metered brain answers only when no included brain can
		// serve this turn.
		if !p.AllowsAutomaticModel(p.ModelID) {
			continue
		}
		priority := p.ModelRoutePriority(p.ModelID, preferFree)
		tiers[i] = tier
		priorities[i] = priority
		if priority < bestPriority || (priority == bestPriority && (tier > bestTier || (tier == bestTier && score > bestRemaining))) {
			best, bestPriority, bestTier, bestRemaining = i, priority, tier, score
		}
	}
	if best < 0 {
		return nil, "", usages
	}
	// The room keeps the brain that answered it when that brain can still serve
	// this turn. Two included subscriptions usually carry near-identical
	// evidence, so ranking purely on the probe made a follow-up ("lanjutkan")
	// land on a brain that never saw the earlier answer. Continuity settles that
	// tie; it never rescues a refused brain and never lifts a metered key above a
	// paid-for subscription.
	if stickyAccountID != "" {
		for i := range runnable {
			if runnable[i].ID != stickyAccountID || tiers[i] == 0 || priorities[i] != bestPriority {
				continue
			}
			best = i
			break
		}
	}
	chosen := runnable[best]
	chosenHome, err := agent.ProviderAccountHome(owner, chosen.ID)
	if err != nil || chosenHome == "" {
		return nil, "", usages
	}
	return chosen, chosenHome, usages
}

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
