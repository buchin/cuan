package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// An API-key brain has no quota RPC: its usage list is the one model the last
// probe ran, never a catalog. Treating absence from that list as "not allowed"
// made an owner's explicit fallback model impossible to use on exactly the
// brains that need one. The fallback route must appear.
func TestBYOKFallbackModelProducesAFallbackRoute(t *testing.T) {
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID

	brain, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderOpenCode, "OpenCode", "apimurah/primary")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := agent.EncryptCredential("sk-route")
	if err != nil {
		t.Fatal(err)
	}
	brain.EncryptedAPIKey = enc
	brain.BaseURL = "https://gateway.example.com/v1"
	if err := agent.SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	brain, err = agent.SetProviderAccountFallbackModel(owner, brain.ID, "apimurah/backup")
	if err != nil {
		t.Fatal(err)
	}
	if brain.FallbackModelID != "apimurah/backup" || !brain.AllowModelFallback {
		t.Fatalf("fallback not saved: model=%q allow=%v", brain.FallbackModelID, brain.AllowModelFallback)
	}
	allowMeteredBrainForTest(t, owner, brain.ID)

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	// Exactly what production reports for a BYOK brain: available, one model.
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "apimurah/primary", Remaining: 100}},
		}
	}

	// The inbox runs on the @cuan facade, and that is where a pooled brain can
	// serve as a fallback. A dedicated agent stays bound to its own harness.
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	routes := s.providerRoutes(context.Background(), owner, registered, "", false)

	var havePrimary, haveFallback bool
	for _, r := range routes {
		if r.accountID != brain.ID {
			continue
		}
		switch r.model {
		case "apimurah/primary":
			havePrimary = true
		case "apimurah/backup":
			haveFallback = true
			if !r.fallback {
				t.Fatal("the backup model route must be marked as a fallback")
			}
		}
	}
	if !havePrimary {
		t.Fatalf("primary route missing: %+v", routes)
	}
	if !haveFallback {
		t.Fatalf("an explicit fallback model must produce a route: %+v", routes)
	}
}

// Without a chosen fallback model nothing is invented from the gateway catalog.
func TestBYOKWithoutFallbackModelInventsNoRoute(t *testing.T) {
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderOpenCode, "OpenCode", "apimurah/primary")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := agent.EncryptCredential("sk-route")
	brain.EncryptedAPIKey = enc
	brain.BaseURL = "https://gateway.example.com/v1"
	if err := agent.SaveProviderAccountCredential(brain); err != nil {
		t.Fatal(err)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "apimurah/primary", Remaining: 100}},
		}
	}
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	for _, r := range s.providerRoutes(context.Background(), owner, registered, "", false) {
		if r.accountID == brain.ID && r.fallback {
			t.Fatalf("a fallback route appeared with no fallback model chosen: %+v", r)
		}
	}
}

// signedInCommandCodeBrain creates a CommandCode brain and writes the CLI sign-in
// that production has, so it is a connected brain rather than one awaiting login.
func signedInCommandCodeBrain(t *testing.T, owner string) *agent.ProviderAccount {
	t.Helper()
	brain, err := agent.EnsureCommandCodeAccount(owner, "CommandCode", "deepseek/deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	home, err := agent.ProviderAccountHome(owner, brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := agent.CommandCodeAuthFilePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"apiKey":"cc-fixture-key","userId":"u1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	verified, err := agent.GetProviderAccount(owner, brain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !verified.CredentialsPresent {
		t.Fatal("fixture sign-in was not recognised")
	}
	return verified
}

// A subscription brain (CommandCode) reported no model list at all: its provider
// has no per-model quota RPC in this build, so /models answered "not available"
// and the owner could never name a fallback — even though the catalog exists,
// including free models that make an ideal fallback.
func TestSubscriptionBrainListsItsCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// An empty isolated PATH keeps this test from running the host account's real
	// CLI. That binary would install/lookup its npm package inside the temporary
	// HOME and leave a ~370 MB npm cache behind, so the test would depend on, and
	// pollute, the machine it runs on. The built-in catalog is what is under test.
	t.Setenv("PATH", t.TempDir())
	account := signedInCommandCodeBrain(t, "owner")
	models, err := agent.ProviderAccountModels(context.Background(), "owner", account.ID)
	if err != nil {
		t.Fatalf("a subscription brain should list its catalog: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("empty catalog")
	}
	for _, m := range models {
		if m.ID == "" {
			t.Fatalf("model with no id: %+v", m)
		}
	}
}

// And its chosen fallback must reach the route list, even though usage reports
// nothing to compare against.
func TestSubscriptionFallbackModelProducesARoute(t *testing.T) {
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain := signedInCommandCodeBrain(t, owner)
	var err error
	brain, err = agent.SetProviderAccountFallbackModel(owner, brain.ID, "deepseek/deepseek-v4.1-pro")
	if err != nil {
		t.Fatal(err)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	// Available with a list that names only the primary: the shape that made
	// absence from the list look like "not allowed". With Available false the
	// guard is skipped entirely, so the test would pass without the fix.
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "deepseek/deepseek-v4.1-flash", Remaining: 100}},
		}
	}
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	var haveFallback bool
	for _, r := range s.providerRoutes(context.Background(), owner, registered, "", false) {
		if r.accountID == brain.ID && r.model == "deepseek/deepseek-v4.1-pro" && r.fallback {
			haveFallback = true
		}
	}
	if !haveFallback {
		t.Fatal("a subscription brain's chosen fallback must produce a fallback route")
	}
}

