package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// configureBrainForTest registers a BYOK key for any provider. Each test owns its
// config root (setupTestChatServer isolates HOME), so no other test can observe
// this provider and no restore is needed.
func configureBrainForTest(t *testing.T, s *Server, provider, key, model string) {
	t.Helper()
	encrypted, err := agent.EncryptCredential(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID:              provider,
		Mode:            "byok",
		EncryptedAPIKey: encrypted,
		BaseURL:         "https://router.example.com/v1",
		DefaultModel:    model,
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}
}

// configureOpenCodeBrainForTest registers a BYOK OpenCode key in this test's own
// config root.
func configureOpenCodeBrainForTest(t *testing.T, s *Server) {
	t.Helper()
	encrypted, err := agent.EncryptCredential("fixture-opencode-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID:              agent.HarnessOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: encrypted,
		BaseURL:         "https://router.example.com/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}
}

func allowMeteredBrainForTest(t *testing.T, owner, accountID string) {
	t.Helper()
	enabled := true
	if _, err := agent.SetProviderAccountRouting(owner, accountID, nil, &enabled); err != nil {
		t.Fatal(err)
	}
}

// @cuan is the owner's project manager, not a specific harness. When the agy
// brain is exhausted and a BYOK OpenCode brain still has room, a @cuan turn must
// be answered by the brain with capacity instead of failing on the agy account.
func TestCuanPoolRoutesToAvailableBrainAcrossHarnesses(t *testing.T) {
	s, _, _, agyParent, _, agyHome, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID

	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	allowMeteredBrainForTest(t, owner, opencode.ID)
	opencodeHome, err := agent.ProviderAccountHome(owner, opencode.ID)
	if err != nil || opencodeHome == "" {
		t.Fatalf("opencode brain has no home: %v", err)
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 80}}}
		}
		// The subscription brain has no room left, so the only capacity in the
		// pool is the metered key.
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 0}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, home := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain at all")
	}
	if primary.ID != opencode.ID {
		t.Fatalf("@cuan picked %s (%s) although the only brain with room was %s; agy home=%s opencode home=%s", primary.ID, primary.Provider, opencode.ID, agyHome, opencodeHome)
	}
	if home != opencodeHome {
		t.Fatalf("@cuan paired brain %s with home %s instead of its own %s", primary.ID, home, opencodeHome)
	}

	// The facade's previous connection was quota-limited. Its flag must
	// not follow @cuan when the pool picks a different, healthy brain.
	routes := s.providerRoutes(context.Background(), owner, facade, "", true)
	if len(routes) == 0 {
		t.Fatal("@cuan has no usable route")
	}
	// The best route must be the OpenCode brain, carrying that brain's own model.
	top := routes[0]
	if top.provider != agent.HarnessOpenCode {
		t.Fatalf("@cuan ranked %s first instead of the OpenCode brain: %+v", top.provider, routes)
	}
	if top.model != "deepseek-flash" {
		t.Fatalf("@cuan sent model %q to the OpenCode brain; its configured model is deepseek-flash", top.model)
	}
	if strings.HasPrefix(top.model, "gemini") {
		t.Fatalf("@cuan leaked its own Gemini model into an OpenCode route: %+v", top)
	}
}

func TestCuanRoutesFreeModelInInboxAndSubscriptionInReview(t *testing.T) {
	s, token, _, agy, _, _, _ := setupFailoverFixture(t)
	configureOpenCodeBrainForTest(t, s)
	openCode, err := agent.EnsureBYOKProviderAccount(agy.OwnerID, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PATCH", "/api/v1/provider-accounts/"+openCode.ID+"/routing", strings.NewReader(`{"free_model_id":"deepseek-flash"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("free model setting failed: %d %s", w.Code, w.Body)
	}
	oldFetch := fetchInboxModelUsage
	t.Cleanup(func() { fetchInboxModelUsage = oldFetch })
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		model := "gemini-3.8-flash-medium"
		if id == openCode.ID {
			model = openCode.ModelID
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: model, Remaining: 70}}}
	}
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	chat := context.Background()
	for _, tc := range []struct {
		ctx      context.Context
		provider string
	}{
		{chat, agent.HarnessOpenCode},
		{context.WithValue(chat, inboxTaskReviewKey{}, true), agent.HarnessAGY},
		{context.WithValue(chat, inboxWorkRouteKey{}, true), agent.HarnessAGY},
	} {
		routes := s.providerRoutes(tc.ctx, agy.OwnerID, facade, "", false)
		if len(routes) == 0 || routes[0].provider != tc.provider {
			t.Fatalf("expected %s first, got %+v", tc.provider, routes)
		}
	}
}

