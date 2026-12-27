package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/auth"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/terminal"
	"github.com/go-chi/chi/v5"
)

func (s *Server) terminalGitSecret() []byte {
	if s.cfg != nil && strings.TrimSpace(s.cfg.AuthSecret) != "" {
		return []byte("cuan-terminal-git:" + s.cfg.AuthSecret)
	}
	return []byte("cuan-terminal-git:dev-ephemeral-secret")
}

func (s *Server) signTerminalGitToken(projectID, ownerID string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	payload := projectID + ":" + ownerID + ":" + strconv.FormatInt(exp, 10)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, s.terminalGitSecret())
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig
}

func (s *Server) verifyTerminalGitToken(token, expectedProjectID string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", false
	}
	mac := hmac.New(sha256.New, s.terminalGitSecret())
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expectedSig, gotSig) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	fields := strings.Split(string(raw), ":")
	if len(fields) != 3 {
		return "", false
	}
	projectID, ownerID, expStr := fields[0], fields[1], fields[2]
	if projectID == "" || ownerID == "" || projectID != expectedProjectID {
		return "", false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", false
	}
	return ownerID, true
}

func (s *Server) projectTerminalGitEnv(r *http.Request, projectID, ownerID string) []string {
	if ownerID == "" || s.projectSvc == nil || projectID == "" {
		return nil
	}
	baseURL := "http://127.0.0.1:8080"
	if s.cfg != nil && strings.TrimSpace(s.cfg.ServerPort) != "" {
		baseURL = "http://127.0.0.1:" + strings.TrimPrefix(strings.TrimSpace(s.cfg.ServerPort), ":")
	}
	if r != nil && strings.HasPrefix(r.Host, "127.0.0.1:") {
		baseURL = "http://" + r.Host
	}
	askpassURL := baseURL + "/api/v1/projects/" + projectID + "/terminal/git-credentials"
	token := s.signTerminalGitToken(projectID, ownerID, 7*24*time.Hour)
	scriptPath, err := terminal.EnsureGitAskpassScript("", projectID, askpassURL, token)
	if err != nil || scriptPath == "" {
		return nil
	}
	return []string{
		"GIT_ASKPASS=" + scriptPath,
		"GIT_TERMINAL_PROMPT=0",
		"CUAN_GIT_ASKPASS_URL=" + askpassURL,
		"CUAN_GIT_ASKPASS_TOKEN=" + token,
	}
}

// projectHasRepositoryToken reports whether the project service can resolve a
// repository credential, preferring its decrypted project token.
func (s *Server) projectHasRepositoryToken(ctx context.Context, projectID string) bool {
	if s.projectSvc == nil || projectID == "" {
		return false
	}
	token, err := s.projectSvc.RepositoryToken(ctx, projectID)
	return err == nil && strings.TrimSpace(token) != ""
}

// projectDeployGitEnv reuses the terminal askpass machinery to build the git
// environment for deployment checkout commands, which run without an HTTP
// request. The terminal-scoped token is signed with the project ID as the
// owner identifier; the git-credentials endpoint scopes by project ID only.
// It returns nil when the project has no stored token, so public
// repositories keep working with anonymous fetch.
func (s *Server) projectDeployGitEnv(ctx context.Context, projectID string) []string {
	if !s.projectHasRepositoryToken(ctx, projectID) {
		return nil
	}
	return s.projectTerminalGitEnv(nil, projectID, projectID)
}

// POST /api/v1/projects/{id}/terminal/rotate-git-token
// Rotates the git askpass token for an existing terminal session without restarting the PTY.
// Overwrites the on-disk config file that cuan-git-askpass reads on every git operation,
// so the very next git push/pull inside the live terminal will use the fresh token.
func (s *Server) handleProjectTerminalRotateGitToken(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" || s.projectSvc == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	owner := auth.GetOwnerFromContext(r.Context())
	if owner == nil {
		respondJSONError(w, http.StatusUnauthorized, "Sign in to Cuan to rotate terminal token")
		return
	}
	baseURL := "http://127.0.0.1:8080"
	if s.cfg != nil && strings.TrimSpace(s.cfg.ServerPort) != "" {
		baseURL = "http://127.0.0.1:" + strings.TrimPrefix(strings.TrimSpace(s.cfg.ServerPort), ":")
	}
	askpassURL := baseURL + "/api/v1/projects/" + projectID + "/terminal/git-credentials"
	newToken := s.signTerminalGitToken(projectID, owner.ID, 7*24*time.Hour)
	if _, err := terminal.EnsureGitAskpassScript("", projectID, askpassURL, newToken); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Failed to rotate git token: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]string{"status": "rotated", "project_id": projectID})
}

// GET /api/v1/projects/{id}/terminal/git-credentials
func (s *Server) handleProjectTerminalGitCredentials(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" || s.projectSvc == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	bearer := auth.ExtractToken(r)
	if _, ok := s.verifyTerminalGitToken(bearer, projectID); !ok {
		respondJSONError(w, http.StatusUnauthorized, "Invalid or expired terminal git credential token")
		return
	}
	token, err := s.projectSvc.RepositoryToken(r.Context(), projectID)
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, projectpkg.ErrProjectNotFound) {
			status = http.StatusNotFound
		}
		respondJSONError(w, status, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]string{"token": token})
}
