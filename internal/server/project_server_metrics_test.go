package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	r := chi.NewRouter()
	r.Get("/api/v1/projects/{id}/server-metrics", s.handleGetProjectServerMetrics)
	read := func(query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projectID+"/server-metrics"+query, nil))
		return rec
	}
	empty := read("")
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "no_assigned_servers") {
		t.Fatalf("expected a distinct status for projects without assigned servers: %s", empty.Body.String())
	}
	for _, deployment := range []*cuanDB.ScriptDeployment{
		{ID: "script_alpha_old", ProjectID: projectID, ServerID: &serverA},
		{ID: "script_alpha_new", ProjectID: projectID, ServerID: &serverA},
		{ID: "script_beta", ProjectID: projectID, ServerID: &serverB},
	} {
		if err := s.scriptDeployRepo.CreateDeployment(ctx, deployment); err != nil {
			t.Fatal(err)
		}
	}

	missing := read("")
	if missing.Code != http.StatusOK || !strings.Contains(missing.Body.String(), "no_cached_samples") {
		t.Fatalf("expected a distinct status for assigned servers without samples: %s", missing.Body.String())
	}
	if invalid := read("?limit=31"); invalid.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range sample limit returned HTTP %d", invalid.Code)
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

	rec := read("?limit=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var response struct {
		ProjectID string `json:"project_id"`
		Status    string `json:"status"`
		Servers   []struct {
			ServerID string `json:"server_id"`
			Latest   *struct {
				CPUPercent float64 `json:"cpu_percent"`
			} `json:"latest"`
			Samples []cuanDB.ServerMetricDTO `json:"samples"`
		} `json:"servers"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.ProjectID != projectID || len(response.Servers) != 2 || response.Status != "cached_samples_available" {
		t.Fatalf("expected two unique project servers, got %+v", response)
	}
	seen := map[string]float64{}
	for _, server := range response.Servers {
		if server.Latest == nil {
			t.Fatalf("expected cached metrics for %s", server.ServerID)
		}
		seen[server.ServerID] = server.Latest.CPUPercent
		if server.ServerID == serverA && (len(server.Samples) != 2 || server.Samples[0].CPUPercent != 12.5 || server.Samples[1].CPUPercent != 10) {
			t.Fatalf("expected newest-first history for %s: %+v", server.ServerID, server.Samples)
		}
	}
	if seen[serverA] != 12.5 || seen[serverB] != 90 {
		t.Fatalf("expected latest cached telemetry per server, got %+v", seen)
	}
}
