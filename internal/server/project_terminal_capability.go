package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/terminal"
	"github.com/go-chi/chi/v5"
)

const terminalCapabilityPrefix = "cuan-pt-v1."

type projectTerminalCapability struct {
	OwnerID   string `json:"owner"`
	ProjectID string `json:"project"`
	Scope     string `json:"scope"`
	Expires   int64  `json:"expires"`
}

func (s *Server) issueProjectTerminalCapability(ctx context.Context, ownerID, projectID, scope string) (string, error) {
	if s.cfg == nil || s.cfg.AuthSecret == "" || s.authSvc == nil || !validTerminalCapabilityScope(projectID, scope) {
		return "", auth.ErrUnauthorized
	}
	if _, err := s.authSvc.ActiveOwnerByID(ctx, ownerID); err != nil {
		return "", err
	}
	raw, err := json.Marshal(projectTerminalCapability{OwnerID: ownerID, ProjectID: projectID, Scope: scope, Expires: time.Now().Add(auth.SessionDuration).Unix()})
	if err != nil {
		return "", err
	}
	sealed, err := crypto.Encrypt(string(raw), terminalCapabilityPrefix+s.cfg.AuthSecret)
	if err != nil {
		return "", err
	}
	return terminalCapabilityPrefix + sealed, nil
}

func validTerminalCapabilityScope(projectID, scope string) bool {
	taskID := terminal.OwnerTaskFromSessionKey(scope)
	return projectID != "" && taskID != "" && scope == terminal.ProjectSessionKey(projectID, taskID)
}

func (s *Server) projectTerminalCapabilityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := auth.ExtractToken(r)
		if !strings.HasPrefix(token, terminalCapabilityPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		if s.cfg == nil || s.cfg.AuthSecret == "" || s.authSvc == nil || s.projectSvc == nil || len(token) > 4096 {
			respondJSONError(w, http.StatusUnauthorized, "Invalid terminal capability")
			return
		}
		clear, err := crypto.Decrypt(strings.TrimPrefix(token, terminalCapabilityPrefix), terminalCapabilityPrefix+s.cfg.AuthSecret)
		var claims projectTerminalCapability
		if err != nil || json.Unmarshal([]byte(clear), &claims) != nil ||
			claims.Expires <= time.Now().Unix() || !validTerminalCapabilityScope(claims.ProjectID, claims.Scope) {
			respondJSONError(w, http.StatusUnauthorized, "Invalid or expired terminal capability")
			return
		}
		owner, err := s.authSvc.ActiveOwnerByID(r.Context(), claims.OwnerID)
		if err != nil {
			respondJSONError(w, http.StatusUnauthorized, "Terminal owner is unavailable")
			return
		}
		// Dispatch a closed set of routes directly. The credential is never an
		// Owner login session and cannot pass the ordinary auth middleware.
		w.Header().Set("Cache-Control", "no-store")
		routing := chi.NewRouteContext()
		routing.URLParams.Add("id", claims.ProjectID)
		ctx := context.WithValue(auth.ContextWithOwner(r.Context(), owner), chi.RouteCtxKey, routing)
		r = r.WithContext(ctx)
		projectPath := "/api/v1/projects/" + claims.ProjectID
		switch {
		case r.Method == http.MethodGet && r.URL.Path == projectPath:
			p, err := s.projectSvc.Get(ctx, claims.ProjectID)
			if err != nil || p == nil {
				respondJSONError(w, http.StatusNotFound, "Terminal project is unavailable")
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"id": p.ID, "name": p.Name, "default_branch": p.DefaultBranch})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations/github":
			s.writeGitHubConnectionStatus(w, owner.ID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/settings/resend":
			// Status DTO only (masked key, no secrets), mirroring the GitHub
			// status carve-out above, so a project terminal can diagnose the
			// Resend connection it is about to send through.
			s.handleGetResendSettings(w, r)
		case r.Method == http.MethodPost && r.URL.Path == projectPath+"/terminal/send-email":
			s.handleProjectTerminalSendEmail(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/settings/resend/test":
			s.handleTestResendEmail(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations/github/repositories":
			s.listSavedGitHubRepositories(w, r, owner.ID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations/github/repositories/search":
			s.listSavedGitHubRepositoriesSummary(w, r, owner.ID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations/github/pulls":
			if ownerName, repoName, ok := githubReadTarget(w, r); ok {
				s.listSavedGitHubPulls(w, r, owner.ID, ownerName, repoName)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations/github/open-issues":
			if ownerName, repoName, ok := githubReadTarget(w, r); ok {
				s.listSavedGitHubIssues(w, r, owner.ID, ownerName, repoName)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/integrations/github/issues":
			s.createSavedGitHubIssue(w, r, owner.ID)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/integrations/github/issues/close":
			s.closeSavedGitHubIssue(w, r, owner.ID)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/integrations/github/pulls/close":
			s.closeSavedGitHubPullRequest(w, r, owner.ID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/settings/instabox":
			// Status DTO only (masked key), same carve-out shape as Resend/GitHub.
			s.handleGetInstaboxSettings(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/remote-tools":
			// The project's connected remote MCP integrations (e.g. Tebar)
			// belong to the terminal's usable integrations: listing and
			// calling their tools is allowed, connecting/disconnecting
			// them stays Owner-only below.
			r = r.WithContext(context.WithValue(r.Context(), remoteMCPProjectScopeKey{}, claims.ProjectID))
			s.handleListRemoteMCPTools(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/mcp/remote-tools/call":
			r = r.WithContext(context.WithValue(r.Context(), remoteMCPProjectScopeKey{}, claims.ProjectID))
			s.handleExecuteRemoteMCPTool(w, r)
		case r.Method == http.MethodPost && r.URL.Path == projectPath+"/terminal/sync-upstream" && r.URL.Query().Get("mode") == "connected":
			for key, values := range r.URL.Query() {
				if (key != "mode" && key != "branch") || len(values) != 1 {
					respondJSONError(w, http.StatusForbidden, "Fetch only the saved repository of this terminal")
					return
				}
			}
			s.handleProjectTerminalSyncUpstream(w, r)
		case r.Method == http.MethodPost && r.URL.Path == projectPath+"/repo/push":
			var payload struct {
				Branch       string `json:"branch"`
				Commit       string `json:"terminal_commit"`
				Scope        string `json:"terminal_scope"`
				AllowDefault bool   `json:"allow_default"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&payload) != nil || dec.Decode(new(any)) != io.EOF ||
				payload.Scope != claims.Scope || !git.IsCommitHash(payload.Commit) {
				respondJSONError(w, http.StatusForbidden, "Publish only the exact commit from this terminal workspace")
				return
			}
			s.publishProjectTerminalCommit(w, r, claims.ProjectID, payload.Branch, payload.Commit, claims.Scope, payload.AllowDefault)
		default:
			respondJSONError(w, http.StatusForbidden, "This operation is outside the terminal capability")
		}
	})
}
