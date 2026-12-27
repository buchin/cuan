package teamapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
)

// Handler exposes team membership, invitation, and owner-role authorization handlers.
type Handler struct {
	AuthSvc          *auth.Service
	SetSessionCookie func(w http.ResponseWriter, r *http.Request, token string)
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// RequireOwnerRole enforces that an authenticated caller does not hold the "member" role.
func (h *Handler) RequireOwnerRole(w http.ResponseWriter, r *http.Request) bool {
	owner := auth.GetOwnerFromContext(r.Context())
	if owner == nil && h.AuthSvc != nil {
		token := auth.ExtractToken(r)
		if token != "" {
			var err error
			owner, err = h.AuthSvc.ValidateToken(r.Context(), token)
			if err != nil {
				respondJSONError(w, http.StatusUnauthorized, "unauthorized: invalid or expired session")
				return false
			}
		}
	}

	if owner != nil {
		role := strings.ToLower(strings.TrimSpace(owner.Role))
		if role == auth.RoleMember {
			respondJSONError(w, http.StatusForbidden, "forbidden: owner role required")
			return false
		}
	}

	return true
}

func (h *Handler) resolveAuthenticatedOwner(w http.ResponseWriter, r *http.Request) *auth.Owner {
	owner := auth.GetOwnerFromContext(r.Context())
	if owner == nil {
		token := auth.ExtractToken(r)
		if token != "" {
			var err error
			owner, err = h.AuthSvc.ValidateToken(r.Context(), token)
			if err != nil {
				respondJSONError(w, http.StatusUnauthorized, "unauthorized: invalid session")
				return nil
			}
		}
	}
	if owner == nil {
		respondJSONError(w, http.StatusUnauthorized, "unauthorized: authentication required")
		return nil
	}
	if strings.ToLower(strings.TrimSpace(owner.Role)) == auth.RoleMember {
		respondJSONError(w, http.StatusForbidden, "forbidden: owner role required")
		return nil
	}
	return owner
}

// ListTeamMembers lists all team members and pending invitations.
func (h *Handler) ListTeamMembers(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	members, invites, err := h.AuthSvc.ListTeamMembers(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list team members: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":      "success",
		"members":     members,
		"invitations": invites,
	})
}

// CreateTeamInvite creates a new team invitation.
func (h *Handler) CreateTeamInvite(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	owner := h.resolveAuthenticatedOwner(w, r)
	if owner == nil {
		return
	}

	var req auth.CreateInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	resp, err := h.AuthSvc.CreateInvite(r.Context(), owner.ID, req.Email, req.Role)
	if err != nil {
		if errors.Is(err, auth.ErrUserAlreadyExists) {
			respondJSONError(w, http.StatusConflict, "user with this email already exists")
			return
		}
		if errors.Is(err, auth.ErrInvalidInput) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create invite: "+err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, resp)
}

// DeleteTeamInvite deletes a pending team invitation.
func (h *Handler) DeleteTeamInvite(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	if h.resolveAuthenticatedOwner(w, r) == nil {
		return
	}

	inviteID := strings.TrimSpace(chi.URLParam(r, "id"))
	if inviteID == "" {
		respondJSONError(w, http.StatusBadRequest, "invite id is required")
		return
	}

	if err := h.AuthSvc.DeleteInvite(r.Context(), inviteID); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to delete invite: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "invitation deleted successfully",
	})
}

// DeleteTeamMember removes a team member.
func (h *Handler) DeleteTeamMember(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	owner := h.resolveAuthenticatedOwner(w, r)
	if owner == nil {
		return
	}

	memberID := strings.TrimSpace(chi.URLParam(r, "id"))
	if memberID == "" {
		respondJSONError(w, http.StatusBadRequest, "member id is required")
		return
	}

	if owner.ID == memberID {
		respondJSONError(w, http.StatusBadRequest, "cannot delete your own active owner account")
		return
	}

	if err := h.AuthSvc.DeleteMember(r.Context(), memberID); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to delete member: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "team member removed successfully",
	})
}

// AcceptInvite completes onboarding for an invited team member.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	var req auth.AcceptInviteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	resp, err := h.AuthSvc.AcceptInvite(r.Context(), req.Token, req.Name, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvitationNotFound) {
			respondJSONError(w, http.StatusNotFound, "invitation not found or invalid token")
			return
		}
		if errors.Is(err, auth.ErrInvitationAccepted) {
			respondJSONError(w, http.StatusBadRequest, "invitation has already been accepted")
			return
		}
		if errors.Is(err, auth.ErrInvitationExpired) {
			respondJSONError(w, http.StatusBadRequest, "invitation has expired")
			return
		}
		if errors.Is(err, auth.ErrInvalidInput) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, auth.ErrUserAlreadyExists) {
			respondJSONError(w, http.StatusConflict, "user with this email already exists")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to accept invite: "+err.Error())
		return
	}

	if h.SetSessionCookie != nil {
		h.SetSessionCookie(w, r, resp.Token)
	}
	respondJSON(w, http.StatusOK, resp)
}

// VerifyInvite checks whether an invitation token is valid.
func (h *Handler) VerifyInvite(w http.ResponseWriter, r *http.Request) {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "auth service unavailable")
		return
	}

	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		respondJSONError(w, http.StatusBadRequest, "token query parameter is required")
		return
	}

	inv, err := h.AuthSvc.VerifyInvite(r.Context(), token)
	if err != nil {
		if errors.Is(err, auth.ErrInvitationNotFound) {
			respondJSONError(w, http.StatusNotFound, "invitation not found")
			return
		}
		if errors.Is(err, auth.ErrInvitationAccepted) {
			respondJSONError(w, http.StatusBadRequest, "invitation has already been accepted")
			return
		}
		if errors.Is(err, auth.ErrInvitationExpired) {
			respondJSONError(w, http.StatusBadRequest, "invitation has expired")
			return
		}
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"valid":  true,
		"email":  inv.Email,
		"role":   inv.Role,
	})
}
