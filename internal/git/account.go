package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

var (
	ErrRepoInvalid    = errors.New("enter a valid GitHub repository name")
	ErrRepoPermission = errors.New("the saved GitHub connection cannot create repositories; reconnect GitHub with repo scope")
	ErrRepoConflict   = errors.New("a GitHub repository with this name already exists or could not be created")
)

var validGitHubRepoName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

type CreateRepositoryRequest struct {
	Name        string
	Description string
	Private     bool
	AutoInit    bool
	Token       string
}

type CreatedRepository struct {
	ID            int64  `json:"id,omitempty"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	HTMLURL       string `json:"html_url"`
	CloneURL      string `json:"clone_url"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Size          int    `json:"size,omitempty"`
}

// GetRepository inspects an existing GitHub repository through the saved token.
func (c *Client) GetRepository(ctx context.Context, owner, name, token string) (*CreatedRepository, error) {
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	if owner == "" || name == "." || name == ".." || !validGitHubRepoName.MatchString(name) {
		return nil, ErrRepoInvalid
	}
	response, err := c.doGitHubAPI(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s", owner, name), token, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		var repo CreatedRepository
		if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&repo) != nil || repo.FullName == "" || repo.HTMLURL == "" {
			return nil, fmt.Errorf("GitHub returned an unreadable repository response.")
		}
		return &repo, nil
	case http.StatusUnauthorized:
		return nil, ErrAccessDenied
	case http.StatusForbidden:
		return nil, ErrRepoPermission
	case http.StatusNotFound:
		return nil, ErrRepoNotFound
	default:
		return nil, fmt.Errorf("GitHub could not inspect the repository (HTTP %d). Try again.", response.StatusCode)
	}
}

// Account identifies the authenticated GitHub user without exposing credentials.
type Account struct {
	ID    int64  `json:"id,omitempty"`
	Login string `json:"login"`
	Name  string `json:"name"`
}
type AccountRepository struct {
	FullName      string `json:"full_name"`
	CloneURL      string `json:"clone_url"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Permissions   struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func (c *Client) doGitHubAPI(ctx context.Context, method, path, token string, payload any) (*http.Response, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiBaseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cuan")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Credentials must never follow redirects to a different endpoint.
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub is unavailable. Try again.")
	}
	return response, nil
}

func (c *Client) accountRequest(ctx context.Context, path, token string, target any) error {
	response, err := c.doGitHubAPI(ctx, http.MethodGet, path, token, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == 401 || response.StatusCode == 403 {
		return ErrAccessDenied
	}
	if response.StatusCode != 200 {
		return fmt.Errorf("GitHub could not complete the request (HTTP %d). Try again.", response.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(target) != nil {
		return fmt.Errorf("GitHub returned an unreadable response. Try again.")
	}
	return nil
}

// CreateRepository creates a repository under the authenticated GitHub user's
// account using the stored connection token without exposing credentials.
func (c *Client) CreateRepository(ctx context.Context, req CreateRepositoryRequest) (*CreatedRepository, error) {
	name := strings.TrimSpace(req.Name)
	if name == "." || name == ".." || !validGitHubRepoName.MatchString(name) {
		return nil, ErrRepoInvalid
	}
	payload := map[string]any{
		"name":      name,
		"private":   req.Private,
		"auto_init": req.AutoInit,
	}
	if desc := strings.TrimSpace(req.Description); desc != "" {
		payload["description"] = desc
	}
	response, err := c.doGitHubAPI(ctx, http.MethodPost, "/user/repos", req.Token, payload)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusCreated, http.StatusOK:
		var created CreatedRepository
		if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&created) != nil || created.FullName == "" || created.HTMLURL == "" {
			return nil, fmt.Errorf("GitHub created the repository but its response was unreadable.")
		}
		return &created, nil
	case http.StatusUnauthorized:
		return nil, ErrAccessDenied
	case http.StatusForbidden:
		return nil, ErrRepoPermission
	case http.StatusUnprocessableEntity:
		return nil, ErrRepoConflict
	default:
		return nil, fmt.Errorf("GitHub could not create the repository (HTTP %d). Try again.", response.StatusCode)
	}
}
func (c *Client) Account(ctx context.Context, token string) (Account, error) {
	var account Account
	err := c.accountRequest(ctx, "/user", token, &account)
	if err == nil && account.Login == "" {
		err = fmt.Errorf("GitHub returned no account identity")
	}
	return account, err
}

// AccountRepositories returns a bounded page; callers retain pagination controls.
func (c *Client) AccountRepositories(ctx context.Context, token string, page int) ([]AccountRepository, error) {
	if page < 1 || page > 1000 {
		return nil, fmt.Errorf("Invalid repository page")
	}
	repos := []AccountRepository{}
	err := c.accountRequest(ctx, fmt.Sprintf("/user/repos?per_page=50&page=%d&sort=updated&affiliation=owner,collaborator,organization_member", page), token, &repos)
	return repos, err
}
