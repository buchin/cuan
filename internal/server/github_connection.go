package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/buchin/cuan/internal/git"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var githubConnectionMu sync.Mutex

func githubConnectionPath(owner string) (string, error) {
	path, err := ownerPreferencesPath(owner)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "github", filepath.Base(path)), nil
}
func (s *Server) handleGitHubConnection(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	path, err := githubConnectionPath(owner)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	if r.Method == http.MethodGet {
		s.writeGitHubConnectionStatus(w, owner)
		return
	}
	if r.Method == http.MethodDelete || r.Method == http.MethodPut {
		s.cancelGitHubDeviceOwner(owner)
	}
	githubConnectionMu.Lock()
	defer githubConnectionMu.Unlock()
	switch r.Method {
	case http.MethodPut:
		var request struct {
			Token string `json:"token"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || len(request.Token) > 4096 {
			respondJSONError(w, 400, "Enter a valid GitHub access token.")
			return
		}
		account, err := git.NewClient().Account(r.Context(), request.Token)
		if err != nil {
			respondJSONError(w, 400, "Could not connect to GitHub. Check the token and try again.")
			return
		}
		scopes, _ := git.NewClient().TokenScopes(r.Context(), request.Token)
		if git.SaveConnectionWithScopes(path, s.cfg.AuthSecret, request.Token, account, scopes) != nil {
			respondJSONError(w, 503, "Could not save GitHub access. Try again.")
			return
		}
		respondJSON(w, 200, map[string]any{"connected": true, "account": account, "issue_scope": git.IssueScopeStatus(scopes)})
	case http.MethodDelete:
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			respondJSONError(w, 503, "Could not disconnect GitHub. Try again.")
			return
		}
		respondJSON(w, 200, map[string]any{"connected": false})
	}
}

func (s *Server) writeGitHubConnectionStatus(w http.ResponseWriter, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	path, err := githubConnectionPath(owner)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	githubConnectionMu.Lock()
	defer githubConnectionMu.Unlock()
	account, _, scopes, err := git.LoadConnectionWithScopes(path, s.cfg.AuthSecret)
	if os.IsNotExist(err) {
		respondJSON(w, 200, map[string]any{"connected": false})
		return
	}
	if err != nil {
		respondJSONError(w, 503, "Saved GitHub access is unavailable. Reconnect GitHub.")
		return
	}
	respondJSON(w, 200, map[string]any{"connected": true, "account": account, "issue_scope": git.IssueScopeStatus(scopes)})
}

func (s *Server) handleGitHubRepositories(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	s.listSavedGitHubRepositories(w, r, owner)
}

// listSavedGitHubRepositories is the shared core behind the Owner API and the
// project-terminal capability dispatch (which supplies the already-verified
// owner instead of re-validating a login token).
func (s *Server) listSavedGitHubRepositories(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > 1000 {
			respondJSONError(w, 400, "Invalid repository page.")
			return
		}
	}
	path, err := githubConnectionPath(owner)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	githubConnectionMu.Lock()
	_, token, err := git.LoadConnection(path, s.cfg.AuthSecret)
	githubConnectionMu.Unlock()
	if err != nil {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	repos, err := git.NewClient().AccountRepositories(r.Context(), token, page)
	if err != nil {
		respondJSONError(w, 502, "Could not load repositories. Check your GitHub connection and try again.")
		return
	}
	respondJSON(w, 200, map[string]any{"repositories": repos, "page": page, "has_more": len(repos) == 50})
}

func (s *Server) handleGitHubRepositoryCreate(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	s.createSavedGitHubRepository(w, r, owner)
}

var errGitHubNotConnected = errors.New("Connect GitHub in Settings first.")

func (s *Server) loadSavedGitHubConnection(owner string) (git.Account, string, *git.Client, int, error) {
	path, err := githubConnectionPath(owner)
	if err != nil {
		return git.Account{}, "", nil, http.StatusServiceUnavailable, errors.New("GitHub connection storage is unavailable.")
	}
	githubConnectionMu.Lock()
	account, token, err := git.LoadConnection(path, s.cfg.AuthSecret)
	githubConnectionMu.Unlock()
	if err != nil {
		return git.Account{}, "", nil, http.StatusConflict, errGitHubNotConnected
	}
	client := git.NewClient()
	client.SetAPIBaseURL(githubAPIBase)
	return account, token, client, http.StatusOK, nil
}

func mapGitHubRepoHTTPStatus(err error) int {
	switch {
	case errors.Is(err, git.ErrRepoInvalid):
		return http.StatusBadRequest
	case errors.Is(err, git.ErrAccessDenied), errors.Is(err, git.ErrRepoPermission):
		return http.StatusForbidden
	case errors.Is(err, git.ErrRepoConflict):
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

func (s *Server) inspectGitHubRepoFromSavedConnection(ctx context.Context, owner, repoOwner, repoName, branch string) (*git.RepositoryInspection, git.Account, int, error) {
	account, token, client, status, err := s.loadSavedGitHubConnection(owner)
	if err != nil {
		return nil, git.Account{}, status, err
	}
	targetOwner := strings.TrimSpace(repoOwner)
	if targetOwner == "" {
		targetOwner = strings.TrimSpace(account.Login)
	}
	inspected, err := client.InspectRepository(ctx, targetOwner, repoName, branch, token)
	if err != nil {
		return nil, account, mapGitHubRepoHTTPStatus(err), err
	}
	return inspected, account, http.StatusOK, nil
}

func (s *Server) createGitHubRepoFromSavedConnection(ctx context.Context, owner, name, description string, isPrivate, autoInit, reuseEmpty bool) (*git.CreatedRepository, int, error) {
	account, token, client, status, err := s.loadSavedGitHubConnection(owner)
	if err != nil {
		return nil, status, err
	}
	repo, err := client.CreateRepository(ctx, git.CreateRepositoryRequest{
		Name:        name,
		Description: description,
		Private:     isPrivate,
		AutoInit:    autoInit,
		Token:       token,
	})
	if err != nil {
		if reuseEmpty && errors.Is(err, git.ErrRepoConflict) && account.Login != "" {
			if existing, gErr := client.GetRepository(ctx, account.Login, name, token); gErr == nil && existing != nil && existing.Size == 0 {
				return existing, http.StatusOK, nil
			}
		}
		return nil, mapGitHubRepoHTTPStatus(err), err
	}
	return repo, http.StatusCreated, nil
}

func (s *Server) createSavedGitHubRepository(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Private     *bool  `json:"private"`
		AutoInit    bool   `json:"auto_init"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil {
		respondJSONError(w, 400, "Enter a valid GitHub repository name.")
		return
	}
	isPrivate := true
	if request.Private != nil {
		isPrivate = *request.Private
	}
	repo, status, err := s.createGitHubRepoFromSavedConnection(r.Context(), owner, request.Name, request.Description, isPrivate, request.AutoInit, false)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{"repository": repo})
}

func (s *Server) configureSharedGitHubAccess() {
	if s.projectSvc == nil {
		return
	}
	s.projectSvc.SetSharedRepositoryAccess(func(ctx context.Context) (string, error) {
		owner, err := s.authSvc.OwnerID(ctx)
		if err != nil {
			return "", err
		}
		path, err := githubConnectionPath(owner)
		if err != nil {
			return "", err
		}
		githubConnectionMu.Lock()
		defer githubConnectionMu.Unlock()
		_, token, err := git.LoadConnection(path, s.cfg.AuthSecret)
		if os.IsNotExist(err) {
			return "", nil
		}
		return token, err
	})
}