// Both brains can serve, but one is a subscription the owner already pays for
// and the other bills an API key on every request. The probe reports more room
// on the key (a metered endpoint always answers, so it reads as ~100%), so
// ranking on quota alone would spend the owner's money while the subscription
// sat idle. @cuan must spend the included brain first.
func TestCuanPrefersIncludedBrainOverMeteredKey(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 12}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, home := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain although both brains had room")
	}
	if strings.HasPrefix(primary.ID, "byok_") {
		t.Fatalf("@cuan spent the metered key %s although an included brain had room", primary.ID)
	}
	// The chosen account's own home must travel with it, never another brain's.
	ownHome, err := agent.ProviderAccountHome(owner, primary.ID)
	if err != nil || home != ownHome {
		t.Fatalf("@cuan paired %s with home %s instead of its own %s (%v)", primary.ID, home, ownHome, err)
	}

	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if strings.HasPrefix(routes[0].accountID, "byok_") {
		t.Fatalf("@cuan ranked the metered key %s first although an included brain had room: %+v", routes[0].accountID, routes)
	}
}

// A dedicated agent is bound to the brain the owner picked. Routing it to a
// different harness would answer as a different brain, which is the silent
// substitution this pool is not allowed to perform.
func TestDedicatedAgentDoesNotCrossHarnesses(t *testing.T) {
	s, _, dedicated, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID

	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 99}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 2}}}
	}

	dedicated.Harness = "agy"
	dedicated.Provider = "agy"
	dedicated.ModelID = "gemini-3.8-flash-medium"
	routes := s.providerRoutes(context.Background(), owner, dedicated, "", false)
	for _, route := range routes {
		if route.provider == agent.HarnessOpenCode || route.accountID == opencode.ID {
			t.Fatalf("a dedicated agy agent was routed to an OpenCode brain: %+v", routes)
		}
	}
}

// fixtureAccounts lists every brain of this test's owner. setupTestChatServer
// gives each test its own config root, so that list is exactly the brains the
// test created: no earlier test's brain can appear here.
func fixtureAccounts(t *testing.T, owner string) []*agent.ProviderAccount {
	t.Helper()
	accounts, err := agent.ListProviderAccounts(owner)
	if err != nil {
		t.Fatal(err)
	}
	return accounts
}

// A BYOK brain that was never bound to an agent is still the owner's brain. The
// production record showed byok_opencode with no agent_id while @cuan reported
// "capacity full", so @cuan must lease it without a connection binding.
func TestCuanLeasesUnboundBYOKBrain(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := agent.GetProviderAccount(owner, opencode.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AgentID != "" || stored.ConnectionID != "" {
		t.Fatalf("fixture brain unexpectedly bound: agent=%q conn=%q", stored.AgentID, stored.ConnectionID)
	}
	allowMeteredBrainForTest(t, owner, opencode.ID)

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 90}}}
		}
		return agent.AccountModelUsage{Available: false}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	var target *inboxAccountRoute
	for _, route := range s.providerRoutes(context.Background(), owner, facade, "", false) {
		if route.accountID == opencode.ID {
			copied := route
			target = &copied
			break
		}
	}
	if target == nil {
		t.Fatal("@cuan never considered the unbound BYOK brain")
	}
	release, err := s.leaseProviderRoute(context.Background(), owner, facade, *target)
	if err != nil {
		t.Fatalf("@cuan could not lease its own unbound BYOK brain: %v", err)
	}
	release()
}

// A read-only @cuan turn must run on the pooled brain that has room, even when
// that brain is not the native harness: the turn goes through that harness's own
// CLI and its reply must be the one returned.
func TestCuanReadOnlyTurnRunsOnBrainWithRoom(t *testing.T) {
	s, _, _, agyParent, _, home, backupHome := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	if _, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	// Hands-on-demand review is tool-free and attachment-free by contract, which
	// is exactly the kind of turn another brain may safely answer.
	configureBrainForTest(t, s, agent.ProviderAnthropic, "fixture-review-key", "claude-sonnet-test")
	if _, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderAnthropic, "Claude", "claude-sonnet-test"); err != nil {
		t.Fatal(err)
	}
	allowMeteredBrainForTest(t, owner, "byok_anthropic")

	for _, dir := range []string{home, backupHome} {
		if err := os.WriteFile(filepath.Join(dir, "limited"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}

	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		switch id {
		case "byok_opencode":
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 0}}}
		case "byok_anthropic":
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "claude-sonnet-test", Remaining: 70}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 0}}}
	}

	// The brain with room answers the read-only turn in the reply contract.
	envelope := `{"reply":"Claude answered this turn","topic_title":"","action":null}`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ncat <<'JSON'\n"+envelope+"\nJSON\n"), 0700); err != nil {
		t.Fatal(err)
	}
	defaultEnvelope := `{"reply":"The facade used its own harness","topic_title":"","action":null}`
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte("#!/bin/sh\ncat <<'JSON'\n"+defaultEnvelope+"\nJSON\n"), 0700); err != nil {
		t.Fatal(err)
	}
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "opencode", Harness: "opencode", ModelID: "deepseek-flash", Enabled: true}
	var trace []string
	out, failure := s.executeInboxWithFailover(context.Background(), owner, facade, "Analyze this project", home, t.TempDir(), true, func(k, v string) {
		trace = append(trace, k+":"+v)
	})
	if failure != "" {
		t.Fatalf("@cuan failed although the Claude brain had room: %q trace=%v", failure, trace)
	}
	if !strings.Contains(out, "Claude answered this turn") {
		t.Fatalf("@cuan did not use the brain with room, got %q", out)
	}

	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if routes[0].provider != agent.ProviderAnthropic {
		t.Fatalf("@cuan ranked %s first although it is the only brain with room: %+v", routes[0].provider, routes)
	}
	release, err := s.leaseProviderRoute(context.Background(), owner, facade, routes[0])
	if err != nil {
		t.Fatalf("@cuan could not lease its healthiest brain: %v", err)
	}
	release()
}