// A real catalog entry can contain a colon ("reflection/beam:free"). Model-id
// normalisation must leave it intact and the route must still appear, otherwise
// the choice would be saved and then silently ignored at turn time.
func TestSubscriptionFallbackWithColonModelIDProducesRoute(t *testing.T) {
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain := signedInCommandCodeBrain(t, owner)
	brain, err := agent.SetProviderAccountFallbackModel(owner, brain.ID, "reflection/beam:free")
	if err != nil {
		t.Fatalf("a catalog id with a colon must be accepted: %v", err)
	}
	if brain.FallbackModelID != "reflection/beam:free" {
		t.Fatalf("fallback stored as %q", brain.FallbackModelID)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "deepseek/deepseek-v4.1-flash", Remaining: 100}},
		}
	}
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	for _, r := range s.providerRoutes(context.Background(), owner, registered, "", false) {
		if r.accountID == brain.ID && r.model == "reflection/beam:free" && r.fallback {
			return
		}
	}
	t.Fatal("the colon-named fallback model produced no fallback route")
}

// The route must also survive the lease check, which is where a saved fallback
// was dropped in an earlier build. A colon id goes through the same gates.
func TestSubscriptionFallbackRouteSurvivesLease(t *testing.T) {
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain := signedInCommandCodeBrain(t, owner)
	brain, err := agent.SetProviderAccountFallbackModel(owner, brain.ID, "reflection/beam:free")
	if err != nil {
		t.Fatal(err)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _, _ string) agent.AccountModelUsage {
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "deepseek/deepseek-v4.1-flash", Remaining: 100}},
		}
	}
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	var target *inboxAccountRoute
	routes := s.providerRoutes(context.Background(), owner, registered, "", false)
	for i := range routes {
		if routes[i].accountID == brain.ID && routes[i].model == "reflection/beam:free" {
			target = &routes[i]
		}
	}
	if target == nil {
		t.Fatal("fallback route missing before lease")
	}
	release, err := s.leaseProviderRoute(context.Background(), owner, registered, *target)
	if err != nil {
		t.Fatalf("the lease rejected the chosen fallback route: %v", err)
	}
	release()
}

