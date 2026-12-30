package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultListReposLimit = 50
	maxListReposLimit     = 100
	maxListReposPage      = 1000
	maxRepoDescRunes      = 240
)

// RepositorySummary contains safe read-only repository metadata returned by
// ListRepositories without exposing credentials or clone tokens.
type RepositorySummary struct {
	FullName      string    `json:"full_name"`
	Owner         string    `json:"owner"`
	Name          string    `json:"name"`
	HTMLURL       string    `json:"html_url"`
	Private       bool      `json:"private"`
	Visibility    string    `json:"visibility"`
	Description   string    `json:"description,omitempty"`
	Language      string    `json:"language,omitempty"`
	DefaultBranch string    `json:"default_branch,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	Archived      bool      `json:"archived,omitempty"`
	Fork          bool      `json:"fork,omitempty"`
}

// ListRepositoriesOptions controls filtering and pagination for ListRepositories.
type ListRepositoriesOptions struct {
	Query string
	Owner string // Optional org or user login filter (case-insensitive)
	Limit int    // Default 50, max 100
	Page  int    // Default 1 (1-based)
}

// OrgAccessStatus honestly reports whether organization repositories were
// visible for the saved GitHub connection, distinguishing empty results from
// missing OAuth/App org authorization, 403/404 responses, or rate limits.
type OrgAccessStatus struct {
	Status          string   `json:"status"` // ok, org_not_authorized, limited_scope, forbidden, not_found, rate_limited, unauthorized, error
	Owner           string   `json:"owner,omitempty"`
	AccessibleOrgs  []string `json:"accessible_orgs"`
	Scopes          []string `json:"scopes,omitempty"`
	OrgScopePresent *bool    `json:"org_scope_present,omitempty"`
	HTTPStatus      int      `json:"http_status,omitempty"`
	Message         string   `json:"message,omitempty"`
	Note            string   `json:"note,omitempty"`
}

// ListRepositoriesResult is the structured result returned by ListRepositories.
type ListRepositoriesResult struct {
	Repositories  []RepositorySummary `json:"repositories"`
	Count         int                 `json:"count"`
	TotalMatched  int                 `json:"total_matched"`
	Page          int                 `json:"page"`
	Limit         int                 `json:"limit"`
	HasMore       bool                `json:"has_more"`
	Truncated     bool                `json:"truncated,omitempty"`
	Organizations []string            `json:"organizations"`
	OrgAccess     OrgAccessStatus     `json:"org_access"`
}

type githubRepoWire struct {
	Name        string    `json:"name"`
	FullName    string    `json:"full_name"`
	HTMLURL     string    `json:"html_url"`
	Private     bool      `json:"private"`
	Visibility  string    `json:"visibility"`
	Description string    `json:"description"`
	Language    string    `json:"language"`
	DefaultBr   string    `json:"default_branch"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Archived    bool      `json:"archived"`
	Fork        bool      `json:"fork"`
	Owner       struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"owner"`
}

func (w githubRepoWire) toSummary() (RepositorySummary, string) {
	owner := strings.TrimSpace(w.Owner.Login)
	name := strings.TrimSpace(w.Name)
	fullName := strings.TrimSpace(w.FullName)
	if owner == "" || name == "" {
		if parts := strings.SplitN(fullName, "/", 2); len(parts) == 2 {
			if owner == "" {
				owner = parts[0]
			}
			if name == "" {
				name = parts[1]
			}
		}
	}
	if fullName == "" && owner != "" && name != "" {
		fullName = owner + "/" + name
	}
	visibility := strings.ToLower(strings.TrimSpace(w.Visibility))
	if visibility == "" {
		if w.Private {
			visibility = "private"
		} else {
			visibility = "public"
		}
	}
	return RepositorySummary{
		FullName:      fullName,
		Owner:         owner,
		Name:          name,
		HTMLURL:       strings.TrimSpace(w.HTMLURL),
		Private:       w.Private,
		Visibility:    visibility,
		Description:   truncateRunes(strings.TrimSpace(w.Description), maxRepoDescRunes),
		Language:      strings.TrimSpace(w.Language),
		DefaultBranch: strings.TrimSpace(w.DefaultBr),
		CreatedAt:     w.CreatedAt,
		UpdatedAt:     w.UpdatedAt,
		Archived:      w.Archived,
		Fork:          w.Fork,
	}, strings.TrimSpace(w.Owner.Type)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max-1])) + "…"
}

func sanitizeGitHubMessage(msg, token string) string {
	clean := strings.TrimSpace(msg)
	trimmedToken := strings.TrimSpace(token)
	if trimmedToken != "" && strings.Contains(clean, trimmedToken) {
		clean = strings.ReplaceAll(clean, trimmedToken, "[redacted]")
	}
	return truncateRunes(clean, 500)
}

func parseOAuthScopes(header string) ([]string, *bool) {
	if strings.TrimSpace(header) == "" {
		return nil, nil
	}
	scopes := make([]string, 0, 4)
	seen := make(map[string]bool)
	hasOrgScope := false
	for _, raw := range strings.Split(header, ",") {
		scope := strings.TrimSpace(raw)
		if scope == "" || seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
		switch scope {
		case "read:org", "write:org", "admin:org", "repo":
			hasOrgScope = true
		}
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	sort.Strings(scopes)
	return scopes, &hasOrgScope
}

func classifyGitHubOrgError(err error, token string) (status string, httpStatus int, msg string, note string) {
	var apiErr *GitHubAPIError
	if errors.As(err, &apiErr) {
		safeMsg := sanitizeGitHubMessage(apiErr.Message, token)
		lower := strings.ToLower(safeMsg)
		if apiErr.RateLimited || apiErr.StatusCode == http.StatusTooManyRequests {
			return "rate_limited", apiErr.StatusCode, safeMsg, "GitHub API rate limit reached while checking organization access."
		}
		switch apiErr.StatusCode {
		case http.StatusUnauthorized:
			return "unauthorized", apiErr.StatusCode, safeMsg, "Saved GitHub token was rejected by GitHub. Reconnect GitHub in Settings."
		case http.StatusForbidden:
			if strings.Contains(lower, "saml") || strings.Contains(lower, "oauth") || strings.Contains(lower, "organization") || strings.Contains(lower, "not accessible") || strings.Contains(lower, "forbid") || strings.Contains(lower, "restriction") {
				return "org_not_authorized", apiErr.StatusCode, safeMsg, "Organization access is not authorized for this OAuth app/token. Approve the app or reconnect with org access."
			}
			return "forbidden", apiErr.StatusCode, safeMsg, "GitHub denied access (HTTP 403) while checking organization repositories."
		case http.StatusNotFound:
			return "not_found", apiErr.StatusCode, safeMsg, "Organization not found or hidden because this token lacks access/OAuth authorization."
		default:
			return "error", apiErr.StatusCode, safeMsg, fmt.Sprintf("GitHub returned HTTP %d while checking organization access.", apiErr.StatusCode)
		}
	}
	return "error", 0, sanitizeGitHubMessage(err.Error(), token), "Could not verify organization access with GitHub."
}

// ListRepositories lists and searches repositories visible to the saved GitHub
// connection token (including owner, collaborator, and organization_member
// affiliations). It never consults ambient host credentials and never echoes
// the token in responses or errors.
func (c *Client) ListRepositories(ctx context.Context, token string, opts ListRepositoriesOptions) (*ListRepositoriesResult, error) {
	trimmedToken := strings.TrimSpace(token)
	if trimmedToken == "" {
		return nil, ErrAccessDenied
	}
	ownerFilter := strings.TrimSpace(opts.Owner)
	if ownerFilter != "" && !IsValidGitHubRepoName(ownerFilter) {
		return nil, fmt.Errorf("%w: enter a valid GitHub owner or organization name", ErrRepoInvalid)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultListReposLimit
	} else if limit > maxListReposLimit {
		limit = maxListReposLimit
	}
	page := opts.Page
	if page <= 0 {
		page = 1
	} else if page > maxListReposPage {
		return nil, fmt.Errorf("%w: invalid repository page", ErrRepoInvalid)
	}
	queryFilter := strings.ToLower(strings.TrimSpace(opts.Query))

	base, err := url.Parse(c.apiBaseURL)
	if err != nil {
		return nil, err
	}

	collected := make([]RepositorySummary, 0)
	seenRepo := make(map[string]bool)
	orgSet := make(map[string]bool)
	addRepo := func(w githubRepoWire) {
		summary, ownerType := w.toSummary()
		key := strings.ToLower(summary.FullName)
		if key == "" || seenRepo[key] {
			return
		}
		seenRepo[key] = true
		collected = append(collected, summary)
		if strings.EqualFold(ownerType, "Organization") && summary.Owner != "" {
			orgSet[summary.Owner] = true
		}
	}

	var scopesHeader string
	truncated := false
	userReposEndpoint := fmt.Sprintf("%s/user/repos?per_page=100&page=1&sort=updated&affiliation=owner,collaborator,organization_member", c.apiBaseURL)
	next := userReposEndpoint
	for p := 1; p <= maxGitHubListPages; p++ {
		if next == "" {
			break
		}
		body, headers, fetchErr := c.fetchGitHubListPageWithHeaders(ctx, next, trimmedToken)
		if fetchErr != nil {
			var apiErr *GitHubAPIError
			if errors.As(fetchErr, &apiErr) {
				apiErr.Message = sanitizeGitHubMessage(apiErr.Message, trimmedToken)
				return nil, apiErr
			}
			return nil, fmt.Errorf("%s", sanitizeGitHubMessage(fetchErr.Error(), trimmedToken))
		}
		if p == 1 && headers != nil {
			scopesHeader = headers.Get("X-OAuth-Scopes")
		}
		var wire []githubRepoWire
		if err := json.Unmarshal(body, &wire); err != nil {
			return nil, fmt.Errorf("GitHub repository list response was unreadable: %w", err)
		}
		for _, item := range wire {
			addRepo(item)
		}
		link := ""
		if headers != nil {
			link = headers.Get("Link")
		}
		next = nextGitHubPageURL(link, base)
		if next == "" {
			break
		}
		if p == maxGitHubListPages {
			truncated = true
		}
	}

	scopes, orgScopePresent := parseOAuthScopes(scopesHeader)
	orgAccess := OrgAccessStatus{
		Status:          "ok",
		Owner:           ownerFilter,
		AccessibleOrgs:  []string{},
		Scopes:          scopes,
		OrgScopePresent: orgScopePresent,
	}

	mergedExtra := false
	if ownerFilter != "" {
		ownerMatches := 0
		for _, repo := range collected {
			if strings.EqualFold(repo.Owner, ownerFilter) {
				ownerMatches++
			}
		}
		if ownerMatches == 0 {
			orgNext := fmt.Sprintf("%s/orgs/%s/repos?per_page=100&page=1&sort=updated", c.apiBaseURL, url.PathEscape(ownerFilter))
			orgRepoCount := 0
			for p := 1; p <= maxGitHubListPages && orgNext != ""; p++ {
				orgBody, orgHeaders, orgErr := c.fetchGitHubListPageWithHeaders(ctx, orgNext, trimmedToken)
				if orgErr != nil {
					status, code, msg, note := classifyGitHubOrgError(orgErr, trimmedToken)
					orgAccess.Status = status
					orgAccess.HTTPStatus = code
					orgAccess.Message = msg
					orgAccess.Note = note
					break
				}
				var orgWire []githubRepoWire
				if err := json.Unmarshal(orgBody, &orgWire); err != nil {
					orgAccess.Status = "error"
					orgAccess.Note = "GitHub returned an unreadable organization repository response."
					break
				}
				orgRepoCount += len(orgWire)
				for _, item := range orgWire {
					addRepo(item)
				}
				link := ""
				if orgHeaders != nil {
					link = orgHeaders.Get("Link")
				}
				orgNext = nextGitHubPageURL(link, base)
				if orgNext != "" && p == maxGitHubListPages {
					truncated = true
				}
			}
			if orgAccess.Status == "ok" {
				if orgRepoCount == 0 {
					orgAccess.Note = "Organization is accessible and returned no repositories for this token."
					orgSet[ownerFilter] = true
				} else {
					mergedExtra = true
					orgAccess.Note = "Repositories loaded from organization endpoint."
				}
			}
		} else if orgScopePresent != nil && !*orgScopePresent {
			orgAccess.Note = "Token scopes do not include read:org or repo; private organization repositories may be hidden."
		}
	} else {
		if len(orgSet) == 0 {
			orgsEndpoint := fmt.Sprintf("%s/user/orgs?per_page=100&page=1", c.apiBaseURL)
			orgsBody, _, orgsErr := c.fetchGitHubListPageWithHeaders(ctx, orgsEndpoint, trimmedToken)
			if orgsErr != nil {
				status, code, msg, note := classifyGitHubOrgError(orgsErr, trimmedToken)
				orgAccess.Status = status
				orgAccess.HTTPStatus = code
				orgAccess.Message = msg
				orgAccess.Note = note
			} else {
				var orgsWire []struct {
					Login string `json:"login"`
				}
				if err := json.Unmarshal(orgsBody, &orgsWire); err == nil {
					for _, o := range orgsWire {
						login := strings.TrimSpace(o.Login)
						if login != "" {
							orgSet[login] = true
						}
					}
				}
				if len(orgSet) > 0 {
					orgAccess.Status = "org_not_authorized"
					orgAccess.Note = "Organization membership is visible, but no organization repositories were returned. Check OAuth app/SAML or fine-grained token access."
				} else if orgScopePresent != nil && !*orgScopePresent {
					orgAccess.Status = "limited_scope"
					orgAccess.Note = "Token scopes do not include read:org or repo; organization repositories may not be visible."
				} else {
					orgAccess.Status = "ok"
					orgAccess.Note = "No organization repositories were returned for this connection."
				}
			}
		} else if orgScopePresent != nil && !*orgScopePresent {
			orgAccess.Note = "Token scopes do not include read:org or repo; some organization repositories may be hidden."
		}
	}

	if mergedExtra {
		sort.SliceStable(collected, func(i, j int) bool {
			return collected[i].UpdatedAt.After(collected[j].UpdatedAt)
		})
	}

	orgs := make([]string, 0, len(orgSet))
	for org := range orgSet {
		orgs = append(orgs, org)
	}
	sort.Slice(orgs, func(i, j int) bool {
		return strings.ToLower(orgs[i]) < strings.ToLower(orgs[j])
	})
	orgAccess.AccessibleOrgs = orgs

	filtered := make([]RepositorySummary, 0, len(collected))
	for _, repo := range collected {
		if ownerFilter != "" && !strings.EqualFold(repo.Owner, ownerFilter) {
			continue
		}
		if queryFilter != "" {
			haystack := strings.ToLower(repo.FullName + " " + repo.Description + " " + repo.Language)
			if !strings.Contains(haystack, queryFilter) {
				continue
			}
		}
		filtered = append(filtered, repo)
	}

	totalMatched := len(filtered)
	start := (page - 1) * limit
	if start > totalMatched {
		start = totalMatched
	}
	end := start + limit
	if end > totalMatched {
		end = totalMatched
	}
	pageItems := make([]RepositorySummary, 0, end-start)
	pageItems = append(pageItems, filtered[start:end]...)

	return &ListRepositoriesResult{
		Repositories:  pageItems,
		Count:         len(pageItems),
		TotalMatched:  totalMatched,
		Page:          page,
		Limit:         limit,
		HasMore:       end < totalMatched,
		Truncated:     truncated,
		Organizations: orgs,
		OrgAccess:     orgAccess,
	}, nil
}
