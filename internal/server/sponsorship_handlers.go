package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/sponsorshipapi"
)

func (s *Server) sponsorshipAPI() *sponsorshipapi.Handler {
	return &sponsorshipapi.Handler{Service: s.sponsorshipSvc}
}

func (s *Server) handleDojoWebhook(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().DojoWebhook(w, r)
}
func (s *Server) handleUploadSponsorLogo(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().UploadSponsorLogo(w, r)
}
func (s *Server) handleServeSponsorLogo(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().ServeSponsorLogo(w, r)
}
func (s *Server) handleSponsorIntake(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().SponsorIntake(w, r)
}
func (s *Server) handleSponsorCheckout(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().SponsorCheckout(w, r)
}
func (s *Server) handleGetSponsorshipStatus(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().GetSponsorshipStatus(w, r)
}
func (s *Server) handleListBatches(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().ListBatches(w, r)
}
func (s *Server) handleListCurrentSponsors(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().ListCurrentSponsors(w, r)
}
func (s *Server) handleCreateLead(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().CreateLead(w, r)
}
func (s *Server) handleAdminListSponsors(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminListSponsors(w, r)
}
func (s *Server) handleAdminApproveSponsor(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminApproveSponsor(w, r)
}
func (s *Server) handleAdminSyncReadme(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminSyncReadme(w, r)
}
func (s *Server) handleAdminRejectSponsor(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminRejectSponsor(w, r)
}
func (s *Server) handleAdminListSponsorActivities(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminListSponsorActivities(w, r)
}
func (s *Server) handleAdminListLeads(w http.ResponseWriter, r *http.Request) {
	s.sponsorshipAPI().AdminListLeads(w, r)
}
