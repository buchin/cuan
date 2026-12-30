package server

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// handleTaskAgentEnvironmentImport accepts the secret as an opaque request
// body and writes it only to the project bound to the authenticated task.
func (s *Server) handleTaskAgentEnvironmentImport(w http.ResponseWriter, r *http.Request) {
	_, detail, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}
	projectID := strings.TrimSpace(detail.ProjectID)
	if projectID == "" {
		respondJSONError(w, http.StatusForbidden, "task must be bound to a registered project")
		return
	}
	policy := executionpolicy.FromInstructions(detail.Instructions)
	if detail.ExecutionCategory == task.ExecutionCategoryReadOnly ||
		(policy.ReadOnlyRepository && detail.ExecutionCategory != task.ExecutionCategoryOps) {
		respondJSONError(w, http.StatusForbidden, "read-only tasks cannot update project environment")
		return
	}
	key := strings.TrimSpace(r.Header.Get("X-Cuan-Environment-Key"))
	if !project.ValidEnvironmentKey(key) {
		respondJSONError(w, http.StatusBadRequest, "invalid project environment key")
		return
	}
	value, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32*1024))
	if err != nil || len(value) == 0 {
		respondJSONError(w, http.StatusBadRequest, "project environment value is empty or too large")
		return
	}
	// File imports commonly include a trailing line ending; remove only that
	// transport delimiter while preserving all other bytes for validation.
	value = []byte(strings.TrimSuffix(strings.TrimSuffix(string(value), "\n"), "\r"))
	if len(value) == 0 {
		respondJSONError(w, http.StatusBadRequest, "project environment value is empty or too large")
		return
	}
	savedAt, err := s.projectSvc.ImportEnvironmentSecret(r.Context(), projectID, key, string(value))
	if err != nil {
		switch {
		case errors.Is(err, project.ErrEnvironmentSecretConflict):
			respondJSONError(w, http.StatusConflict, "project environment key already exists")
		case errors.Is(err, project.ErrSettingsConflict):
			respondJSONError(w, http.StatusConflict, "project changed while saving; retry after reviewing its environment")
		case errors.Is(err, project.ErrProjectNotFound):
			respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		default:
			respondJSONError(w, http.StatusBadRequest, "project environment could not be saved")
		}
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"key": key, "status": "stored", "stored_at": savedAt,
		"redacted_preview": "••••",
	})
}
