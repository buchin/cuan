package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"github.com/buchin/cuan/internal/db"
)

type CuanAPIConfig struct {
	BaseURL   string `json:"api_url"`
	AuthToken string `json:"auth_token"`
	// RefreshToken renews AuthToken transparently when the access session
	// expires (see CuanClient.tryRefreshAccessToken).
	RefreshToken string `json:"refresh_token"`
}

var (
	globalCuanClient *CuanClient
	cachedCuanConfig *CuanAPIConfig
)

// GetCuanConfig retrieves Cuan API configuration from env, ~/.cuan/config.json, or .env.
func GetCuanConfig() CuanAPIConfig {
	if cachedCuanConfig != nil {
		return *cachedCuanConfig
	}

	cfg := CuanAPIConfig{}

	// 1. Environment variables
	cfg.BaseURL = os.Getenv("CUAN_API_URL")
	cfg.AuthToken = os.Getenv("CUAN_AUTH_TOKEN")
	if cfg.AuthToken == "" {
		cfg.AuthToken = os.Getenv("CUAN_API_TOKEN")
	}
	cfg.RefreshToken = os.Getenv("CUAN_REFRESH_TOKEN")

	// 2. ~/.cuan/config.json or ~/.config/cuan/config.json
	home, _ := os.UserHomeDir()
	configPaths := []string{
		filepath.Join(home, ".cuan", "config.json"),
		filepath.Join(home, ".config", "cuan", "config.json"),
	}

	for _, p := range configPaths {
		if data, err := os.ReadFile(p); err == nil {
			var fileCfg struct {
				BaseURL      string `json:"api_url"`
				AuthToken    string `json:"auth_token"`
				RefreshToken string `json:"refresh_token"`
			}
			if json.Unmarshal(data, &fileCfg) == nil {
				if cfg.BaseURL == "" {
					cfg.BaseURL = fileCfg.BaseURL
				}
				if cfg.AuthToken == "" {
					cfg.AuthToken = fileCfg.AuthToken
				}
				if cfg.RefreshToken == "" {
					cfg.RefreshToken = fileCfg.RefreshToken
				}
			}
			if cfg.BaseURL != "" && cfg.AuthToken != "" {
				break
			}
		}
	}

	// 3. System or local .env
	if cfg.BaseURL == "" || cfg.AuthToken == "" {
		for _, envPath := range []string{"/opt/cuan/.env", "/opt/cuan/current/.env", ".env"} {
			if data, err := os.ReadFile(envPath); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					line = strings.TrimSpace(line)
					if strings.HasPrefix(line, "CUAN_API_URL=") && cfg.BaseURL == "" {
						cfg.BaseURL = strings.Trim(strings.TrimPrefix(line, "CUAN_API_URL="), "\"'")
					}
					if strings.HasPrefix(line, "CUAN_AUTH_TOKEN=") && cfg.AuthToken == "" {
						cfg.AuthToken = strings.Trim(strings.TrimPrefix(line, "CUAN_AUTH_TOKEN="), "\"'")
					}
				}
			}
		}
	}

	// 4. Default fallbacks
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://app.cuan.work"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")

	cachedCuanConfig = &cfg
	return cfg
}

// CuanClient communicates with the Cuan server over HTTP API.
type CuanClient struct {
	BaseURL      string
	AuthToken    string
	RefreshToken string
	HTTPClient   *http.Client
	// persistTokens lets a successful refresh write the rotated pair back to
	// ~/.cuan/config.json. Only the config-sourced singleton enables it;
	// explicitly pinned clients (SetCuanClientConfig) never touch disk.
	persistTokens bool
	refreshMu     sync.Mutex
}

type remoteMCPInvocationIDContextKey struct{}

func withRemoteMCPInvocationID(ctx context.Context, id any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == nil {
		return ctx
	}
	raw, err := json.Marshal(id)
	if err != nil || len(raw) == 0 || len(raw) > 256 {
		return ctx
	}
	return context.WithValue(ctx, remoteMCPInvocationIDContextKey{}, string(raw))
}

func remoteMCPInvocationID(ctx context.Context) string {
	id, _ := ctx.Value(remoteMCPInvocationIDContextKey{}).(string)
	return strings.TrimSpace(id)
}

