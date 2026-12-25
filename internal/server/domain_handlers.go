package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/domainapi"
)

// CreateCustomDomainRequest defines the payload for registering a custom domain to a deployment.
type CreateCustomDomainRequest = domainapi.CreateCustomDomainRequest

// DNSInstructionDetail describes the DNS record to configure at registrar / DNS provider.
type DNSInstructionDetail = domainapi.DNSInstructionDetail

// CustomDomainInstructions packages actionable DNS setup guidance for users.
type CustomDomainInstructions = domainapi.CustomDomainInstructions

func (s *Server) domainAPIHandler() *domainapi.Handler {
	baseDomain := ""
	if s.cfg != nil {
		baseDomain = s.cfg.BaseDomain
	}
	return &domainapi.Handler{
		DomainRepo:     s.domainRepo,
		DNSVerifier:    s.dnsVerifier,
		DeployerDriver: s.deployerDriver,
		ServerRepo:     s.serverRepo,
		CaddyRouter:    s.caddyRouter,
		BaseDomain:     baseDomain,
	}
}

func (s *Server) buildDNSInstructions(domainName, verificationToken string) CustomDomainInstructions {
	return s.domainAPIHandler().BuildDNSInstructions(domainName, verificationToken)
}

func (s *Server) handleCreateDeploymentDomain(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().CreateDeploymentDomain(w, r)
}

func (s *Server) handleListDeploymentDomains(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().ListDeploymentDomains(w, r)
}

func (s *Server) handleListDomains(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().ListDomains(w, r)
}

func (s *Server) handleGetDomain(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().GetDomain(w, r)
}

func (s *Server) handleVerifyDomain(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().VerifyDomain(w, r)
}

func (s *Server) handleDeleteDomain(w http.ResponseWriter, r *http.Request) {
	s.domainAPIHandler().DeleteDomain(w, r)
}
