package mcp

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

func (c *Client) setHeaders(req *http.Request) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Cuan-MCP-Client/0.1.0")
	if err := validateMCPHeaders(c.cfg.Headers); err != nil {
		return err
	}
	hasAuthorization := false
	for name := range c.cfg.Headers {
		if strings.EqualFold(name, "Authorization") {
			hasAuthorization = true
			break
		}
	}
	var token string
	if c.usesStandardOAuth() {
		if hasAuthorization {
			return errors.New("configure OAuth or an Authorization header, not both")
		}
		tokenSource, err := c.cfg.OAuthHandler.TokenSource(req.Context())
		if err != nil {
			return fmt.Errorf("get MCP OAuth access token: %w", err)
		}
		if tokenSource != nil {
			oauthToken, err := tokenSource.Token()
			if err != nil {
				return fmt.Errorf("refresh MCP OAuth access token: %w", err)
			}
			if oauthToken != nil {
				token = oauthToken.AccessToken
			}
		}
	} else if hasAuthorization {
		if strings.TrimSpace(c.cfg.APIKey) != "" || strings.TrimSpace(c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]) != "" {
			return errors.New("configure either a bearer token or an Authorization header, not both")
		}
	} else {
		var err error
		token, err = c.bearerToken(req.Context())
		if err != nil {
			return err
		}
	}
	for name, value := range c.cfg.Headers {
		if strings.EqualFold(name, "Authorization") && token != "" {
			return errors.New("configure either a bearer token or an Authorization header, not both")
		}
		req.Header.Set(name, value)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return nil
}

func validateMCPHeaders(headers map[string]string) error {
	if len(headers) > 64 {
		return errors.New("too many custom MCP headers")
	}
	seen := make(map[string]struct{}, len(headers))
	for name, value := range headers {
		if !validMCPHeaderName(name) {
			return fmt.Errorf("invalid MCP header name %q", name)
		}
		canonical := http.CanonicalHeaderKey(name)
		if _, exists := seen[canonical]; exists {
			return fmt.Errorf("duplicate MCP header name %q", name)
		}
		seen[canonical] = struct{}{}
		switch strings.ToLower(name) {
		case "host", "content-length", "connection", "transfer-encoding", "proxy-authorization", "proxy-connection", "keep-alive", "te", "trailer", "upgrade":
			return fmt.Errorf("MCP header %q is reserved", name)
		}
		if len(value) > 8192 {
			return fmt.Errorf("MCP header %q is too long", name)
		}
		for _, r := range value {
			if r == '\t' {
				continue
			}
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("MCP header %q contains an invalid character", name)
			}
		}
	}
	return nil
}

func validMCPHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			continue
		}
		return false
	}
	return true
}

// bearerToken accepts the existing static bearer configuration and an OAuth
// refresh-token configuration supplied in the encrypted remote-connector env.
// Refresh credentials are never put in request URLs, tool output, or logs.
func (c *Client) bearerToken(ctx context.Context) (string, error) {
	refresh := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"])
	if refresh == "" {
		return c.cfg.APIKey, nil
	}
	clientID := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_CLIENT_ID"])
	clientSecret := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_CLIENT_SECRET"])
	tokenURL := strings.TrimSpace(c.cfg.Env["MCP_OAUTH_TOKEN_URL"])
	if clientID == "" || tokenURL == "" {
		return "", errors.New("OAuth refresh configuration is incomplete")
	}
	u, err := url.Parse(tokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("OAuth token endpoint must be a valid HTTPS URL")
	}

	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.oauthToken != "" && time.Until(c.oauthExpiresAt) > 30*time.Second {
		return c.oauthToken, nil
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("create OAuth refresh request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("OAuth token refresh failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OAuth token endpoint returned status %d", response.StatusCode)
	}
	var result struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		TokenType    string `json:"token_type"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return "", fmt.Errorf("decode OAuth token response: %w", err)
	}
	if result.AccessToken == "" || result.ExpiresIn <= 0 || !strings.EqualFold(result.TokenType, "Bearer") {
		return "", errors.New("OAuth token response is incomplete")
	}
	if rotated := strings.TrimSpace(result.RefreshToken); rotated != "" && rotated != refresh {
		if c.cfg.PersistOAuthRefreshToken != nil {
			if err := c.cfg.PersistOAuthRefreshToken(c.cfg.ID, refresh, rotated); err != nil {
				return "", fmt.Errorf("persist rotated OAuth refresh token: %w", err)
			}
		}
		c.cfg.Env["MCP_OAUTH_REFRESH_TOKEN"] = rotated
	}
	c.oauthToken = result.AccessToken
	c.oauthExpiresAt = time.Now().Add(time.Duration(result.ExpiresIn) * time.Second)
	return c.oauthToken, nil
}
