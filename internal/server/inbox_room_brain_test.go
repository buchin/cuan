package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// traceCtx mirrors the context an Inbox turn runs with: the room id travels in
// the request trace, so continuity does not need any new plumbing.
func traceCtx(roomID string) context.Context {
	return context.WithValue(context.Background(), inboxRequestTraceKey{}, inboxRequestTrace{RoomID: roomID})
}

func rememberFixtureBrain(t *testing.T, s *Server, ctx context.Context, brain db.InboxRoomBrain) {
	t.Helper()
	repo, ok := s.ProjectStudioRepository().(db.InboxRoomBrainRepository)
	if !ok {
		t.Fatal("fixture repository cannot persist room brains")
	}
	if err := repo.SaveInboxRoomBrain(ctx, brain); err != nil {
		t.Fatal(err)
	}
}

func fixtureBrain(t *testing.T, s *Server, ctx context.Context, roomID string) (db.InboxRoomBrain, bool) {
	t.Helper()
	repo, ok := s.ProjectStudioRepository().(db.InboxRoomBrainRepository)
	if !ok {
		t.Fatal("fixture repository cannot read room brains")
	}
	brain, found, err := repo.GetInboxRoomBrain(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	return brain, found
}

// Two subscription brains, both healthy. The probe happens to read the backup a
// little higher this minute, so ranking alone would answer a follow-up on a
// brain that never saw the previous turn. The room keeps the brain that answered
// it, because that brain has the conversation the follow-up refers to.
func TestCuanContinuesOnTheBrainThatAnsweredTheRoom(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	for _, acct := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if _, err := agent.UpdateProviderAccountSettings(owner, acct.ID, acct.Label, "gemini-3.8-flash-medium"); err != nil {
			t.Fatal(err)
		}
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		remaining := 40.0
		if id == agyBackup.ID {
			remaining = 90
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: remaining}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	accounts := fixtureAccounts(t, owner)
	roomID := "room-continuity"
	ctx := traceCtx(roomID)
	rememberFixtureBrain(t, s, ctx, db.InboxRoomBrain{
		RoomID: roomID, OwnerID: owner, AccountID: agyParent.ID, Provider: "agy", Model: "gemini-3.8-flash-medium",
	})

	chosen, _, _ := s.cuanPoolPrimary(ctx, owner, accounts, agyParent.ID)
	if chosen == nil || chosen.ID != agyParent.ID {
		t.Fatalf("@cuan left the room's own brain for %v although it could still answer", chosen)
	}

	routes := s.providerRoutes(ctx, owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if routes[0].accountID != agyParent.ID || !routes[0].sticky {
		t.Fatalf("@cuan ranked %s first instead of the room's brain %s: %+v", routes[0].accountID, agyParent.ID, routes)
	}
	// Without the stored brain the same pool ranks the backup first, so the test
	// proves continuity changed the answer rather than the probe.
	ranked, _, _ := s.cuanPoolPrimary(context.Background(), owner, accounts, "")
	if ranked == nil || ranked.ID != agyBackup.ID {
		t.Fatalf("fixture no longer ranks the measured-higher brain first: %v", ranked)
	}
}

// Continuity never outbids cost. A metered key that answered the previous turn
// must not keep the room while a subscription the owner already pays for can
// serve it; that would quietly bill the key for every follow-up.
func TestCuanRoomContinuityDoesNotOutbidCost(t *testing.T) {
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

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "deepseek-flash", Remaining: 100}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 3}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	accounts := fixtureAccounts(t, owner)
	roomID := "room-cost"
	ctx := traceCtx(roomID)
	rememberFixtureBrain(t, s, ctx, db.InboxRoomBrain{
		RoomID: roomID, OwnerID: owner, AccountID: opencode.ID, Provider: agent.HarnessOpenCode, Model: "deepseek-flash",
	})

	chosen, _, _ := s.cuanPoolPrimary(ctx, owner, accounts, opencode.ID)
	if chosen == nil || strings.HasPrefix(chosen.ID, "byok_") {
		t.Fatalf("@cuan kept the metered key %v although a subscription had room", chosen)
	}
	routes := s.providerRoutes(ctx, owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	if strings.HasPrefix(routes[0].accountID, "byok_") {
		t.Fatalf("@cuan ranked the metered key first because it answered the previous turn: %+v", routes)
	}
}

func TestCuanQualityCooldownDoesNotPutOpenRouterAheadOfIncludedBrains(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	configureOpenCodeBrainForTest(t, s)
	opencode, err := agent.EnsureBYOKProviderAccount(owner, agent.HarnessOpenCode, "OpenRouter", "openrouter/free")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if err := agent.RecordProviderModelQualityFailure(owner, account.ID, "", 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == opencode.ID {
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "openrouter/free", Remaining: 100}}}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3-flash", Remaining: 80}}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	if len(routes) < 2 {
		t.Fatalf("expected included and OpenRouter routes, got %+v", routes)
	}
	if routes[0].accountID == opencode.ID || routes[0].costPriority != 0 {
		t.Fatalf("quality cooldown moved the free OpenRouter route ahead of included capacity: %+v", routes[:2])
	}
}