// When a subscription brain's pinned model and its configured fallback are
// both cooling down and the brain has no usage RPC, the account must not
// vanish from the pool: its catalog is enumerated instead, free models first
// (a live CommandCode catalog lists a hundred paid ids ahead of its ":free"
// entries alphabetically, so a plain sort buried the very models that can
// still answer).
func TestCooledSubscriptionBrainEnumeratesFreeCatalogModelsFirst(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	brain := signedInCommandCodeBrain(t, owner)
	brain, err := agent.SetProviderAccountFallbackModel(owner, brain.ID, "deepseek/deepseek-v4.1-pro")
	if err != nil {
		t.Fatal(err)
	}
	brain, err = agent.SetProviderAccountModelFallback(owner, brain.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{brain.ModelID, brain.FallbackModelID} {
		if err := agent.RecordProviderModelQuotaWithDuration(owner, brain.ID, model, 6*time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		if id == brain.ID {
			return agent.AccountModelUsage{Available: false}
		}
		return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-3.8-flash-medium", Remaining: 50}}}
	}
	registered := &db.Agent{
		ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy",
		Enabled: true, ModelID: "gemini-1.5-pro", Status: db.AgentStatusActive,
	}
	var brainRoutes []inboxAccountRoute
	for _, r := range s.providerRoutes(context.Background(), owner, registered, "", false) {
		if r.accountID == brain.ID {
			brainRoutes = append(brainRoutes, r)
		}
	}
	if len(brainRoutes) == 0 {
		t.Fatal("a cooled CommandCode brain with a catalog produced no routes at all")
	}
	if !agent.IsFreeModelID(brainRoutes[0].model) {
		t.Fatalf("first catalog route = %q, want a free model ahead of the paid catalog", brainRoutes[0].model)
	}
	release, err := s.leaseProviderRoute(context.Background(), owner, registered, brainRoutes[0])
	if err != nil {
		t.Fatalf("the enumerated free route was refused at lease: %v", err)
	}
	release()
}

// An image turn whose primary model cannot read images must consider the brain
// fallback the owner named, not only the agent-level fallback. The drawer stores
// its fallback on the brain, so a text-only primary with a vision-capable brain
// fallback still failed the turn.
func TestImageTurnUsesTheBrainFallbackWhenTheAgentHasNone(t *testing.T) {
	_, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	// A subscription brain, like the one in production: the owner's fallback is
	// text-only while the primary can read images, and the reverse must also work.
	brain := signedInCommandCodeBrain(t, owner)
	connID := "conn_profile_vision"
	if err := agent.BindProviderAccount(owner, brain.ID, "agent_vision", connID); err != nil {
		t.Fatal(err)
	}
	// Primary text-only, brain fallback vision-capable: the fallback must be used.
	updated, err := agent.UpdateProviderAccountSettings(owner, brain.ID, brain.Label, "xai/grok-4.5")
	if err != nil {
		t.Fatal(err)
	}
	brain = updated
	if _, err := agent.SetProviderAccountFallbackModel(owner, brain.ID, "deepseek/deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	if picked := pickVisionFallback(owner, "agent_vision", connID, "commandcode", "reflection/beam:free", "", nil); picked != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("the brain fallback was not used: got %q", picked)
	}
	// An agent-level fallback wins when it can read images.
	if picked := pickVisionFallback(owner, "agent_vision", connID, "commandcode", "reflection/beam:free", "claude-sonnet-5-5", nil); picked != "claude-sonnet-5-5" {
		t.Fatalf("agent fallback ignored: got %q", picked)
	}
	// A text-only brain fallback must never be used for an image turn. The
	// primary is set explicitly so it differs from the fallback.
	if _, err := agent.SetProviderAccountFallbackModel(owner, brain.ID, "reflection/beam:free"); err != nil {
		t.Fatal(err)
	}
	if picked := pickVisionFallback(owner, "agent_vision", connID, "commandcode", "reflection/beam:free", "", nil); picked != "" {
		t.Fatalf("a text-only fallback must not be used for an image turn: %q", picked)
	}
}

// A turn carrying an image must never be routed to a model that cannot read it.
// The filter asked the "agy" table about every route, so a CommandCode route was
// judged by Gemini rules instead of its own provider's.
func TestImageTurnKeepsOnlyVisionCapableRoutes(t *testing.T) {
	if got := filterVisionCapableRoutes(context.Background(), "", []inboxAccountRoute{
		{accountID: "a", provider: "commandcode", model: "deepseek/deepseek-v4.1-flash"},
		{accountID: "a", provider: "commandcode", model: "reflection/beam:free"},
		{accountID: "b", provider: "agy", model: "gemini-3.8-flash-medium"},
	}); len(got) == 0 {
		t.Fatal("every route was dropped")
	} else {
		var keptVision, keptText bool
		for _, r := range got {
			if r.model == "deepseek/deepseek-v4.1-flash" {
				keptVision = true
			}
			if r.model == "reflection/beam:free" {
				keptText = true
			}
		}
		if !keptVision {
			t.Fatal("a vision-capable CommandCode route was dropped because it was judged by the agy table")
		}
		if keptText {
			t.Fatal("a text-only model was kept for an image turn")
		}
	}
	// An Auto route carries no model and is left to the provider.
	if got := filterVisionCapableRoutes(context.Background(), "", []inboxAccountRoute{{accountID: "a", provider: "commandcode", model: ""}}); len(got) != 1 {
		t.Fatal("an Auto route should survive the vision filter")
	}
}

// A BYOK route whose model the generic catalog cannot name ("openrouter/free"
// declares vision only in its endpoint's architecture block) must be judged by
// its own endpoint catalog. Judged generically it reads text-only, the image
// turn drops the only verified brain, and the room strands on a misleading
// "AI capacity is temporarily full" while that brain sits idle.
func TestImageTurnKeepsBYOKRouteDeclaredVisionByItsEndpoint(t *testing.T) {
	_, _, _, primary, _, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "openrouter/free", "architecture": map[string]any{"modality": "text+image->text", "input_modalities": []string{"text", "image"}}},
				{"id": "textonly/router", "architecture": map[string]any{"modality": "text->text", "input_modalities": []string{"text"}}},
			},
		})
	}))
	defer endpoint.Close()
	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.DefaultAIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID: agent.ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		BaseURL: endpoint.URL + "/v1", DefaultModel: "openrouter/free", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	brain, err := agent.EnsureBYOKProviderAccount(owner, agent.ProviderOpenCode, "OpenCode", "openrouter/free")
	if err != nil {
		t.Fatal(err)
	}
	got := filterVisionCapableRoutes(context.Background(), owner, []inboxAccountRoute{
		{accountID: brain.ID, provider: "opencode", model: "openrouter/free"},
		{accountID: brain.ID, provider: "opencode", model: "textonly/router"},
	})
	if len(got) != 1 || got[0].model != "openrouter/free" {
		t.Fatalf("endpoint-declared vision route must survive the image filter: %+v", got)
	}
}

// The same mistake appears when an agent's own configured model cannot read an
// image: the fallback is checked against the account's provider, not "agy".
func TestCommandCodeVisionFallbackUsesItsOwnProvider(t *testing.T) {
	if agent.IsModelVisionCapable("agy", "deepseek/deepseek-v4.1-flash") {
		t.Log("agy table happens to match; not a problem by itself")
	}
	if !agent.IsModelVisionCapable("commandcode", "deepseek/deepseek-v4.1-flash") {
		t.Fatal("CommandCode deepseek-v4.1-flash should be vision-capable")
	}
	if agent.IsModelVisionCapable("commandcode", "reflection/beam:free") {
		t.Fatal("reflection/beam:free is text-only")
	}
}
