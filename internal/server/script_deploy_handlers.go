package server

import (
	"context"
	"net/http"

	"github.com/buchin/cuan/internal/server/scriptdeployapi"
)

// ScriptDeployRequestBody specifies parameters for deploying a script.
type ScriptDeployRequestBody = scriptdeployapi.ScriptDeployRequestBody

func (s *Server) scriptDeployAPIHandler() *scriptdeployapi.Handler {
	vaultSecret := ""
	if s.cfg != nil {
		vaultSecret = s.cfg.AuthSecret
	}
	return &scriptdeployapi.Handler{
		ProcessSupervisor: s.processSupervisor,
		ScriptRunner:      s.scriptRunner,
		ScriptDeployRepo:  s.scriptDeployRepo,
		ProvisionedDBRepo: s.provisionedDBRepo,
		VaultSecret:       vaultSecret,
		ProjectDir: func(ctx context.Context, projectID string) string {
			if s.projectSvc != nil {
				if proj, err := s.projectSvc.Get(ctx, projectID); err == nil && proj != nil {
					return proj.LocalPath
				}
			}
			return ""
		},
		DrainSignal: s.streamDrainSignal,
	}
}

func (s *Server) handleScriptDeploy(w http.ResponseWriter, r *http.Request) {
	s.scriptDeployAPIHandler().ScriptDeploy(w, r)
}

func (s *Server) handleScriptDeployLogs(w http.ResponseWriter, r *http.Request) {
	s.scriptDeployAPIHandler().ScriptDeployLogs(w, r)
}

func (s *Server) handleScriptDeployRestart(w http.ResponseWriter, r *http.Request) {
	s.scriptDeployAPIHandler().ScriptDeployRestart(w, r)
}

func (s *Server) handleScriptDeployStatus(w http.ResponseWriter, r *http.Request) {
	s.scriptDeployAPIHandler().ScriptDeployStatus(w, r)
}
