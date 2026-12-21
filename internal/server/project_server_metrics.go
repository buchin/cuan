package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
)

type projectServerMetricSnapshot struct {
	ServerID string                  `json:"server_id"`
	Latest   *cuanDB.ServerMetricDTO `json:"latest,omitempty"`
}

func (s *Server) projectServerMetricSnapshots(r *http.Request, projectID string) ([]projectServerMetricSnapshot, error) {
	if s.scriptDeployRepo == nil {
		return nil, errProjectServerMetricsUnavailable
	}
	deployments, err := s.scriptDeployRepo.ListDeploymentsByProjectID(r.Context(), projectID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	snapshots := make([]projectServerMetricSnapshot, 0, len(deployments))
	for _, deployment := range deployments {
		if deployment == nil || deployment.ServerID == nil {
			continue
		}
		serverID := strings.TrimSpace(*deployment.ServerID)
		if serverID == "" {
			continue
		}
		if _, exists := seen[serverID]; exists {
			continue
		}
		seen[serverID] = struct{}{}

		snapshot := projectServerMetricSnapshot{ServerID: serverID}
		if s.obsMetricsCollector != nil {
			metrics, metricErr := s.obsMetricsCollector.ListServerMetrics(r.Context(), serverID, 1)
			if metricErr != nil {
				return nil, metricErr
			}
			if len(metrics) > 0 {
				latest := metrics[0]
				snapshot.Latest = &latest
			}
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

func (s *Server) handleGetProjectServerMetrics(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	snapshots, err := s.projectServerMetricSnapshots(r, projectID)
	if err != nil {
		if err == errProjectServerMetricsUnavailable {
			respondJSONError(w, http.StatusServiceUnavailable, "project server metrics are unavailable")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not read project server metrics")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID,
		"servers":    snapshots,
		"scope":      "project_server_assignments",
	})
}

var errProjectServerMetricsUnavailable = errors.New("project server metrics are unavailable")

func (s *Server) handleTaskAgentReadProjectServerMetrics(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	projectID, ok := s.boundDeploymentProjectID(w, r, boundTaskProjectIDs(latest))
	if !ok {
		return
	}
	snapshots, err := s.projectServerMetricSnapshots(r, projectID)
	if err != nil {
		if err == errProjectServerMetricsUnavailable {
			respondJSONError(w, http.StatusServiceUnavailable, "project server metrics are unavailable")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not read project server metrics")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID,
		"servers":    snapshots,
		"scope":      "bound_project",
	})
}
