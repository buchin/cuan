package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/agentapi"
)

type CreateAgentConnectionRequest = agentapi.CreateAgentConnectionRequest

func (s *Server) agentAPI() *agentapi.Handler {
	return &agentapi.Handler{
		AgentRepo:                      s.agentRepo,
		ProjectStudioRepo:              s.projectStudioRepo,
		AuthSvc:                        s.authSvc,
		ProviderRegistry:               s.ProviderRegistry,
		CatalogCache:                   s.CatalogCache,
		AIProviderStore:                s.AIProviderStore,
		AccountOwner:                   s.accountOwner,
		RequireOwnerRole:               s.requireOwnerRole,
		AgentProfileHome:               s.agentProfileHome,
		RollbackAgentRegistration:      s.rollbackAgentRegistration,
		AccountPersonaSuffix:           accountPersonaSuffix,
		OnboardingRuntimePrerequisites: onboardingRuntimePrerequisites,
	}
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleListAgents(w, r)
}
func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleCreateAgent(w, r)
}
func (s *Server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleGetAgent(w, r)
}
func (s *Server) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleUpdateAgent(w, r)
}
func (s *Server) handlePatchAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandlePatchAgent(w, r)
}
func (s *Server) handleGetAgentModelConfig(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleGetAgentModelConfig(w, r)
}
func (s *Server) handleUpdateAgentModelConfig(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleUpdateAgentModelConfig(w, r)
}
func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleDeleteAgent(w, r)
}
func (s *Server) handleListAgentConnections(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleListAgentConnections(w, r)
}
func (s *Server) handleCreateAgentConnection(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleCreateAgentConnection(w, r)
}
func (s *Server) handleGetAgentConnection(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleGetAgentConnection(w, r)
}
func (s *Server) handleDeleteAgentConnection(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleDeleteAgentConnection(w, r)
}
func (s *Server) handleVerifyAgentConnection(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleVerifyAgentConnection(w, r)
}
func (s *Server) handleConnectCLIAgent(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleConnectCLIAgent(w, r)
}
func (s *Server) requireOAuthOwner(w http.ResponseWriter, r *http.Request) bool {
	return s.agentAPI().RequireOAuthOwner(w, r)
}
func (s *Server) handleGetHarnessAuthStatus(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleGetHarnessAuthStatus(w, r)
}
func (s *Server) handleInitHarnessAuth(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleInitHarnessAuth(w, r)
}
func (s *Server) handleCommandCodeAuthCallback(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleCommandCodeAuthCallback(w, r)
}
func (s *Server) handleListProviderModels(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleListProviderModels(w, r)
}
func (s *Server) handleSubmitHarnessAuthCode(w http.ResponseWriter, r *http.Request) {
	s.agentAPI().HandleSubmitHarnessAuthCode(w, r)
}
