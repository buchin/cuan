package server

import (
	"context"
	"testing"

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
