package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

func computeHmacHex(key, message []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(message)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) resolveProjectDeployWebhookSecret(proj *project.ProjectResponse) string {
	if proj == nil {
		return ""
	}
	if len(proj.Metadata) > 0 {
		var meta map[string]interface{}
		if err := json.Unmarshal(proj.Metadata, &meta); err == nil {
			if sec, ok := meta["deploy_webhook_secret"].(string); ok && strings.TrimSpace(sec) != "" {
				return strings.TrimSpace(sec)
			}
		}
	}
	authSecret := ""
	if s.cfg != nil {
		authSecret = s.cfg.AuthSecret
	}
	if authSecret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(authSecret))
	mac.Write([]byte(proj.ID))
	return "whsec_" + hex.EncodeToString(mac.Sum(nil))[:32]
}

func (s *Server) resolveProjectDeployWebhookURL(proj *project.ProjectResponse) string {
	if publicURL := strings.TrimSpace(os.Getenv("CUAN_PUBLIC_APP_URL")); publicURL != "" {
		return fmt.Sprintf("%s/api/v1/projects/%s/webhooks/deploy", strings.TrimRight(publicURL, "/"), proj.ID)
	}
	domain := "app.cuan.work"
	if s.cfg != nil && s.cfg.BaseDomain != "" && !strings.Contains(s.cfg.BaseDomain, "dojo.cc") && s.cfg.BaseDomain != "localhost" {
		domain = s.cfg.BaseDomain
	}
	scheme := "https"
	if strings.HasPrefix(domain, "localhost") || strings.HasPrefix(domain, "127.0.0.1") {
		scheme = "http"
	}
	return fmt.Sprintf("%s://%s/api/v1/projects/%s/webhooks/deploy", scheme, domain, proj.ID)
}

// handleRevealProjectDeployWebhookSecret returns the signing secret only after
// an explicit Owner UI action. Deployment history remains safe for routine
// polling and MCP diagnostics.
func (s *Server) handleRevealProjectDeployWebhookSecret(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service unavailable")
		return
	}
	proj, err := s.projectSvc.Get(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "could not load project webhook settings")
		return
	}
	secret := s.resolveProjectDeployWebhookSecret(proj)
	if strings.TrimSpace(secret) == "" {
		respondJSONError(w, http.StatusServiceUnavailable, "project webhook secret is unavailable")
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"webhook_secret": secret})
}

// handleProjectDeployWebhook receives Git push webhooks (GitHub, GitLab, or generic) and enqueues a deployment.
// POST /api/v1/projects/{id}/webhooks/deploy
func (s *Server) handleProjectDeployWebhook(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, repoDir, err := s.resolveProjectDeployRepoDir(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve project: %v", err))
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 5*1024*1024))
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "failed to read webhook body")
		return
	}

	// Verify webhook secret / signature (fail closed when secret is unconfigured)
	expectedSecret := s.resolveProjectDeployWebhookSecret(proj)
	if strings.TrimSpace(expectedSecret) == "" {
		respondJSONError(w, http.StatusUnauthorized, "webhook secret is not configured")
		return
	}
	hubSig := r.Header.Get("X-Hub-Signature-256")
	providedSecret := r.URL.Query().Get("secret")
	if providedSecret == "" {
		providedSecret = r.Header.Get("X-Cuan-Deploy-Secret")
	}

	authorized := false
	if hubSig != "" {
		expectedSig := "sha256=" + computeHmacHex([]byte(expectedSecret), body)
		if subtle.ConstantTimeCompare([]byte(hubSig), []byte(expectedSig)) == 1 {
			authorized = true
		}
	} else if providedSecret != "" {
		if subtle.ConstantTimeCompare([]byte(providedSecret), []byte(expectedSecret)) == 1 {
			authorized = true
		}
	}

	if !authorized {
		respondJSONError(w, http.StatusUnauthorized, "invalid webhook signature or secret")
		return
	}

	// Handle GitHub ping / test events
	if r.Header.Get("X-Github-Event") == "ping" {
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":     "ok",
			"event":      "ping",
			"project_id": proj.ID,
			"message":    "Webhook secret verified successfully (pong)",
		})
		return
	}

	var payload GitWebhookPushPayload
	_ = json.Unmarshal(body, &payload)

	settings := project.SettingsFromMetadata(proj.Metadata)

	targetBranch := settings.DeployBranch
	if targetBranch == "" {
		targetBranch = proj.DefaultBranch
	}
	if targetBranch == "" {
		targetBranch = "dev"
	}

	// Filter branch if ref was specified
	branch := targetBranch
	if payload.Ref != "" {
		branch = strings.TrimPrefix(payload.Ref, "refs/heads/")
		if branch != targetBranch {
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"status":  "ignored",
				"message": fmt.Sprintf("Push to branch '%s' ignored; active deployment branch is '%s'", branch, targetBranch),
			})
			return
		}
	}

	// Check if Auto Deploy is enabled
	if !settings.IsAutoDeployEnabled() {
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "ignored",
			"message": "Auto deploy is disabled for this project",
		})
		return
	}

	commitSHA := payload.After
	if commitSHA == "" && payload.HeadCommit != nil {
		commitSHA = payload.HeadCommit.ID
	}
	commitMsg := ""
	author := "Git Webhook"
	if payload.HeadCommit != nil {
		commitMsg = payload.HeadCommit.Message
		if payload.HeadCommit.Author.Name != "" {
			author = payload.HeadCommit.Author.Name
		}
	}
	if author == "Git Webhook" && payload.Pusher != nil && payload.Pusher.Name != "" {
		author = payload.Pusher.Name
	}

	dep, created, err := s.enqueueProjectDeployment(r.Context(), proj, repoDir, branch, commitSHA, commitMsg, author, cuanDB.TriggerSourceWebhook)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to enqueue deployment: %v", err))
		return
	}

	// GitHub retries a delivery and the branch watcher may already have covered
	// this commit. Acknowledging the duplicate is honest: the push is deployed.
	if !created {
		if dep == nil {
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"status":  "deferred_to_native_release",
				"message": "A native release is already running for this project; skipping duplicate webhook build",
			})
			return
		}
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":     "already_deployed",
			"deployment": toDeploymentItem(dep),
			"message":    fmt.Sprintf("Commit %s already has a deployment; not building it twice", dep.ShortSHA),
		})
		return
	}

	msg := "Deployment enqueued and building"
	if dep.Status == cuanDB.DeploymentStatusQueued {
		msg = "Deployment enqueued in project lane"
	}

	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"deployment": toDeploymentItem(dep),
		"message":    msg,
	})
}
