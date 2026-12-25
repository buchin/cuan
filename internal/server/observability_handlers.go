package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/observabilityapi"
)

// DeploymentHealthResponse represents the consolidated health and uptime report for a deployment.
type DeploymentHealthResponse = observabilityapi.DeploymentHealthResponse

// CreateAlertChannelPayload defines the JSON body for registering an alert channel.
type CreateAlertChannelPayload = observabilityapi.CreateAlertChannelPayload

func (s *Server) observabilityAPIHandler() *observabilityapi.Handler {
	return &observabilityapi.Handler{
		DeployerDriver:      s.deployerDriver,
		ServerRepo:          s.serverRepo,
		ObsRepo:             s.obsRepo,
		ObsHealthPoller:     s.obsHealthPoller,
		ObsMetricsCollector: s.obsMetricsCollector,
		ObsAlertDispatcher:  s.obsAlertDispatcher,
		KeyVault:            s.keyVault,
	}
}

func (s *Server) handleGetDeploymentHealth(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().GetDeploymentHealth(w, r)
}

func (s *Server) handleCheckDeploymentHealthNow(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().CheckDeploymentHealthNow(w, r)
}

func (s *Server) handleGetServerMetrics(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().GetServerMetrics(w, r)
}

func (s *Server) handleCreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().CreateAlertChannel(w, r)
}

func (s *Server) handleListAlertChannels(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().ListAlertChannels(w, r)
}

func (s *Server) handleTestAlertChannel(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().TestAlertChannel(w, r)
}

func (s *Server) handleDeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().DeleteAlertChannel(w, r)
}

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	s.observabilityAPIHandler().ListIncidents(w, r)
}
