package campaignapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/campaign"
	"github.com/buchin/cuan/internal/db"
)

// Handler exposes batch campaign HTTP handlers.
type Handler struct {
	BatchCampaignRepo  db.BatchCampaignRepository
	CampaignRunner     *campaign.MultiProjectRunner
	CampaignAggregator *campaign.RollupAggregator
	ProjectStudioRepo  db.ProjectStudioRepository
	DrainSignal        func() <-chan struct{}
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// handleCreateBatchCampaign creates a new batch campaign.
// Route: POST /api/campaigns
// Aliases: POST /api/v1/campaigns
func (h *Handler) CreateBatchCampaign(w http.ResponseWriter, r *http.Request) {
	if h.BatchCampaignRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "batch campaign repository is unavailable")
		return
	}

	var input db.CreateBatchCampaignInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if err := input.Validate(); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	entity, err := input.ToEntity()
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.BatchCampaignRepo.Create(r.Context(), entity); err != nil {
		if errors.Is(err, db.ErrDuplicateCampaign) {
			respondJSONError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, db.ErrEmptyCampaignTitle) || errors.Is(err, db.ErrInvalidCampaignStatus) || errors.Is(err, db.ErrInvalidUUID) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create batch campaign: "+err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"status":   "success",
		"campaign": entity.ToDTO(),
	})
}

// handleListBatchCampaigns lists campaigns matching query filters (?status=, ?search=, ?limit=, ?offset=).
// Route: GET /api/campaigns
// Aliases: GET /api/v1/campaigns
func (h *Handler) ListBatchCampaigns(w http.ResponseWriter, r *http.Request) {
	if h.BatchCampaignRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "batch campaign repository is unavailable")
		return
	}

	q := r.URL.Query()
	filter := db.BatchCampaignFilter{
		Status: strings.TrimSpace(q.Get("status")),
		Search: strings.TrimSpace(q.Get("search")),
	}

	if limitStr := strings.TrimSpace(q.Get("limit")); limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 {
			filter.Limit = limit
		}
	}
	if offsetStr := strings.TrimSpace(q.Get("offset")); offsetStr != "" {
		if offset, err := strconv.Atoi(offsetStr); err == nil && offset >= 0 {
			filter.Offset = offset
		}
	}

	campaigns, err := h.BatchCampaignRepo.List(r.Context(), filter)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list batch campaigns: "+err.Error())
		return
	}

	dtos := make([]db.BatchCampaignDTO, len(campaigns))
	for i, c := range campaigns {
		dtos[i] = c.ToDTO()
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "success",
		"campaigns": dtos,
		"count":     len(dtos),
	})
}

// handleGetBatchCampaign retrieves a single batch campaign by ID and includes its child subtasks if available.
// Route: GET /api/campaigns/{id}
// Aliases: GET /api/v1/campaigns/{id}
func (h *Handler) GetBatchCampaign(w http.ResponseWriter, r *http.Request) {
	if h.BatchCampaignRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "batch campaign repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "campaign id is required")
		return
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, http.StatusBadRequest, "invalid campaign uuid format")
		return
	}

	c, err := h.BatchCampaignRepo.GetByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrBatchCampaignNotFound) {
			respondJSONError(w, http.StatusNotFound, "batch campaign not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to retrieve batch campaign: "+err.Error())
		return
	}

	resp := map[string]interface{}{
		"status":   "success",
		"campaign": c.ToDTO(),
	}

	// Query child tasks if projectStudioRepo is available
	if h.ProjectStudioRepo != nil {
		tasks, err := h.ProjectStudioRepo.ListTasksByBatchID(r.Context(), id)
		if err == nil {
			taskDTOs := make([]db.ProjectTaskDTO, len(tasks))
			for i, t := range tasks {
				taskDTOs[i] = t.ToDTO()
			}
			resp["tasks"] = taskDTOs
			resp["task_count"] = len(taskDTOs)
		}
	}

	// Include rollup metrics if aggregator is available
	if h.CampaignAggregator != nil {
		rollup := h.CampaignAggregator.GetRollup(id)
		if rollup == nil && h.ProjectStudioRepo != nil {
			rollup, _ = h.CampaignAggregator.RefreshFromRepository(r.Context(), id)
		}
		if rollup != nil {
			resp["rollup"] = rollup
		}
	}

	respondJSON(w, http.StatusOK, resp)
}

// handleExecuteBatchCampaign executes a batch campaign via the isolated multi-project worker pool.
// Route: POST /api/campaigns/{id}/execute
// Aliases: POST /api/v1/campaigns/{id}/execute
func (h *Handler) ExecuteBatchCampaign(w http.ResponseWriter, r *http.Request) {
	if h.BatchCampaignRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "batch campaign repository is unavailable")
		return
	}
	if h.CampaignRunner == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "campaign runner engine is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "campaign id is required")
		return
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, http.StatusBadRequest, "invalid campaign uuid format")
		return
	}

	// Verify campaign existence
	c, err := h.BatchCampaignRepo.GetByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrBatchCampaignNotFound) {
			respondJSONError(w, http.StatusNotFound, "batch campaign not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to verify campaign: "+err.Error())
		return
	}

	// Execute campaign through runner engine
	runResult, err := h.CampaignRunner.ExecuteCampaign(r.Context(), id)
	if err != nil {
		if errors.Is(err, campaign.ErrNoTargetProjectsFound) {
			respondJSONError(w, http.StatusBadRequest, "cannot execute campaign: no matching target projects found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "campaign execution failed: "+err.Error())
		return
	}

	// Re-fetch updated campaign entity
	updated, err := h.BatchCampaignRepo.GetByID(r.Context(), id)
	if err != nil {
		updated = c
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":           "success",
		"campaign_id":      id,
		"campaign":         updated.ToDTO(),
		"total_tasks":      runResult.TotalTasks,
		"completed_tasks":  runResult.CompletedTasks,
		"failed_tasks":     runResult.FailedTasks,
		"peak_concurrency": runResult.PeakConcurrency,
		"duration_ms":      runResult.DurationMs,
		"results":          runResult.Results,
	})
}

