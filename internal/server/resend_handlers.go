package server

import (
	"context"
	"net/http"

	"github.com/buchin/cuan/internal/resend"
	"github.com/buchin/cuan/internal/server/resendapi"
)

type (
	ResendSettings    = resendapi.ResendSettings
	ResendSettingsDTO = resendapi.ResendSettingsDTO
)

func (s *Server) resendAPI() *resendapi.Service {
	return &resendapi.Service{
		DB:                     s.db,
		Cfg:                    s.cfg,
		AuthSvc:                s.authSvc,
		ProjectSvc:             s.projectSvc,
		ProjectIntegrationRepo: s.projectIntegrationRepo,
		Client:                 &s.resendClient,
		RequireOwnerRole:       s.requireOwnerRole,
		ValidateWebhookSecret: func(secret string) error {
			_, err := newResendWebhook(secret)
			return err
		},
	}
}

func (s *Server) GetResendSettings(ctx context.Context) (*ResendSettings, error) {
	return s.resendAPI().GetResendSettings(ctx)
}
func (s *Server) SaveResendSettings(ctx context.Context, settings *ResendSettings) error {
	return s.resendAPI().SaveResendSettings(ctx, settings)
}
func (s *Server) ResendClient(ctx context.Context) (resend.Client, error) {
	return s.resendAPI().ResendClient(ctx)
}
func (s *Server) SetResendClient(c resend.Client) {
	s.resendAPI().SetResendClient(c)
}
func (s *Server) handleGetResendSettings(w http.ResponseWriter, r *http.Request) {
	s.resendAPI().HandleGetResendSettings(w, r)
}
func (s *Server) handleSaveResendSettings(w http.ResponseWriter, r *http.Request) {
	s.resendAPI().HandleSaveResendSettings(w, r)
}
func (s *Server) handleValidateResendKey(w http.ResponseWriter, r *http.Request) {
	s.resendAPI().HandleValidateResendKey(w, r)
}
func (s *Server) handleTestResendEmail(w http.ResponseWriter, r *http.Request) {
	s.resendAPI().HandleTestResendEmail(w, r)
}
func (s *Server) handleProjectTerminalSendEmail(w http.ResponseWriter, r *http.Request) {
	s.resendAPI().HandleProjectTerminalSendEmail(w, r)
}
