package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
)

type projectServerMetricSnapshot struct {
	ServerID string                   `json:"server_id"`
	Latest   *cuanDB.ServerMetricDTO  `json:"latest,omitempty"`
	Samples  []cuanDB.ServerMetricDTO `json:"samples,omitempty"`
}

func (s *Server) projectServerMetricSnapshots(r *http.Request, projectID string, limit int) ([]projectServerMetricSnapshot, error) {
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
			metrics, metricErr := s.obsMetricsCollector.ListServerMetrics(r.Context(), serverID, limit)
			if metricErr != nil {
				return nil, metricErr
			}
			if len(metrics) > 0 {
				latest := metrics[0]
				snapshot.Latest = &latest
				if limit > 1 {
					snapshot.Samples = metrics
				}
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
	s.writeProjectServerMetrics(w, r, projectID, "project_server_assignments")
}

func (s *Server) writeProjectServerMetrics(w http.ResponseWriter, r *http.Request, projectID, scope string) {
	limit := 1
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 30 {
			respondJSONError(w, http.StatusBadRequest, "limit must be an integer from 1 to 30")
			return
		}
		limit = n
	}
	snapshots, err := s.projectServerMetricSnapshots(r, projectID, limit)
	if err != nil {
		if err == errProjectServerMetricsUnavailable {
			respondJSONError(w, http.StatusServiceUnavailable, "project server metrics are unavailable")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not read project server metrics")
		return
	}
	status := "no_assigned_servers"
	if len(snapshots) > 0 {
		status = "no_cached_samples"
		for _, snapshot := range snapshots {
			if snapshot.Latest != nil {
				status = "cached_samples_available"
				break
			}
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project_id":   projectID,
		"servers":      snapshots,
		"scope":        scope,
		"status":       status,
		"sample_limit": limit,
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
	s.writeProjectServerMetrics(w, r, projectID, "bound_project")
}
