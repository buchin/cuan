package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/campaignapi"
)

func (s *Server) campaignAPI() *campaignapi.Handler {
	return &campaignapi.Handler{
		BatchCampaignRepo:  s.batchCampaignRepo,
		CampaignRunner:     s.campaignRunner,
		CampaignAggregator: s.campaignAggregator,
		ProjectStudioRepo:  s.projectStudioRepo,
		DrainSignal:        s.streamDrainSignal,
	}
}

func (s *Server) handleCreateBatchCampaign(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().CreateBatchCampaign(w, r)
}
func (s *Server) handleListBatchCampaigns(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().ListBatchCampaigns(w, r)
}
func (s *Server) handleGetBatchCampaign(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().GetBatchCampaign(w, r)
}
func (s *Server) handleExecuteBatchCampaign(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().ExecuteBatchCampaign(w, r)
}
func (s *Server) handleGetCampaignRollup(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().GetCampaignRollup(w, r)
}
func (s *Server) handleCampaignEventsSSE(w http.ResponseWriter, r *http.Request) {
	s.campaignAPI().CampaignEventsSSE(w, r)
}