// GetCuanClient returns the singleton or default Cuan API client.
func GetCuanClient() *CuanClient {
	if globalCuanClient != nil {
		return globalCuanClient
	}
	cfg := GetCuanConfig()
	globalCuanClient = &CuanClient{
		BaseURL:       cfg.BaseURL,
		AuthToken:     cfg.AuthToken,
		RefreshToken:  cfg.RefreshToken,
		persistTokens: true,
		HTTPClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
	return globalCuanClient
}

// SetCuanClientConfig pins the in-process Cuan API client configuration to an
// explicit endpoint and token without reading ambient environment or config files.
func SetCuanClientConfig(baseURL, authToken string) {
	client := newPinnedCuanClient(baseURL, authToken)
	cachedCuanConfig = &CuanAPIConfig{
		BaseURL:   client.BaseURL,
		AuthToken: client.AuthToken,
	}
	globalCuanClient = client
}

func newPinnedCuanClient(baseURL, authToken string) *CuanClient {
	return &CuanClient{
		BaseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		AuthToken: strings.TrimSpace(authToken),
		HTTPClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
}

// NormalizeAgentAlias maps agent shortcuts (@cuan and legacy personas) to
// agent IDs via db.ResolveAgentAlias, the canonical single source.
func NormalizeAgentAlias(agent string) string {
	a := strings.TrimSpace(strings.ToLower(agent))
	if a == "" {
		return "agent_cuan"
	}
	if canonical := db.ResolveAgentAlias(a); canonical != "" {
		return canonical
	}
	return strings.TrimPrefix(a, "@")
}

// ResolveActiveAgentName resolves the display handle/name of an agent dynamically
// based on active agent settings (API or database) without hardcoding.
func ResolveActiveAgentName(ctx context.Context, agentID string) string {
	normalized := NormalizeAgentAlias(agentID)
	if normalized == "" {
		normalized = "agent_cuan"
	}

	// API and direct-database modes are separate connection scopes.
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.resolveAgentName(ctx, agentID)
	}

	// 2. Try querying via database if connected
	if dbConn := getPlatformDB(); dbConn != nil {
		var name string
		_ = dbConn.QueryRowContext(ctx, "SELECT name FROM agents WHERE id = $1", normalized).Scan(&name)
		if strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return unavailableAgentName(agentID)
}

// A successful conversation creation must not query a different server's
// metadata or fall through to ambient database credentials for its identity.
func (c *CuanClient) resolveAgentName(ctx context.Context, agentID string) string {
	if agentData, err := c.GetAgent(ctx, NormalizeAgentAlias(agentID)); err == nil {
		if ag, ok := agentData["agent"].(map[string]any); ok {
			if name, ok := ag["name"].(string); ok && strings.TrimSpace(name) != "" {
				return strings.TrimSpace(name)
			}
		}
	}
	return unavailableAgentName(agentID)
}

func unavailableAgentName(agentID string) string {
	if strings.TrimSpace(agentID) != "" && NormalizeAgentAlias(agentID) != "agent_cuan" {
		return strings.TrimSpace(agentID)
	}
	return "Assistant"
}

// IsConfigured returns true if BaseURL and AuthToken are populated.
func (c *CuanClient) IsConfigured() bool {
	return c != nil && c.BaseURL != "" && c.AuthToken != ""
}

type CuanSystemMode struct {
	AppMode     string `json:"app_mode"`
	Version     string `json:"version"`
	BaseDomain  string `json:"base_domain"`
	Environment string `json:"environment"`
}

// GetSystemMode reads identity and environment from the connected Cuan server.
func (c *CuanClient) GetSystemMode(ctx context.Context) (CuanSystemMode, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return CuanSystemMode{}, fmt.Errorf("Cuan API URL is not configured")
	}
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/system/mode", nil)
	if err != nil {
		return CuanSystemMode{}, fmt.Errorf("read Cuan system mode: %w", err)
	}
	if resp == nil {
		return CuanSystemMode{}, fmt.Errorf("read Cuan system mode: empty response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return CuanSystemMode{}, fmt.Errorf("read Cuan system mode: HTTP %d", resp.StatusCode)
	}
	var mode CuanSystemMode
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&mode); err != nil {
		return CuanSystemMode{}, fmt.Errorf("decode Cuan system mode: %w", err)
	}
	return mode, nil
}

// CuanSecretsStatus holds boolean-only secret health metadata from the connected Cuan API.
type CuanSecretsStatus struct {
	AuthSecretStrong      bool `json:"auth_secret_strong"`
	RunnerTokenConfigured bool `json:"runner_token_configured"`
	RunnerTokenStrong     bool `json:"runner_token_strong"`
	RunnerTokenDistinct   bool `json:"runner_token_distinct"`
	DojoWebhookConfigured bool `json:"dojo_webhook_configured"`
	ProductionReady       bool `json:"production_ready"`
}

// GetSecretsStatus reads boolean-only secret health flags from /api/v1/system/secrets-status.
func (c *CuanClient) GetSecretsStatus(ctx context.Context) (CuanSecretsStatus, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return CuanSecretsStatus{}, fmt.Errorf("Cuan API URL is not configured")
	}
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/system/secrets-status", nil)
	if err != nil {
		return CuanSecretsStatus{}, fmt.Errorf("read Cuan secrets status: %w", err)
	}
	if resp == nil {
		return CuanSecretsStatus{}, fmt.Errorf("read Cuan secrets status: empty response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return CuanSecretsStatus{}, fmt.Errorf("read Cuan secrets status: HTTP %d", resp.StatusCode)
	}
	var status CuanSecretsStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status); err != nil {
		return CuanSecretsStatus{}, fmt.Errorf("decode Cuan secrets status: %w", err)
	}
	return status, nil
}