// A subscription brain whose model is in the catalog but publishes no quota
// percentage reports Remaining -1. That is evidence of nothing, not evidence of
// zero. Treating it as empty dropped every such brain and silently pushed @cuan
// onto the owner's metered API key, which is exactly the spend the cost rule is
// meant to prevent.
func TestCuanUsesSubscriptionBrainWithUnmeasuredModel(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	for _, acct := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if _, err := agent.UpdateProviderAccountSettings(owner, acct.ID, acct.Label, "gemini-3.8-flash-medium"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountFallbackModel(owner, acct.ID, "gemini-3.8-flash-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountModelFallback(owner, acct.ID, true); err != nil {
			t.Fatal(err)
		}
	}

	// The production shape: the catalog lists the account's model, but the quota
	// RPC publishes no percentage for it, so it is -1 rather than a number.
	catalog := []string{"gemini-3.8-flash-high", "gemini-3.8-flash-low", "gemini-3.8-flash-medium"}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		}
		models := make([]agent.ModelUsage, 0, len(catalog))
		for _, m := range catalog {
			models = append(models, agent.ModelUsage{Model: m, Remaining: -1})
		}
		return agent.AccountModelUsage{Available: true, Models: models}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, home := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain although the subscription brains were runnable")
	}
	if strings.HasPrefix(primary.ID, "byok_") {
		t.Fatalf("@cuan spent the metered key %s because the subscription model had no percentage", primary.ID)
	}
	ownHome, err := agent.ProviderAccountHome(owner, primary.ID)
	if err != nil || home != ownHome {
		t.Fatalf("@cuan paired %s with home %s instead of its own %s (%v)", primary.ID, home, ownHome, err)
	}
	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if strings.HasPrefix(routes[0].accountID, "byok_") {
		t.Fatalf("@cuan ranked the metered key %s first although an included brain was runnable: %+v", routes[0].accountID, routes)
	}
}

// A recorded cooldown on the model an account prefers to use must not remove
// the whole account while another permitted model can still run. Production hit
// this: all three subscriptions carried a cooldown on their preferred and
// fallback Gemini models, so @cuan dropped them and billed the metered key even
// though the accounts had other runnable models.
func TestCuanKeepsSubscriptionBrainWhenPreferredModelIsCooled(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	for _, acct := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if _, err := agent.UpdateProviderAccountSettings(owner, acct.ID, acct.Label, "gemini-3.8-flash-medium"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountFallbackModel(owner, acct.ID, "gemini-3.8-flash-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountModelFallback(owner, acct.ID, true); err != nil {
			t.Fatal(err)
		}
		for _, model := range []string{"gemini-3.8-flash-medium", "gemini-3.8-flash-high"} {
			if err := agent.RecordProviderModelQuotaWithDuration(owner, acct.ID, model, 6*time.Hour); err != nil {
				t.Fatal(err)
			}
		}
	}

	catalog := []string{"claude-sonnet-4-6", "gemini-3.8-flash-high", "gemini-3.8-flash-low", "gemini-3.8-flash-medium"}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		}
		models := make([]agent.ModelUsage, 0, len(catalog))
		for _, m := range catalog {
			models = append(models, agent.ModelUsage{Model: m, Remaining: -1})
		}
		return agent.AccountModelUsage{Available: true, Models: models}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, _ := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain although the subscriptions had other runnable models")
	}
	if strings.HasPrefix(primary.ID, "byok_") {
		t.Fatalf("@cuan billed the metered key %s because two preferred models were cooling down", primary.ID)
	}
	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if strings.HasPrefix(routes[0].accountID, "byok_") {
		t.Fatalf("@cuan ranked the metered key %s first although a subscription could serve: %+v", routes[0].accountID, routes)
	}
}

