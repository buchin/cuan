package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/provisionerapi"
)

type (
	ProvisionDBRequestBody = provisionerapi.ProvisionDBRequestBody
	GenerateEnvRequestBody = provisionerapi.GenerateEnvRequestBody
)

func (s *Server) provisionerAPI() *provisionerapi.Handler {
	secret := ""
	if s.cfg != nil {
		secret = s.cfg.AuthSecret
	}
	return &provisionerapi.Handler{
		Engine:           s.provisionerEngine,
		DBRepo:           s.provisionedDBRepo,
		ScriptDeployRepo: s.scriptDeployRepo,
		ProjectSvc:       s.projectSvc,
		AuthSecret:       secret,
	}
}

func (s *Server) handleProvisionProjectDatabase(w http.ResponseWriter, r *http.Request) {
	s.provisionerAPI().ProvisionProjectDatabase(w, r)
}
func (s *Server) handleGenerateProjectEnv(w http.ResponseWriter, r *http.Request) {
	s.provisionerAPI().GenerateProjectEnv(w, r)
}
func (s *Server) handleGetProjectEnv(w http.ResponseWriter, r *http.Request) {
	s.provisionerAPI().GetProjectEnv(w, r)
}
