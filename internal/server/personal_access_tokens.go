package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/buchin/cuan/internal/auth"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListPersonalAccessTokens(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	items, err := s.authSvc.ListPersonalAccessTokens(r.Context(), owner)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "could not list access tokens")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]any{"tokens": items, "total": len(items)})
}

func (s *Server) handleCreatePersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	var req auth.CreatePersonalAccessTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, rawToken, err := s.authSvc.CreatePersonalAccessToken(r.Context(), owner, req.Name, req.ExpiresInDays)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidInput) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, auth.ErrUnauthorized) {
			respondJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not create access token")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusCreated, auth.CreatePersonalAccessTokenResponse{
		Token: rawToken,
		Item:  *item,
	})
}

func (s *Server) handleRevokePersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.authSvc.RevokePersonalAccessToken(r.Context(), owner, id); err != nil {
		if errors.Is(err, auth.ErrPersonalAccessTokenNotFound) {
			respondJSONError(w, http.StatusNotFound, "access token not found")
			return
		}
		if errors.Is(err, auth.ErrInvalidInput) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not revoke access token")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": id})
}