// The route builder offers a permitted catalog model when both the preferred
// and the configured fallback model are cooling down. The lease path must accept
// that same route; rejecting it dropped the subscription at the last step and
// sent the turn to the metered key without any visible failover.
func TestCuanLeasesCatalogFallbackRoute(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	for _, acct := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if _, err := agent.UpdateProviderAccountSettings(owner, acct.ID, acct.Label, "gemini-3.8-flash-medium"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountFallbackModel(owner, acct.ID, "gemini-3.8-flash-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.SetProviderAccountModelFallback(owner, acct.ID, true); err != nil {
			t.Fatal(err)
		}
		for _, model := range []string{"gemini-3.8-flash-medium", "gemini-3.8-flash-high"} {
			if err := agent.RecordProviderModelQuotaWithDuration(owner, acct.ID, model, 6*time.Hour); err != nil {
				t.Fatal(err)
			}
		}
	}
	catalog := []string{"claude-sonnet-4-6", "gemini-3.8-flash-high", "gemini-3.8-flash-low", "gemini-3.8-flash-medium"}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		models := make([]agent.ModelUsage, 0, len(catalog))
		for _, m := range catalog {
			models = append(models, agent.ModelUsage{Model: m, Remaining: -1})
		}
		return agent.AccountModelUsage{Available: true, Models: models}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	var target *inboxAccountRoute
	for _, route := range s.providerRoutes(context.Background(), owner, facade, "", false) {
		if route.model == "claude-sonnet-4-6" {
			copied := route
			target = &copied
			break
		}
	}
	if target == nil {
		t.Fatal("@cuan never offered the permitted catalog model")
	}
	release, err := s.leaseProviderRoute(context.Background(), owner, facade, *target)
	if err != nil {
		t.Fatalf("@cuan offered %s but refused to run it: %v", target.model, err)
	}
	release()
}

// A probe that timed out or could not list the catalog says nothing about the
// account's other models. Dropping the brain in that case made the pool decide
// "nothing else works" while the route builder still offered those models, so the
// pool and the executor disagreed about which brain was primary.
func TestCuanKeepsCooledBrainWhenProbeHasNoEvidence(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.UpdateProviderAccountSettings(owner, agyParent.ID, agyParent.Label, "gemini-3.8-flash-medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountModelFallback(owner, agyParent.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := agent.RecordProviderModelQuotaWithDuration(owner, agyParent.ID, "gemini-3.8-flash-medium", 6*time.Hour); err != nil {
		t.Fatal(err)
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		}
		// The probe could not produce evidence for this account.
		return agent.AccountModelUsage{}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, _ := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain although the subscription brain was runnable")
	}
	if strings.HasPrefix(primary.ID, "byok_") {
		t.Fatalf("@cuan billed the metered key %s because a probe failed to list the catalog", primary.ID)
	}
}

// A text-only brain has no runtime that can open a checkout. Handing it a
// workspace would let it be told to inspect files it cannot read, and a reply
// claiming file evidence would be false. Cuan must resolve no such brain for a
// project turn instead of pretending it can work there.
func TestCuanSkipsTextOnlyBrainForWorkspaceTurn(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureBrainForTest(t, s, agent.ProviderDeepSeek, "fixture-deepseek-key", "deepseek-chat")
	// DeepSeek has no agent runtime, so it can no longer be materialised as a new
	// brain at all. Records created before that rule still exist on disk, though,
	// and the router must keep skipping them rather than leasing a text-only
	// brain for a workspace turn — that is what this test protects.
	if _, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderDeepSeek, "DeepSeek", "deepseek-chat"); err == nil {
		t.Fatal("an endpoint-only provider must not become a new brain")
	} else if !strings.Contains(strings.ToLower(err.Error()), "cannot run tasks") {
		t.Fatalf("rejection must explain why it cannot run tasks: %v", err)
	}
	deepseek := agent.SeedLegacyBYOKAccountForTest(owner, agent.ProviderDeepSeek, "DeepSeek", "deepseek-chat")

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == "byok_deepseek" {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-chat", Remaining: 99}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 0}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, _ := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary != nil && (primary.ID == "byok_deepseek" || primary.ID == deepseek.ID) {
		t.Fatalf("@cuan chose a text-only brain as its primary: %+v", primary)
	}
	if !brainHandlesTurnItself("opencode") || !brainHandlesTurnItself("agy") {
		t.Fatal("runtime harnesses must be treated as able to run a turn themselves")
	}
	if brainHandlesTurnItself("deepseek") || brainHandlesTurnItself("groq") {
		t.Fatal("API-only brains must not be treated as runtime harnesses")
	}
}

