package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ErrRepoInvalid    = errors.New("enter a valid GitHub repository name")
	ErrRepoPermission = errors.New("the saved GitHub connection cannot create repositories; reconnect GitHub with repo scope")
	ErrRepoConflict   = errors.New("a GitHub repository with this name already exists or could not be created")
)

var validGitHubRepoName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

var validGitHubArchiveRef = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)

// OpenRepositoryArchive returns a streaming archive response from GitHub.
// The Owner token is sent only to the configured API origin; redirects are
// followed without credentials and only to GitHub's archive hosts.
func (c *Client) OpenRepositoryArchive(ctx context.Context, owner, name, format, ref, token string) (*http.Response, error) {
	owner, name = strings.TrimSpace(owner), strings.TrimSpace(name)
	if !IsValidGitHubRepoName(owner) || !IsValidGitHubRepoName(name) {
		return nil, ErrRepoInvalid
	}
	if format != "tarball" && format != "zipball" {
		return nil, ErrRepoInvalid
	}
	ref = strings.TrimSpace(ref)
	if ref != "" {
		if !validGitHubArchiveRef.MatchString(ref) || strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".lock") || strings.Contains(ref, "@{") {
			return nil, ErrRepoInvalid
		}
		for _, seg := range strings.Split(ref, "/") {
			if seg == "" || seg == "." {
				return nil, ErrRepoInvalid
			}
		}
	}
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	if c == nil || c.apiBaseURL == "" {
		return nil, errors.New("GitHub archive access is unavailable.")
	}
	archivePath := fmt.Sprintf("/repos/%s/%s/%s", url.PathEscape(owner), url.PathEscape(name), format)
	escapedArchivePath := archivePath
	if ref != "" {
		segments := strings.Split(ref, "/")
		escapedSegments := make([]string, len(segments))
		for i, seg := range segments {
			escapedSegments[i] = url.PathEscape(seg)
		}
		archivePath += "/" + ref
		escapedArchivePath += "/" + strings.Join(escapedSegments, "/")
	}
	base, err := url.Parse(c.apiBaseURL)
	if err != nil || base.Scheme != "https" && base.Scheme != "http" || base.Host == "" {
		return nil, errors.New("GitHub archive access is unavailable.")
	}
	archiveURL := *base
	archiveURL.Path = strings.TrimRight(base.Path, "/") + archivePath
	archiveURL.RawPath = strings.TrimRight(base.EscapedPath(), "/") + escapedArchivePath
	client := *c.httpClient
	client.Timeout = 0 // The caller context bounds the operation; response body remains streamed.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for redirects := 0; redirects <= 3; redirects++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL.String(), nil)
		if reqErr != nil {
			return nil, errors.New("GitHub archive request is invalid.")
		}
		if redirects == 0 {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
			req.Header.Set("User-Agent", "Cuan")
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			return nil, errors.New("Could not reach the GitHub repository archive.")
		}
		if resp.StatusCode < 300 || resp.StatusCode > 399 {
			if resp.StatusCode == http.StatusOK {
				return resp, nil
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return nil, ErrAccessDenied
			}
			if resp.StatusCode == http.StatusNotFound {
				return nil, ErrRepoNotFound
			}
			return nil, fmt.Errorf("GitHub could not provide the repository archive (HTTP %d).", resp.StatusCode)
		}
		location := strings.TrimSpace(resp.Header.Get("Location"))
		resp.Body.Close()
		if location == "" || redirects == 3 {
			return nil, errors.New("GitHub returned an invalid archive redirect.")
		}
		next, parseErr := archiveURL.Parse(location)
		if parseErr != nil || next.Scheme != "https" || next.User != nil || !isGitHubArchiveHost(next.Hostname()) {
			return nil, errors.New("GitHub returned an unsafe archive redirect.")
		}
		archiveURL = *next
	}
	return nil, errors.New("GitHub archive redirect limit exceeded.")
}

func isGitHubArchiveHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "github.com" || host == "codeload.github.com"
}

// NewArchiveClient uses a bounded connection/header wait while preserving
// streaming of large response bodies.
func NewArchiveClient() *Client {
	client := NewClient()
	client.httpClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second}}
	return client
}

