package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/observability"
)

func TestGetProjectServerMetricsReturnsLatestUniqueDeploymentServers(t *testing.T) {
	s, projectID := setupTestDeployServer(t)
	ctx := context.Background()

	serverA, serverB := "srv_alpha", "srv_beta"
	s.scriptDeployRepo = cuanDB.NewMemoryScriptDeploymentRepository()
	for _, deployment := range []*cuanDB.ScriptDeployment{
		{ID: "script_alpha_old", ProjectID: projectID, ServerID: &serverA},
		{ID: "script_alpha_new", ProjectID: projectID, ServerID: &serverA},
		{ID: "script_beta", ProjectID: projectID, ServerID: &serverB},
	} {
		if err := s.scriptDeployRepo.CreateDeployment(ctx, deployment); err != nil {
			t.Fatal(err)
		}
	}

	metricRepo := cuanDB.NewMemoryObservabilityRepository()
	for _, metric := range []*cuanDB.ServerMetric{
		{ID: "metric_alpha_old", ServerID: &serverA, CPUPercent: 10},
		{ID: "metric_alpha_new", ServerID: &serverA, CPUPercent: 12.5},
		{ID: "metric_beta", ServerID: &serverB, CPUPercent: 90},
	} {
		if err := metricRepo.RecordServerMetric(ctx, metric); err != nil {
			t.Fatal(err)
		}
	}
	s.obsMetricsCollector = observability.NewMetricsCollector(metricRepo)

	r := chi.NewRouter()
	r.Get("/api/v1/projects/{id}/server-metrics", s.handleGetProjectServerMetrics)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projectID+"/server-metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var response struct {
		ProjectID string `json:"project_id"`
		Servers   []struct {
			ServerID string `json:"server_id"`
			Latest   *struct {
				CPUPercent float64 `json:"cpu_percent"`
			} `json:"latest"`
		} `json:"servers"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.ProjectID != projectID || len(response.Servers) != 2 {
		t.Fatalf("expected two unique project servers, got %+v", response)
	}
	seen := map[string]float64{}
	for _, server := range response.Servers {
		if server.Latest == nil {
			t.Fatalf("expected cached metrics for %s", server.ServerID)
		}
		seen[server.ServerID] = server.Latest.CPUPercent
	}
	if seen[serverA] != 12.5 || seen[serverB] != 90 {
		t.Fatalf("expected latest cached telemetry per server, got %+v", seen)
	}
}
