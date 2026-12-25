package server

import (
	"context"
	"net/http"

	"github.com/buchin/cuan/internal/server/instaboxapi"
)

// InstaboxSettings represents the configuration for the remote Instabox browser service.
type InstaboxSettings = instaboxapi.InstaboxSettings

// InstaboxSettingsDTO is the public safe transfer object with zero secret leakage.
type InstaboxSettingsDTO = instaboxapi.InstaboxSettingsDTO

func (s *Server) instaboxAPIHandler() *instaboxapi.Handler {
	authSecret := ""
	workspacesDir := ""
	if s.cfg != nil {
		authSecret = s.cfg.AuthSecret
		workspacesDir = s.cfg.WorkspacesDir
	}
	return &instaboxapi.Handler{
		ProjectIntegrationRepo: s.projectIntegrationRepo,
		AuthSecret:             authSecret,
		WorkspacesDir:          workspacesDir,
	}
}

// GetInstaboxSettings reads encrypted settings from project_integrations repo or local cache.
func (s *Server) GetInstaboxSettings(ctx context.Context) (*InstaboxSettings, error) {
	return s.instaboxAPIHandler().GetSettings(ctx)
}

// SaveInstaboxSettings encrypts and saves Instabox settings to both DB and local fallback cache.
func (s *Server) SaveInstaboxSettings(ctx context.Context, settings *InstaboxSettings) error {
	return s.instaboxAPIHandler().SaveSettings(ctx, settings)
}

func (s *Server) handleGetInstaboxSettings(w http.ResponseWriter, r *http.Request) {
	s.instaboxAPIHandler().GetInstaboxSettingsHandler(w, r)
}

func (s *Server) handleSaveInstaboxSettings(w http.ResponseWriter, r *http.Request) {
	s.instaboxAPIHandler().SaveInstaboxSettingsHandler(w, r)
}

func (s *Server) handleValidateInstaboxEndpoint(w http.ResponseWriter, r *http.Request) {
	s.instaboxAPIHandler().ValidateInstaboxEndpoint(w, r)
}