// IsValidGitHubRepoName reports whether name is a valid single GitHub owner or repository segment.
func IsValidGitHubRepoName(name string) bool {
	trimmed := strings.TrimSpace(name)
	return trimmed != "" && trimmed != "." && !strings.Contains(trimmed, "..") && validGitHubRepoName.MatchString(trimmed)
}

// RepositoryInspection summarizes the remote state of a GitHub repository and optional branch without exposing credentials.
type RepositoryInspection struct {
	Exists        bool   `json:"exists"`
	Empty         bool   `json:"empty"`
	Private       bool   `json:"private"`
	FullName      string `json:"full_name,omitempty"`
	HTMLURL       string `json:"html_url,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Visibility    string `json:"visibility"`
	Language      string `json:"language"`
	Size          int    `json:"size"`
	CreatedAt     string `json:"created_at"`
	RemoteRef     string `json:"remote_ref,omitempty"`
	RemoteHeadSHA string `json:"remote_head_sha,omitempty"`
}

// InspectRepository checks whether owner/name exists on GitHub, whether it is
// private/empty, and resolves branch's remote commit SHA when present.
func (c *Client) InspectRepository(ctx context.Context, owner, name, branch, token string) (*RepositoryInspection, error) {
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	if !IsValidGitHubRepoName(owner) || !IsValidGitHubRepoName(name) {
		return nil, ErrRepoInvalid
	}
	repo, err := c.GetRepository(ctx, owner, name, token)
	if errors.Is(err, ErrRepoNotFound) {
		return &RepositoryInspection{
			Exists:  false,
			Empty:   true,
			HTMLURL: fmt.Sprintf("https://github.com/%s/%s", owner, name),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	targetBranch := strings.TrimSpace(branch)
	if targetBranch == "" {
		targetBranch = strings.TrimSpace(repo.DefaultBranch)
	}
	out := &RepositoryInspection{
		Exists:        true,
		Empty:         repo.Size == 0,
		Private:       repo.Private,
		FullName:      repo.FullName,
		HTMLURL:       repo.HTMLURL,
		DefaultBranch: repo.DefaultBranch,
		Visibility:    repositoryVisibility(repo.Private, repo.Visibility),
		Language:      repo.Language,
		Size:          repo.Size,
		CreatedAt:     repo.CreatedAt,
	}
	if targetBranch != "" && !strings.ContainsAny(targetBranch, " \t\r\n?#") && !strings.Contains(targetBranch, "..") {
		out.RemoteRef = "refs/heads/" + targetBranch
		refResp, refErr := c.doGitHubAPI(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/git/ref/heads/%s", owner, name, url.PathEscape(targetBranch)), token, nil)
		if refErr != nil {
			return nil, refErr
		}
		defer refResp.Body.Close()
		switch refResp.StatusCode {
		case http.StatusOK:
			var refData struct {
				Object struct {
					SHA string `json:"sha"`
				} `json:"object"`
			}
			if json.NewDecoder(io.LimitReader(refResp.Body, 1<<20)).Decode(&refData) == nil {
				out.RemoteHeadSHA = strings.TrimSpace(refData.Object.SHA)
				if out.RemoteHeadSHA != "" {
					out.Empty = false
				}
			}
		case http.StatusNotFound, http.StatusConflict:
			// Empty repository or branch not pushed yet; leave RemoteHeadSHA empty.
		case http.StatusUnauthorized:
			return nil, ErrAccessDenied
		case http.StatusForbidden:
			return nil, ErrRepoPermission
		default:
			return nil, fmt.Errorf("GitHub could not inspect branch %q (HTTP %d). Try again.", targetBranch, refResp.StatusCode)
		}
	}
	return out, nil
}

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
	Visibility    string `json:"visibility"`
	Language      string `json:"language"`
	Size          int    `json:"size"`
	CreatedAt     string `json:"created_at"`
}

func repositoryVisibility(private bool, visibility string) string {
	if visibility = strings.TrimSpace(visibility); visibility != "" {
		return visibility
	}
	if private {
		return "private"
	}
	return "public"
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
		repo.Visibility = repositoryVisibility(repo.Private, repo.Visibility)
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
