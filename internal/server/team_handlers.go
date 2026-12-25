package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/server/teamapi"
)

func (s *Server) teamAPIHandler() *teamapi.Handler {
	return &teamapi.Handler{
		AuthSvc:          s.authSvc,
		SetSessionCookie: setSessionCookie,
	}
}

func (s *Server) requireOwnerRole(w http.ResponseWriter, r *http.Request) bool {
	return s.teamAPIHandler().RequireOwnerRole(w, r)
}

func (s *Server) handleListTeamMembers(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().ListTeamMembers(w, r)
}

func (s *Server) handleCreateTeamInvite(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().CreateTeamInvite(w, r)
}

func (s *Server) handleDeleteTeamInvite(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().DeleteTeamInvite(w, r)
}

func (s *Server) handleDeleteTeamMember(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().DeleteTeamMember(w, r)
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().AcceptInvite(w, r)
}

func (s *Server) handleVerifyInvite(w http.ResponseWriter, r *http.Request) {
	s.teamAPIHandler().VerifyInvite(w, r)
}

// registerTeamV1Routes mounts team collaboration endpoints inside /api/v1 router.
func (s *Server) registerTeamV1Routes(r chi.Router) {
	r.Route("/team", func(tr chi.Router) {
		tr.Get("/members", s.handleListTeamMembers)
		tr.Post("/invites", s.handleCreateTeamInvite)
		tr.Delete("/invites/{id}", s.handleDeleteTeamInvite)
		tr.Delete("/members/{id}", s.handleDeleteTeamMember)
	})
}

// registerTeamRoutes mounts team collaboration endpoints on root router.
func (s *Server) registerTeamRoutes(r chi.Router) {
	r.Route("/api/team", func(tr chi.Router) {
		tr.Get("/members", s.handleListTeamMembers)
		tr.Post("/invites", s.handleCreateTeamInvite)
		tr.Delete("/invites/{id}", s.handleDeleteTeamInvite)
		tr.Delete("/members/{id}", s.handleDeleteTeamMember)
	})
	r.Post("/api/auth/invites/accept", s.handleAcceptInvite)
	r.Get("/api/auth/invites/verify", s.handleVerifyInvite)
}
