package server

import (
	"net/http"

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

func (s *Server) handleInstallHarnessBinary(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().InstallHarnessBinary(w, r)
}

func (s *Server) handleGetAgentProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().GetAgentProvider(w, r)
}

func (s *Server) handleUpdateAgentProvider(w http.ResponseWriter, r *http.Request) {
	s.aiProviderAPIHandler().UpdateAgentProvider(w, r)
}
