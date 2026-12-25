package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/deployerapi"
)

func (s *Server) deployerAPI() *deployerapi.Handler {
	return &deployerapi.Handler{Driver: s.deployerDriver, DrainSignal: s.streamDrainSignal}
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().ListDeployments(w, r)
}
func (s *Server) handleGetDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().GetDeployment(w, r)
}
func (s *Server) handleUploadDeploymentZip(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().UploadDeploymentZip(w, r)
}
func (s *Server) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().CreateDeployment(w, r)
}
func (s *Server) handleCreateDeploymentGit(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().CreateDeploymentGit(w, r)
}
func (s *Server) handleStartDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().StartDeployment(w, r)
}
func (s *Server) handleStopDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().StopDeployment(w, r)
}
func (s *Server) handleRestartDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().RestartDeployment(w, r)
}
func (s *Server) handleDeleteDeployment(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().DeleteDeployment(w, r)
}
func (s *Server) handleGetDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	s.deployerAPI().GetDeploymentLogs(w, r)
}