// A non-agy brain prints plain text; only the native CLI emits JSON runtime
// events. The decoder must accept both without inventing an event protocol.
func TestNonNativeBrainDirectReplyContract(t *testing.T) {
	// A non-native harness prints the requested reply contract on stdout and the
	// process output goes straight through the coordinator decoder. That is the
	// path a BYOK brain such as OpenCode takes, so it must accept the direct
	// object without an envelope.
	direct := `{"reply":"OpenCode answered this turn","topic_title":"","action":null}`
	out, err := decodeInboxCoordinatorResponseForMode(direct, false, false)
	if err != nil || out != "OpenCode answered this turn" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestDecodeAgyBrainEnvelopeReply(t *testing.T) {
	inner := `{"reply":"agy answered this turn","topic_title":"","action":null}`
	raw, err := json.Marshal(map[string]any{"status": "SUCCESS", "response": inner})
	if err != nil {
		t.Fatal(err)
	}
	got, failure, reason := decodeInboxAgyResult(string(raw), "")
	if failure != "" {
		t.Fatalf("agy envelope was rejected: %s (%s)", failure, reason)
	}
	out, err := decodeInboxCoordinatorResponseForMode(got, false, false)
	if err != nil || out != "agy answered this turn" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// A brain that is quota-limited right now must never be presented as the
// primary for @cuan while another brain is healthy.
func TestCuanSkipsRecordedQuotaLimitedBrain(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	// Record a real limit on the OpenCode brain.
	if err := agent.RecordProviderModelQuotaWithDuration(owner, opencode.ID, "deepseek-flash", 6*3600*1e9); err != nil {
		t.Fatal(err)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 99}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 50}}}
	}
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	primary, _ := s.cuanPoolPrimary(context.Background(), owner, facade, fixtureAccounts(t, owner), "")
	if primary == nil {
		t.Fatal("@cuan resolved no brain although agy has room")
	}
	if primary.ID == opencode.ID {
		t.Fatalf("@cuan picked a brain with a recorded limit over a healthy one")
	}
}

// When every brain is exhausted, @cuan must report no brain rather than fall
// back to its own provider defaults.
func TestCuanReportsNoBrainWhenPoolIsEmpty(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	accounts := fixtureAccounts(t, owner)
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 0}}}
	}
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	if primary, _ := s.cuanPoolPrimary(context.Background(), owner, facade, accounts, ""); primary != nil {
		t.Fatalf("@cuan reported %s although nothing had room", primary.ID)
	}
	// This facade is bound to no account, so its own configured brain is the one
	// honest route left. When every connected account was just proven to have no
	// room, @cuan must report no capacity for those accounts instead of claiming
	// the pool is healthy.
	// A route with -1 is an honest "not measured for this model" claim, which the
	// runtime may still serve; it must never be presented as measured room.
	inFixture := map[string]bool{agyParent.ID: true, agyBackup.ID: true}
	for _, route := range s.providerRoutes(context.Background(), owner, facade, "", false) {
		if !inFixture[route.accountID] || route.provider == "" {
			continue
		}
		if route.remaining > 0 {
			t.Fatalf("@cuan claimed measured room in a pool that has none: %+v", route)
		}
	}
}

// A text-only brain must never be given a checkout: workspace-dependent setup
// would run against a model that cannot read it.
func TestTextOnlyBrainGetsNoWorkspace(t *testing.T) {
	if brainHandlesTurnItself(agent.ProviderDeepSeek) || brainHandlesTurnItself(agent.ProviderGroq) || brainHandlesTurnItself(agent.ProviderOpenRouter) {
		t.Fatal("an API-only provider was classified as a runtime harness")
	}
	for _, runtime := range []string{"agy", "opencode", "antigravity", agent.ProviderAnthropic, agent.ProviderOpenAI, agent.ProviderOpenCode, ""} {
		if !brainHandlesTurnItself(runtime) {
			t.Fatalf("%q must be treated as a runtime harness", runtime)
		}
	}
}

// A reply that breaks the contract on a non-native brain must be reported as a
// reply-contract failure, not as an unreadable provider result.
func TestNonNativeReplyFailureIsRetryable(t *testing.T) {
	for _, failure := range []string{
		"The agent's response could not be validated. Your message and approved work are saved; no new task was started.",
		"The coordinator response could not be validated.",
		// Prod: a review brain answered invalid JSON and the pool logged
		// "non-retryable-class" instead of asking another brain, even though
		// validateReply is the only gate before a verdict is applied.
		"The task review response could not be validated. Saved evidence remains unaccepted.",
		"The regenerated draft could not be validated. No customer message was sent.",
		"The retry response could not be validated. Your original request is saved; no new execution was started.",
		"Could not read the agent's result. Your message is saved.",
	} {
		if !isRetryableReplyFailure(failure) {
			t.Fatalf("%q must be retryable on another brain", failure)
		}
	}
	for _, failure := range []string{
		inboxProviderCapacityWait,
		inboxReviewProviderWaiting,
		"Provider quota is limited. Your message is saved.",
		"Provider timed out. Your message is saved, but the result is unknown. Refresh history. The request will not be rerun automatically.",
		"Check the provider's sign-in status. Your message is saved.",
	} {
		if isRetryableReplyFailure(failure) {
			t.Fatalf("%q must NOT be replayed as a reply retry", failure)
		}
	}
}