// A room that answered on a catalog model keeps that model, not the account's
// nominal model. Production failover moved a reply from a cooled model to a
// catalog alternative, and the next turn must not walk into the cooled model
// again just to be refused a minute later.
func TestCuanContinuesOnTheModelThatAnswered(t *testing.T) {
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
	}

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		medium, high := 90.0, 20.0
		if id == agyBackup.ID {
			medium, high = 80, 15
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{
			{Model: "gemini-3.8-flash-medium", Remaining: medium},
			{Model: "gemini-3.8-flash-high", Remaining: high},
		}}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	roomID := "room-model"
	ctx := traceCtx(roomID)
	rememberFixtureBrain(t, s, ctx, db.InboxRoomBrain{
		RoomID: roomID, OwnerID: owner, AccountID: agyParent.ID, Provider: "agy", Model: "gemini-3.8-flash-high",
	})

	routes := s.providerRoutes(ctx, owner, facade, "", false)
	if len(routes) == 0 {
		t.Fatal("@cuan resolved no routes")
	}
	top := routes[0]
	if top.accountID != agyParent.ID || top.model != "gemini-3.8-flash-high" || !top.sticky {
		t.Fatalf("@cuan forgot the model that answered this room: top=%+v routes=%+v", top, routes)
	}
}

// The brain is recorded from the route that actually answered, so the next turn
// can continue on it. This is the wiring that makes continuity real rather than
// a preference nobody stores.
func TestCuanRemembersTheBrainThatAnswered(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping CLI turn test in short mode")
	}
	s, _, _, agyParent, agyBackup, home, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	// Give both subscriptions their own model, so the answering route is the
	// parent's own brain and not an Auto route that could be served by either.
	for _, acct := range []*agent.ProviderAccount{agyParent, agyBackup} {
		if _, err := agent.UpdateProviderAccountSettings(owner, acct.ID, acct.Label, "gemini-3.8-flash-medium"); err != nil {
			t.Fatal(err)
		}
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		remaining := 50.0
		if id == agyBackup.ID {
			remaining = 5
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: remaining}}}
	}
	if err := os.WriteFile(filepath.Join(home, "calls"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", ModelID: "gemini-3.8-flash-medium", Enabled: true}
	roomID := "room-remember"
	ctx := traceCtx(roomID)
	var trace []string
	out, failure := s.executeInboxWithFailover(ctx, owner, facade, "Analyze this project", home, "", false, func(k, v string) {
		trace = append(trace, k+":"+v)
	})
	if failure != "" {
		t.Fatalf("@cuan failed although the subscription brain had room: %q trace=%v", failure, trace)
	}
	if out == "" {
		t.Fatalf("expected a reply, got nothing; trace=%v", trace)
	}
	brain, found := fixtureBrain(t, s, ctx, roomID)
	if !found {
		t.Fatalf("the turn answered but the room's brain was never recorded: trace=%v", trace)
	}
	if brain.AccountID != agyParent.ID || brain.Provider != "agy" || brain.Model == "" || brain.OwnerID != owner {
		t.Fatalf("recorded brain does not match the route that answered: %+v", brain)
	}
}

// A record written under another owner must never steer this turn: a reused room
// id would otherwise pin one owner's question to another owner's brain.
func TestCuanIgnoresAnotherOwnersRoomBrain(t *testing.T) {
	s, _, _, agyParent, _, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID
	roomID := "room-owner"
	ctx := traceCtx(roomID)
	rememberFixtureBrain(t, s, ctx, db.InboxRoomBrain{
		RoomID: roomID, OwnerID: "someone-else", AccountID: "acct_stranger", Provider: "agy", Model: "gemini-3.8-flash-medium",
	})
	if _, ok := s.inboxRoomBrain(ctx, owner); ok {
		t.Fatal("another owner's room brain steered this turn")
	}
	if _, ok := s.inboxRoomBrain(context.Background(), owner); ok {
		t.Fatal("a turn without a room id reported continuity")
	}
}
