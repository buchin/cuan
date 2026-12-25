package server

import (
	"context"
	"net/http"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/server/aiproviderapi"
)

func (s *Server) aiProviderAPIHandler() *aiproviderapi.Handler {
	return &aiproviderapi.Handler{
		Store:            s.AIProviderStore(),
		BinaryManager:    s.BinaryManager(),
		ProviderRegistry: s.ProviderRegistry(),
		CatalogCache:     s.CatalogCache(),
		AgentRepo:        s.agentRepo,
		RequireOwner:     s.requireOwnerRole,
	}
}

func (s *Server) handleListAIProviders(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().ListAIProviders(w, r)
}

func (s *Server) handleSaveAIProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().SaveAIProvider(w, r)
}

func (s *Server) handleTestAIProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().TestAIProvider(w, r)
}

func (s *Server) handleFetchAIProviderModels(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().FetchAIProviderModels(w, r)
}

func (s *Server) fetchDynamicProviderModels(ctx context.Context, providerID, baseURL, apiKey string, refresh bool) []agent.ModelInfo {
	return s.aiProviderAPIHandler().FetchDynamicProviderModels(ctx, providerID, baseURL, apiKey, refresh)
}

func parseDiscoveredModels(body []byte, provider string) []agent.ModelInfo {
	return aiproviderapi.ParseDiscoveredModels(body, provider)
}

func (s *Server) handleInstallHarnessBinary(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().InstallHarnessBinary(w, r)
}

func bmInstallerAvailable(name string) bool {
	return aiproviderapi.BMInstallerAvailable(name)
}

func (s *Server) handleGetAgentProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().GetAgentProvider(w, r)
}

func (s *Server) handleUpdateAgentProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().UpdateAgentProvider(w, r)
}
