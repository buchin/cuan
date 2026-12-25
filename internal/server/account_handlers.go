package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/server/accountapi"
)

var fetchSettingsModelUsage = agent.FetchAccountModelUsage

func (s *Server) accountAPIHandler() *accountapi.Handler {
	return &accountapi.Handler{
		AuthSvc:               s.authSvc,
		AgentRepo:             s.agentRepo,
		RequireOwner:          s.requireOwnerRole,
		OwnedAgentProfileHome: s.ownedAgentProfileHome,
		FetchModelUsage:       fetchSettingsModelUsage,
	}
}

func (s *Server) authenticateOwner(w http.ResponseWriter, r *http.Request) *auth.Owner {
	return s.accountAPIHandler().AuthenticateOwner(w, r)
}

func (s *Server) accountOwner(w http.ResponseWriter, r *http.Request) string {
	owner := s.authenticateOwner(w, r)
	if owner == nil {
		return ""
	}
	return owner.ID
}

func sanitizeAccounts(accounts []*agent.ProviderAccount) []*agent.ProviderAccount {
	return accountapi.SanitizeAccounts(accounts)
}

func sanitizeAccount(a *agent.ProviderAccount) *agent.ProviderAccount {
	return accountapi.SanitizeAccount(a)
}

func (s *Server) handleListProviderAccounts(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ListProviderAccounts(w, r)
}

func (s *Server) handleCreateProviderAccount(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().CreateProviderAccount(w, r)
}

func (s *Server) handleProviderAccountAuthInit(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountAuthInit(w, r)
}

func (s *Server) handleProviderAccountAuthCode(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountAuthCode(w, r)
}

func (s *Server) handleVerifyProviderAccount(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().VerifyProviderAccount(w, r)
}

func (s *Server) handleProviderAccountFailover(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountFailover(w, r)
}

func (s *Server) handleProviderAccountUsage(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountUsage(w, r)
}

func (s *Server) handleProviderAccountModels(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountModels(w, r)
}

func (s *Server) handleDeleteProviderAccount(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().DeleteProviderAccount(w, r)
}

func (s *Server) handleUpdateProviderAccountSettings(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().UpdateProviderAccountSettings(w, r)
}

func (s *Server) handleProviderAccountRouting(w http.ResponseWriter, r *http.Request) {
	s.accountAPIHandler().ProviderAccountRouting(w, r)
}
