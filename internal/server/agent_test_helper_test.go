package server

import (
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
)

func setupTestServer(t *testing.T) (*Server, db.AgentRepository, *agent.MockProvider) {
	t.Helper()

	cfg := &config.Config{
		AppMode:    "production",
		AuthSecret: "test-auth-secret-phrase-for-unit-testing",
	}

	repo := db.NewMemoryAgentRepository()
	mockProvider := agent.NewMockProvider()

	registry := agent.NewProviderRegistry()
	registry.Register("mock", mockProvider)
	registry.Register("google", mockProvider)

	srv := NewServer(cfg, nil)
	srv.SetAgentRepository(repo)
	srv.SetProviderRegistry(registry)

	return srv, repo, mockProvider
}
