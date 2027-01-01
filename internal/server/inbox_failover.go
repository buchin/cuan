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

var fetchInboxModelUsage = agent.FetchRunnableAccountModelUsage

// filterVisionCapableRoutes keeps only routes that can read an image. Each route
// is judged by its own provider: asking the "agy" table about a CommandCode model
// applied Gemini rules to a different provider, so vision-capable models were
// dropped and a text-only fallback could look acceptable.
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

// inboxFailoverRequest bundles the inputs for one read-only Inbox turn with
// failover so callers cannot transpose prompt, home, workspace or attachments.
type inboxFailoverRequest struct {
	Owner       string
	Registered  *db.Agent
	Prompt      string
	Home        string
	Workspace   string
	Limited     bool
	Step        func(string, string)
	Attachments []string
}

// Only read-only Inbox turns can fail over. Execution tasks are never replayed.
// No native conversation is resumed under a different profile: the same durable
// Cuan conversation context is supplied to a fresh CLI turn, with the same agent.
func (s *Server) executeInboxWithFailover(ctx context.Context, owner string, registered *db.Agent, prompt, home, workspace string, limited bool, step func(string, string), attachments ...string) (string, string) {
	return s.executeInboxWithFailoverReq(ctx, inboxFailoverRequest{
		Owner:       owner,
		Registered:  registered,
		Prompt:      prompt,
		Home:        home,
		Workspace:   workspace,
		Limited:     limited,
		Step:        step,
		Attachments: attachments,
	})
}

func (s *Server) executeInboxWithFailoverReq(ctx context.Context, req inboxFailoverRequest) (string, string) {
	owner, registered, prompt, home, workspace, limited, step, attachments := req.Owner, req.Registered, req.Prompt, req.Home, req.Workspace, req.Limited, req.Step, req.Attachments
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
					step("failover_skipped", fmt.Sprintf("Provider %s failed after quota failover but attempt not replay-safe (hadQuota=%v routes=%d failure=%q).", route.provider, hadQuotaFailure, len(routes), failure[:min(120, len(failure))]))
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