// An exhausted pool must never silently run the brain configured on the @cuan
// identity itself: that would answer from Cuan's own defaults while the owner
// believes a connected brain is serving.
func TestCuanExhaustedPoolDoesNotUseItsOwnDefault(t *testing.T) {
	s, _, _, primary, backup, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	for _, p := range []*agent.ProviderAccount{primary, backup} {
		if err := agent.RecordProviderAccountQuotaWithDuration(owner, p.ID, time.Hour, ""); err != nil {
			t.Fatal(err)
		}
	}
	var waitReason string
	out, failure := s.executeInboxWithFailover(context.Background(), owner, &db.Agent{
		ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true,
	}, "Hello", "", "", false, func(kind, message string) {
		if kind == "capacity_wait" {
			waitReason = message
		}
	})
	if out != "" {
		t.Fatalf("@cuan answered %q from its own default while every connected brain was limited", out)
	}
	if failure != inboxQuotaNoBackup {
		t.Fatalf("@cuan reported %q instead of waiting for an exhausted pool", failure)
	}
	if !strings.Contains(waitReason, "No eligible brain route") {
		t.Fatalf("expected a message-specific capacity reason, got %q", waitReason)
	}
}

// A persona that merely calls itself "@cuan" is not the public identity, so it
// must not reach another brain's credentials or span harnesses.
func TestPersonaNamedCuanIsNotPrivileged(t *testing.T) {
	s, _, _, primary, _, primaryHome, _ := setupFailoverFixture(t)
	// @main is a real dedicated agent in this fixture and owns the primary
	// account. Renaming it to "@cuan" must not upgrade that agent into the
	// public identity.
	persona := &db.Agent{ID: "agent_main", Name: "@cuan", Provider: "agy", Harness: "agy",
		ConnectionID: primary.ConnectionID}
	if isPublicCuanIdentity(persona) {
		t.Fatal("a display name must not enable public pool routing")
	}
	home, err := s.inboxAccountProfileHome(context.Background(), primary.OwnerID, persona, primary)
	if home != primaryHome {
		t.Fatalf("a persona named @cuan was routed by display name: home=%q want its own %q err=%v", home, primaryHome, err)
	}
	// The same account through the real facade is legitimate.
	real := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy"}
	if home, err := s.inboxAccountProfileHome(context.Background(), primary.OwnerID, real, primary); err != nil || home != primaryHome {
		t.Fatalf("the real @cuan could not use its pool: home=%q want %q err=%v", home, primaryHome, err)
	}
	foreign := *primary
	foreign.Provider = "commandcode"
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy"}
	if _, err := s.inboxAccountProfileHome(context.Background(), primary.OwnerID, facade, &foreign); err == nil {
		t.Fatal("a stale binding named an account provider the brain does not run")
	}
}

