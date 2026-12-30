package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListSharedEnv(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project service unavailable")
		return
	}
	keys, err := s.projectSvc.ListSharedEnvironmentKeys(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) handleUpsertSharedEnv(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project service unavailable")
		return
	}
	var req struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if len(req.Values) == 0 {
		respondJSONError(w, http.StatusBadRequest, "At least one secret entry is required")
		return
	}
	if err := s.projectSvc.UpsertSharedEnvironmentSecrets(r.Context(), req.Values); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	keys := make([]string, 0, len(req.Values))
	for k := range req.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	respondJSON(w, http.StatusOK, map[string]any{"saved": keys})
}

func (s *Server) handleDeleteSharedEnv(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project service unavailable")
		return
	}
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if key == "" {
		respondJSONError(w, http.StatusBadRequest, "Secret key is required")
		return
	}
	if err := s.projectSvc.DeleteSharedEnvironmentSecret(r.Context(), key); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"deleted": key})
}