// handleGetCampaignRollup retrieves aggregated rollup metrics for a batch campaign.
// Route: GET /api/campaigns/{id}/rollup
// Aliases: GET /api/v1/campaigns/{id}/rollup
func (h *Handler) GetCampaignRollup(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "campaign id is required")
		return
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, http.StatusBadRequest, "invalid campaign uuid format")
		return
	}

	if h.BatchCampaignRepo != nil {
		_, err := h.BatchCampaignRepo.GetByID(r.Context(), id)
		if err != nil {
			if errors.Is(err, db.ErrBatchCampaignNotFound) {
				respondJSONError(w, http.StatusNotFound, "batch campaign not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to get batch campaign: "+err.Error())
			return
		}
	}

	if h.CampaignAggregator == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "campaign aggregator engine is unavailable")
		return
	}

	rollup := h.CampaignAggregator.GetRollup(id)
	if rollup == nil {
		var err error
		rollup, err = h.CampaignAggregator.RefreshFromRepository(r.Context(), id)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to aggregate campaign rollup: "+err.Error())
			return
		}
	}

	if rollup == nil {
		rollup = &campaign.RollupMetrics{
			CampaignID: id,
			Status:     "draft",
			UpdatedAt:  time.Now().UTC(),
		}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "success",
		"campaign_id": id,
		"rollup":      rollup,
	})
}

// handleCampaignEventsSSE streams real-time campaign progress, task status changes,
// and completion events via Server-Sent Events (SSE) with heartbeat and graceful cleanup.
// Route: GET /api/campaigns/{id}/events
// Aliases: GET /api/v1/campaigns/{id}/events
func (h *Handler) CampaignEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		respondJSONError(w, http.StatusInternalServerError, "server-sent events streaming unsupported")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "campaign id is required")
		return
	}
	if !db.IsValidUUID(id) {
		respondJSONError(w, http.StatusBadRequest, "invalid campaign uuid format")
		return
	}

	// Verify campaign existence if repository is configured
	if h.BatchCampaignRepo != nil {
		_, err := h.BatchCampaignRepo.GetByID(r.Context(), id)
		if err != nil {
			if errors.Is(err, db.ErrBatchCampaignNotFound) {
				respondJSONError(w, http.StatusNotFound, "batch campaign not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to retrieve batch campaign: "+err.Error())
			return
		}
	}

	// Ensure campaignAggregator is initialized
	if h.CampaignAggregator == nil {
		h.CampaignAggregator = campaign.NewRollupAggregator(
			campaign.WithAggregatorStudioRepo(h.ProjectStudioRepo),
			campaign.WithAggregatorBatchRepo(h.BatchCampaignRepo),
		)
		if h.CampaignRunner != nil {
			h.CampaignRunner.AddListener(h.CampaignAggregator)
		}
	}

	// Set standard SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	// Subscribe client channel before sending handshake
	clientChan := h.CampaignAggregator.Subscribe(id)
	defer h.CampaignAggregator.Unsubscribe(id, clientChan)

	// Emit initial connection handshake event
	fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"connected\",\"campaign_id\":\"%s\"}\n\n", id)
	flusher.Flush()

	// Emit initial campaign.progress event with current rollup state if available
	initialRollup := h.CampaignAggregator.GetRollup(id)
	if initialRollup == nil && h.ProjectStudioRepo != nil {
		initialRollup, _ = h.CampaignAggregator.RefreshFromRepository(r.Context(), id)
	}
	if initialRollup != nil {
		dataBytes, err := json.Marshal(campaign.CampaignProgressData{
			CampaignID: id,
			Rollup:     initialRollup,
			Timestamp:  time.Now().UTC(),
		})
		if err == nil {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", campaign.EventCampaignProgress, string(dataBytes))
			flusher.Flush()
		}
	}

	// Heartbeat ticker (15s default interval emitting ": ping\n\n")
	ticker := time.NewTicker(h.CampaignAggregator.HeartbeatInterval())
	defer ticker.Stop()

	for {
		select {
		case <-h.DrainSignal():
			return
		case <-r.Context().Done():
			// Client disconnected gracefully; deferred unsubscribe will clean up channel and map
			return

		case <-ticker.C:
			// Send heartbeat comment as requested (: ping\n\n)
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()

		case ev, ok := <-clientChan:
			if !ok {
				return
			}
			dataBytes, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(dataBytes))
			flusher.Flush()
		}
	}
}