// The production room could not be replied to: every turn was pinned to an
// OpenCode brain whose router balance was empty, so each attempt exited with
// "insufficient credits" and the room reported "The provider could not reply"
// forever, while included Gemini subscriptions had room. A non-native harness
// normally stays pinned because Cuan cannot see whether it touched the
// workspace, but a credit/quota refusal that prints nothing on stdout proves
// the model never ran. That attempt must remain replayable on another brain.
func TestCuanFailsOverFromNonNativeBrainOnCreditRefusal(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	configureBrainForTest(t, s, agent.ProviderAnthropic, "fixture-review-key", "claude-sonnet-test")
	if _, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderAnthropic, "Claude", "claude-sonnet-test"); err != nil {
		t.Fatal(err)
	}
	allowMeteredBrainForTest(t, owner, opencode.ID)
	allowMeteredBrainForTest(t, owner, "byok_anthropic")

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		switch id {
		case opencode.ID:
			// The probe sees the tiny one-token request succeed; the real turn
			// does not, which is exactly what happened in production.
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		case "byok_anthropic":
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "claude-sonnet-test", Remaining: 70}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 0}}}
	}

	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "opencode"),
		[]byte("#!/bin/sh\necho 'insufficient credits for this request, please top up' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	envelope := `{"reply":"Claude answered this turn","topic_title":"","action":null}`
	if err := os.WriteFile(filepath.Join(bin, "claude"),
		[]byte("#!/bin/sh\ncat <<'JSON'\n"+envelope+"\nJSON\n"), 0700); err != nil {
		t.Fatal(err)
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	var trace []string
	out, failure := s.executeInboxWithFailover(context.Background(), owner, facade, "Analyze this project", "", t.TempDir(), false, func(k, v string) {
		trace = append(trace, k+":"+v)
	})
	if failure != "" {
		t.Fatalf("a broke credit balance pinned the room instead of failing over: %q trace=%v", failure, trace)
	}
	if !strings.Contains(out, "Claude answered this turn") {
		t.Fatalf("the brain with a balance did not answer, got %q trace=%v", out, trace)
	}
	if strings.Contains(strings.Join(trace, "\n"), "insufficient credits") {
		t.Fatalf("provider credit diagnostic leaked into the turn: %v", trace)
	}

	// The room's "coba lagi" button sends the message back through the
	// reconciliation stage, which is a tool-free attempt. That path used to
	// treat any nonzero exit as "may have done work" and refused to fail over,
	// so retrying a credit-refused message failed the same way every time even
	// though another brain had room.
	var retryTrace []string
	retryOut, retryFailure := s.executeInboxWithFailover(context.WithValue(context.Background(), inboxRetryReconcileKey{}, true),
		owner, facade, "Re-evaluate the saved message", "", "", false, func(k, v string) {
			retryTrace = append(retryTrace, k+":"+v)
		})
	if retryFailure != "" {
		t.Fatalf("retry (reconciliation) refused to fail over: %q trace=%v", retryFailure, retryTrace)
	}
	if !strings.Contains(retryOut, "Claude answered this turn") {
		t.Fatalf("retry did not reach the healthy brain, got %q trace=%v", retryOut, retryTrace)
	}
	if strings.Contains(retryFailure, "cannot be safely repeated") {
		t.Fatalf("retry still reported an unrepeatable turn: %q", retryFailure)
	}
}

// When a brain's configured model is no longer in the installed CLI catalog, the
// route builder falls back across the catalog. That fallback used to be
// alphabetical, so "-high" won and every such turn silently ran the most
// expensive tier. A tiered family must offer its balanced tier first.
func TestInboxRouteFallsBackToBalancedTierNotAlphabetical(t *testing.T) {
	s, _, registered, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	// Production brains allow model fallback; without it the route builder never
	// walks the catalog at all, which is a different path than the one under test.
	if _, err := agent.SetProviderAccountModelFallback(owner, primary.ID, true); err != nil {
		t.Fatal(err)
	}
	// Mirror production: a pinned model plus an explicit fallback, both retired
	// ids the installed CLI no longer serves, so only the catalog remains. The
	// primary must be set: a fallback only exists as a fallback *from* a model.
	if _, err := agent.UpdateProviderAccountSettings(owner, primary.ID, primary.Label, "gemini-3.8-flash-medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFallbackModel(owner, primary.ID, "gemini-3.8-flash-high"); err != nil {
		t.Fatal(err)
	}
	primary, _ = agent.GetProviderAccount(owner, primary.ID)

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	// The configured model is retired: it never appears in the usage/catalog pair.
	// Feed the ids in the CLI's own printed (alphabetical) order, then let the
	// production ordering run — feeding them pre-sorted for the answer would make
	// this test pass no matter which order the code chooses.
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id != primary.ID {
			return agent.AccountModelUsage{Available: false}
		}
		usage := agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{
			{Model: "gemini-4-hydrogen-high", Remaining: -1},
			{Model: "gemini-4-hydrogen-low", Remaining: -1},
			{Model: "gemini-4-hydrogen-medium", Remaining: -1},
			{Model: "gemini-4-hydrogen-xhigh", Remaining: -1},
		}}
		// Order exactly as production does: FetchRunnableAccountModelUsage sorts
		// the catalog ids before the route builder walks them.
		ids := make([]string, 0, len(usage.Models))
		for _, m := range usage.Models {
			ids = append(ids, m.Model)
		}
		agent.SortModelsForUse(ids)
		byID := map[string]float64{}
		for _, m := range usage.Models {
			byID[m.Model] = m.Remaining
		}
		usage.Models = usage.Models[:0]
		for _, id := range ids {
			usage.Models = append(usage.Models, agent.ModelUsage{Model: id, Remaining: byID[id]})
		}
		return usage
	}

	routes := s.providerRoutes(context.Background(), owner, registered, home, false)
	if len(routes) == 0 {
		t.Fatal("no route offered for a brain whose pinned model was retired")
	}
	if routes[0].model != "gemini-4-hydrogen-medium" {
		t.Fatalf("catalog fallback picked %q, want the balanced tier gemini-4-hydrogen-medium", routes[0].model)
	}
}

