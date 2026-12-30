package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Read-only GitHub listing over the saved Cuan connection. These helpers are
// the read counterpart of CreateIssue/CreateOrUpdatePullRequest: the caller
// supplies the decrypted saved-connection token, it is only ever sent to the
// configured GitHub API base as a Bearer header, and ambient host credentials
// (gh login, GH_TOKEN/GITHUB_TOKEN) are never consulted.

// GitHubAPIError preserves the HTTP status and the message GitHub returned so
// callers can surface them verbatim instead of guessing or returning an
// empty list that looks like "nothing is open".
type GitHubAPIError struct {
	StatusCode int
	Message    string
	// RateLimited is true when GitHub rejected the call for quota reasons
	// (HTTP 429, or 403 with X-RateLimit-Remaining: 0 / a rate-limit message).
	RateLimited bool
}

func (e *GitHubAPIError) Error() string {
	if e.RateLimited {
		return fmt.Sprintf("GitHub API rate limit reached (HTTP %d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("GitHub API returned HTTP %d: %s", e.StatusCode, e.Message)
}

// PullRequestSummary is one open pull request as reported by GitHub.
// Mergeable is nil while GitHub has not finished computing mergeability.
type PullRequestSummary struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	HTMLURL   string    `json:"html_url"`
	Labels    []string  `json:"labels"`
	HeadRef   string    `json:"head_ref"`
	BaseRef   string    `json:"base_ref"`
	Draft     bool      `json:"draft"`
	Mergeable *bool     `json:"mergeable"`
	Author    string    `json:"author"`
	UpdatedAt time.Time `json:"updated_at"`
}

// IssueSummary is one open issue. Pull requests never appear here: the
// issues endpoint also returns PRs, and entries carrying a pull_request
// object are dropped by ListOpenIssues.
type IssueSummary struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	HTMLURL   string    `json:"html_url"`
	Labels    []string  `json:"labels"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Comments  int       `json:"comments"`
}

// ErrGitHubListIncomplete is returned when pagination hits the safety bound
// before GitHub reports the last page, so a truncated list is never silently
// presented as the complete open list.
var ErrGitHubListIncomplete = errors.New("GitHub list exceeded the safety bound of 20 pages (2000 items); refine the query")

const maxGitHubListPages = 20

type githubLabel struct {
	Name string `json:"name"`
}

func labelNames(labels []githubLabel) []string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		if label.Name != "" {
			names = append(names, label.Name)
		}
	}
	return names
}

func validListTarget(owner, repo string) error {
	if !issueTargetPattern.MatchString(owner) || !issueTargetPattern.MatchString(repo) || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return fmt.Errorf("%w: owner and repo are required", ErrIssueInvalid)
	}
	return nil
}

// ListOpenPullRequests returns every open pull request on owner/repo using the
// saved connection token. Pagination follows the Link header with
// per_page=100 until the last page or the safety bound.
func (c *Client) ListOpenPullRequests(ctx context.Context, owner, repo, token string) ([]PullRequestSummary, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	if err := validListTarget(owner, repo); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls?state=open&per_page=100&page=1", c.apiBaseURL, url.PathEscape(owner), url.PathEscape(repo))
	result := []PullRequestSummary{}
	err := c.collectGitHubPages(ctx, endpoint, token, func(raw []byte) error {
		var wire []struct {
			Number  int           `json:"number"`
			Title   string        `json:"title"`
			HTMLURL string        `json:"html_url"`
			Labels  []githubLabel `json:"labels"`
			Head    struct {
				Ref string `json:"ref"`
			} `json:"head"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
			Draft     bool  `json:"draft"`
			Mergeable *bool `json:"mergeable"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
			UpdatedAt time.Time `json:"updated_at"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return fmt.Errorf("GitHub pull request list response was unreadable: %w", err)
		}
		for _, item := range wire {
			result = append(result, PullRequestSummary{
				Number: item.Number, Title: item.Title, HTMLURL: item.HTMLURL,
				Labels: labelNames(item.Labels), HeadRef: item.Head.Ref, BaseRef: item.Base.Ref,
				Draft: item.Draft, Mergeable: item.Mergeable, Author: item.User.Login, UpdatedAt: item.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListOpenIssues returns every open issue on owner/repo using the saved
// connection token. Pull requests (which the issues endpoint also returns)
// are excluded so PRs are never double-counted as issues.
func (c *Client) ListOpenIssues(ctx context.Context, owner, repo, token string) ([]IssueSummary, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	if err := validListTarget(owner, repo); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?state=open&per_page=100&page=1", c.apiBaseURL, url.PathEscape(owner), url.PathEscape(repo))
	result := []IssueSummary{}
	err := c.collectGitHubPages(ctx, endpoint, token, func(raw []byte) error {
		var wire []struct {
			Number  int           `json:"number"`
			Title   string        `json:"title"`
			HTMLURL string        `json:"html_url"`
			Labels  []githubLabel `json:"labels"`
			User    struct {
				Login string `json:"login"`
			} `json:"user"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
			Comments  int       `json:"comments"`
			// PullRequest is present only on pull requests sharing the
			// issues stream; those entries are not issues.
			PullRequest json.RawMessage `json:"pull_request"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return fmt.Errorf("GitHub issue list response was unreadable: %w", err)
		}
		for _, item := range wire {
			if len(item.PullRequest) > 0 {
				continue
			}
			result = append(result, IssueSummary{
				Number: item.Number, Title: item.Title, HTMLURL: item.HTMLURL,
				Labels: labelNames(item.Labels), Author: item.User.Login,
				CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt, Comments: item.Comments,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// collectGitHubPages walks a paginated list endpoint, invoking onPage with
// each raw page body. It follows rel="next" Link URLs verbatim (restricted to
// the configured API host so a hostile redirect target cannot receive the
// token) and stops with ErrGitHubListIncomplete at the safety bound.
func (c *Client) collectGitHubPages(ctx context.Context, endpoint, token string, onPage func([]byte) error) error {
	base, err := url.Parse(c.apiBaseURL)
	if err != nil {
		return err
	}
	next := endpoint
	for page := 1; page <= maxGitHubListPages; page++ {
		if next == "" {
			return nil
		}
		body, linkHeader, err := c.fetchGitHubListPage(ctx, next, token)
		if err != nil {
			return err
		}
		if err := onPage(body); err != nil {
			return err
		}
		next = nextGitHubPageURL(linkHeader, base)
		if next == "" {
			return nil
		}
		if page == maxGitHubListPages {
			return ErrGitHubListIncomplete
		}
	}
	return ErrGitHubListIncomplete
}

func (c *Client) fetchGitHubListPage(ctx context.Context, endpoint, token string) ([]byte, string, error) {
	body, headers, err := c.fetchGitHubListPageWithHeaders(ctx, endpoint, token)
	if err != nil {
		return nil, "", err
	}
	return body, headers.Get("Link"), nil
}

func (c *Client) fetchGitHubListPageWithHeaders(ctx context.Context, endpoint, token string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cuan")

	// Credentials must never follow redirects to a different endpoint.
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("GitHub is unavailable. Try again.")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("could not read GitHub response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, response.Header, githubAPIError(response, body)
	}
	return body, response.Header, nil
}

func githubAPIError(response *http.Response, body []byte) error {
	var wire struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &wire)
	message := strings.TrimSpace(wire.Message)
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	if message == "" {
		message = response.Status
	}
	rateLimited := response.StatusCode == http.StatusTooManyRequests ||
		(response.StatusCode == http.StatusForbidden &&
			(response.Header.Get("X-RateLimit-Remaining") == "0" ||
				strings.Contains(strings.ToLower(message), "rate limit") ||
				strings.Contains(strings.ToLower(message), "abuse detection")))
	return &GitHubAPIError{StatusCode: response.StatusCode, Message: message, RateLimited: rateLimited}
}

// splitLinkHeader splits an RFC 8288 Link header into individual link values
// without breaking on commas inside <...> URI targets (such as
// affiliation=owner,collaborator,organization_member).
func splitLinkHeader(linkHeader string) []string {
	var parts []string
	start := 0
	inAngle := false
	for i := 0; i < len(linkHeader); i++ {
		switch linkHeader[i] {
		case '<':
			inAngle = true
		case '>':
			inAngle = false
		case ',':
			if !inAngle {
				parts = append(parts, linkHeader[start:i])
				start = i + 1
			}
		}
	}
	if start < len(linkHeader) {
		parts = append(parts, linkHeader[start:])
	}
	return parts
}

// nextGitHubPageURL extracts the rel="next" target from a Link header,
// refusing targets on any host other than the configured API base.
func nextGitHubPageURL(linkHeader string, base *url.URL) string {
	for _, part := range splitLinkHeader(linkHeader) {
		segments := strings.Split(part, ";")
		if len(segments) < 2 {
			continue
		}
		target := strings.TrimSpace(segments[0])
		target = strings.TrimPrefix(target, "<")
		target = strings.TrimSuffix(target, ">")
		isNext := false
		for _, param := range segments[1:] {
			if strings.TrimSpace(param) == `rel="next"` {
				isNext = true
			}
		}
		if !isNext || target == "" {
			continue
		}
		parsed, err := url.Parse(target)
		if err != nil || parsed.Host != base.Host || parsed.Scheme != base.Scheme {
			return ""
		}
		return target
	}
	return ""
}