// GetSystemLogs reads bounded, redacted server/runner logs from /api/v1/system/logs.
func (c *CuanClient) GetSystemLogs(ctx context.Context, lines int, service, filter string) (map[string]any, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, fmt.Errorf("Cuan API URL is not configured")
	}
	q := url.Values{}
	if lines > 0 {
		q.Set("lines", strconv.Itoa(lines))
	}
	if strings.TrimSpace(service) != "" {
		q.Set("service", strings.TrimSpace(service))
	}
	if strings.TrimSpace(filter) != "" {
		q.Set("filter", strings.TrimSpace(filter))
	}
	endpoint := "/api/v1/system/logs"
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("read Cuan system logs: %w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("read Cuan system logs: empty response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("read Cuan system logs: HTTP %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode Cuan system logs: %w", err)
	}
	return out, nil
}

func (c *CuanClient) doRequest(ctx context.Context, method, endpoint string, body any) (*http.Response, error) {
	return c.doRequestWithHTTPClient(ctx, method, endpoint, body, c.HTTPClient)
}

func (c *CuanClient) doRequestWithHTTPClient(ctx context.Context, method, endpoint string, body any, httpClient *http.Client) (*http.Response, error) {
	if method != http.MethodGet && method != http.MethodHead {
		if err := taskSessionOwnerWriteError(); err != nil {
			return nil, err
		}
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	u := c.BaseURL + endpoint

	var bodyBytes []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyBytes = data
	}

	build := func(token string) (*http.Request, error) {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	}

	req, err := build(c.AuthToken)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	if !c.tryRefreshAccessToken(ctx) {
		return resp, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()

	retryReq, err := build(c.AuthToken)
	if err != nil {
		return nil, err
	}
	return httpClient.Do(retryReq)
}

// tryRefreshAccessToken exchanges the stored single-use refresh token for a
// new access token (and a rotated refresh token) and adopts the pair. It runs
// at most once per request via doRequest's 401 retry, never in a bound task
// session (which must not act on ambient owner credentials), and best-effort
// persists the rotated pair when the client is config-sourced.
func (c *CuanClient) tryRefreshAccessToken(ctx context.Context) bool {
	if strings.TrimSpace(c.RefreshToken) == "" || c.HTTPClient == nil || boundTaskSession() {
		return false
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if strings.TrimSpace(c.RefreshToken) == "" {
		return false
	}
	payload, err := json.Marshal(map[string]string{"refresh_token": c.RefreshToken})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/v1/auth/refresh", bytes.NewReader(payload))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var refreshed struct {
		Token        string `json:"token"`
		RefreshToken string `json:"refresh_token"`
	}
	if json.Unmarshal(body, &refreshed) != nil || strings.TrimSpace(refreshed.Token) == "" {
		return false
	}
	c.AuthToken = refreshed.Token
	if strings.TrimSpace(refreshed.RefreshToken) != "" {
		c.RefreshToken = refreshed.RefreshToken
	}
	if cachedCuanConfig != nil {
		cachedCuanConfig.AuthToken = c.AuthToken
		cachedCuanConfig.RefreshToken = c.RefreshToken
	}
	if c.persistTokens {
		updates := map[string]string{"auth_token": c.AuthToken, "refresh_token": c.RefreshToken}
		if c.BaseURL != "" {
			updates["api_url"] = c.BaseURL
		}
		_ = writeCuanConfigValues(updates)
	}
	return true
}

// CreateConversation creates a new discussion room bound to an agent and project.

func (c *CuanClient) getJSONMap(ctx context.Context, endpoint, op string) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s failed (status %d): %s", op, resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal %s: %w", op, err)
	}
	return res, nil
}

// UpdateProject updates an existing project in Cuan.