// An Auto route names no model, and agy does not report which model it picked
// (its init event omits the model). Attribution must still name the model, not
// the bare brand: "Dijawab oleh Antigravity" hides exactly the fact an owner
// needs when a brain starts misbehaving. The provider's balanced tier is the
// documented Auto default, so it is a truthful, specific label.
func TestAutoRouteAttributionNamesBalancedTier(t *testing.T) {
	if got := autoDefaultModel("agy"); got != "" && !strings.Contains(got, "-") {
		t.Fatalf("unexpected auto default %q", got)
	}
	// Simulate the agy catalog this build actually sees.
	t.Cleanup(func() { agent.DefaultCatalogCache().Invalidate("agy") })
	agent.DefaultCatalogCache().Set("agy", []agent.ModelInfo{
		{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)"},
		{ID: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)"},
		{ID: "gemini-4-hydrogen-medium", DisplayName: "Gemini 4 Hydrogen (Medium)"},
		{ID: "gemini-4-hydrogen-xhigh", DisplayName: "Gemini 4 Hydrogen (XHigh)"},
	})
	if got := autoDefaultModel("agy"); got != "gemini-4-hydrogen-medium" {
		t.Fatalf("auto default = %q, want the balanced tier", got)
	}
	// An untiered catalog keeps the brand: there is no model to name.
	t.Cleanup(func() { agent.DefaultCatalogCache().Invalidate("agy") })
	agent.DefaultCatalogCache().Set("agy", []agent.ModelInfo{{ID: "solo-model", DisplayName: "Solo"}})
	if got := autoDefaultModel("agy"); got != "" {
		t.Fatalf("untiered catalog should not invent a model, got %q", got)
	}
}

// A brain configured for Auto must actually launch Auto. A leftover fallback id
// used to make the route builder take the fallback branch and return before the
// Auto branch, so the brain silently kept launching a stale fallback model — the
// retired id that made every turn fail with "invalid model selection".
func TestAutoBrainDoesNotLaunchRetiredFallback(t *testing.T) {
	s, _, _, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	// Primary cleared to Auto, but the fallback of an older configuration remains.
	if _, err := agent.UpdateProviderAccountSettings(owner, primary.ID, primary.Label, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFallbackModel(owner, primary.ID, "gemini-3.8-flash-high"); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountModelFallback(owner, primary.ID, true); err != nil {
		t.Fatal(err)
	}
	primary, _ = agent.GetProviderAccount(owner, primary.ID)
	if primary.ModelID != "" {
		t.Fatalf("fixture primary should be Auto, got %q", primary.ModelID)
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(context.Context, string, string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{
			{Model: "gemini-4-hydrogen-medium", Remaining: 90},
		}}
	}

	routes := s.providerRoutes(context.Background(), owner, facade, home, false)
	if len(routes) == 0 {
		t.Fatal("an Auto brain resolved no route at all")
	}
	if routes[0].model == "gemini-3.8-flash-high" {
		t.Fatalf("an Auto brain launched its retired fallback id: %+v", routes[0])
	}
	if routes[0].model != "" {
		t.Fatalf("an Auto brain should launch Auto (no model), got %q", routes[0].model)
	}
}

// The gate has to hold even when the stale fallback *is* still in the catalog:
// the point is that Auto means Auto, not "the fallback of an older setting".
func TestAutoBrainIgnoresStaleFallbackEvenWhenCatalogHasIt(t *testing.T) {
	s, _, _, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	if _, err := agent.SetProviderAccountFallbackModel(owner, primary.ID, "gemini-3.8-flash-high"); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.UpdateProviderAccountSettings(owner, primary.ID, primary.Label, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountModelFallback(owner, primary.ID, true); err != nil {
		t.Fatal(err)
	}
	primary, _ = agent.GetProviderAccount(owner, primary.ID)
	if primary.ModelID != "" || primary.FallbackModelID == "" {
		t.Fatalf("fixture should be Auto with a leftover fallback, got primary=%q fallback=%q", primary.ModelID, primary.FallbackModelID)
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	// The stale fallback id is present in the catalog, so addExact would accept it.
	fetchInboxModelUsage = func(context.Context, string, string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{
			{Model: "gemini-3.8-flash-high", Remaining: 90},
			{Model: "gemini-4-hydrogen-medium", Remaining: 90},
		}}
	}
	routes := s.providerRoutes(context.Background(), owner, facade, home, false)
	for _, r := range routes {
		if r.model == "gemini-3.8-flash-high" {
			t.Fatalf("Auto brain fell back to a stale configured id: %+v", routes)
		}
	}
}

// An agent still pinned to an id the CLI dropped must route as Auto instead of
// launching a turn the CLI rejects. This is the per-agent half of the same
// failure that made the cloke room unanswerable.
func TestRetiredAgentModelRoutesAsAuto(t *testing.T) {
	s, _, registered, primary, _, home, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	registered.ModelID = "gemini-2.5-pro"

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-4-hydrogen-medium", Remaining: 90}}}
	}

	routes := s.providerRoutes(context.Background(), owner, registered, home, false)
	if len(routes) == 0 {
		t.Fatal("a retired agent model resolved no route at all")
	}
	for _, r := range routes {
		if r.model == "gemini-1.5-pro" {
			t.Fatalf("a retired model id reached a route: %+v", routes)
		}
	}
	if routes[0].model != "" {
		t.Fatalf("retired agent model should route as Auto, got %q", routes[0].model)
	}
}
