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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/task"
)

// CuanAPIConfig holds connection parameters for the Cuan HTTP API.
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
func (c *CuanClient) CreateConversation(ctx context.Context, agentID, projectID, title string) (map[string]any, error) {
	agentID = NormalizeAgentAlias(agentID)
	if projectID == "" {
		projectID = "default"
	}
	requestID := db.GenerateUUID()

	payload := map[string]string{
		"agent_id":   agentID,
		"request_id": requestID,
		"project_id": projectID,
	}
	if title != "" && title != "New conversation" {
		payload["title"] = title
	}

	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/chat/conversations", payload)
	if err != nil {
		return nil, fmt.Errorf("create conversation: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create conversation failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal create conversation response: %w", err)
	}

	// Ensure standard fields are populated
	roomID, _ := res["conversation_id"].(string)
	if roomID == "" {
		roomID = requestID
	}
	res["room_id"] = roomID
	res["agent_id"] = agentID
	res["project_id"] = projectID
	if title != "" && title != "New conversation" {
		res["title"] = title
	}
	if agName, _ := res["agent_name"].(string); strings.TrimSpace(agName) == "" {
		res["agent_name"] = c.resolveAgentName(ctx, agentID)
	}

	return res, nil
}

// GetAgent retrieves agent details by ID.
func (c *CuanClient) GetAgent(ctx context.Context, id string) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/agents/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, fmt.Errorf("get agent: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get agent failed (status %d)", resp.StatusCode)
	}

	var res map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("unmarshal get agent response: %w", err)
	}
	return res, nil
}

// SendMessage sends a user message to an inbox conversation room.
func (c *CuanClient) SendMessage(ctx context.Context, roomID, message string) (map[string]any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, fmt.Errorf("message is required")
	}

	requestID := db.GenerateUUID()
	payload := map[string]string{
		"message":    message,
		"request_id": requestID,
	}

	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/messages", url.PathEscape(roomID))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("send message failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	_ = json.Unmarshal(bodyBytes, &res)
	if res == nil {
		res = map[string]any{
			"status":  "sent",
			"room_id": roomID,
		}
	}
	return res, nil
}

// WaitForReply polls for the assistant's reply in the specified conversation.
func (c *CuanClient) WaitForReply(ctx context.Context, roomID string, sentTime time.Time, timeout time.Duration) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=10", url.PathEscape(roomID))

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("timeout waiting for agent reply after %v", timeout)
			}

			resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				continue
			}

			bodyBytes, _ := io.ReadAll(resp.Body)
			resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				continue
			}

			var data struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(bodyBytes, &data); err != nil {
				continue
			}

			// Find assistant message created after sentTime
			for i := len(data.Messages) - 1; i >= 0; i-- {
				msg := data.Messages[i]
				authorType, _ := msg["author_type"].(string)
				if authorType == "agent" || authorType == "assistant" {
					createdAtStr, _ := msg["created_at"].(string)
					msgTime, err := time.Parse(time.RFC3339Nano, createdAtStr)
					if err != nil {
						msgTime, _ = time.Parse(time.RFC3339, createdAtStr)
					}

					// If msg was created around or after sentTime (with 2s clock skew margin)
					if msgTime.IsZero() || msgTime.Add(2*time.Second).After(sentTime) {
						return msg, nil
					}
				}
			}
		}
	}
}

// GetConversationMessages retrieves recent messages from a conversation room.
func (c *CuanClient) GetConversationMessages(ctx context.Context, roomID string, limit int) ([]map[string]any, error) {
	snapshot, err := c.GetConversationSnapshot(ctx, roomID, limit)
	if err != nil {
		return nil, err
	}
	return snapshot["messages"].([]map[string]any), nil
}

func (c *CuanClient) GetConversationSnapshot(ctx context.Context, roomID string, limit int) (map[string]any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}

	var endpoint string
	if limit < 0 {
		endpoint = fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=all", url.PathEscape(roomID))
	} else {
		if limit == 0 {
			limit = 50
		} else if limit > 50 {
			limit = 50
		}
		endpoint = fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=%d", url.PathEscape(roomID), limit)
	}
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint+"&redact_customer_credentials=1", nil)
	if err != nil {
		return nil, fmt.Errorf("get conversation messages: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get conversation messages failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Messages      []map[string]any `json:"messages"`
		Requests      []map[string]any `json:"requests"`
		Tasks         []map[string]any `json:"tasks"`
		TaskCount     int              `json:"task_count"`
		ActiveTasks   int              `json:"active_tasks"`
		ReviewTasks   int              `json:"review_tasks"`
		QueuedTasks   int              `json:"queued_tasks"`
		DoneTasks     int              `json:"done_tasks"`
		FailedTasks   int              `json:"failed_tasks"`
		CanceledTasks int              `json:"canceled_tasks"`
		HasMore       bool             `json:"has_more"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal messages: %w", err)
	}

	if data.Messages == nil {
		data.Messages = []map[string]any{}
	}
	compactTasks, moreTasks := compactInboxTaskSummaries(data.Tasks)
	compactRequests, moreRequests := compactInboxRequestSummaries(data.Requests)
	data.Tasks = compactTasks
	data.Requests = compactRequests
	res := map[string]any{
		"room_id":           roomID,
		"messages":          data.Messages,
		"total":             len(data.Messages),
		"requests":          data.Requests,
		"task_count":        data.TaskCount,
		"active_tasks":      data.ActiveTasks,
		"review_tasks":      data.ReviewTasks,
		"queued_tasks":      data.QueuedTasks,
		"done_tasks":        data.DoneTasks,
		"failed_tasks":      data.FailedTasks,
		"canceled_tasks":    data.CanceledTasks,
		"has_more":          data.HasMore,
		"tasks_has_more":    moreTasks,
		"requests_has_more": moreRequests,
	}
	if data.Tasks != nil {
		res["tasks"] = data.Tasks
	}
	return res, nil
}

const (
	conversationTaskSummaryLimit    = 12
	conversationRequestSummaryLimit = 12
)

func compactInboxTaskSummaries(tasks []map[string]any) ([]map[string]any, bool) {
	active := make([]map[string]any, 0, len(tasks))
	other := make([]map[string]any, 0, len(tasks))
	for _, item := range tasks {
		if item == nil {
			continue
		}
		status, _ := item["status"].(string)
		switch status {
		case "queued", "todo", "doing", "in_progress", "working", "review", "blocked":
			active = append(active, item)
		default:
			other = append(other, item)
		}
	}
	ordered := append(active, other...)
	more := len(ordered) > conversationTaskSummaryLimit
	if len(ordered) > conversationTaskSummaryLimit {
		ordered = ordered[:conversationTaskSummaryLimit]
	}

	compact := make([]map[string]any, 0, len(ordered))
	for i, item := range ordered {
		row := make(map[string]any, 12)
		for _, key := range []string{
			"id", "title", "status", "execution_category", "summary", "latest_progress",
			"created_at", "updated_at", "completed_at", "source_room_id", "publication_status",
		} {
			if value, ok := item[key]; ok && value != nil {
				row[key] = value
			}
		}
		if note, ok := item["complete_note"].(string); ok && strings.TrimSpace(note) != "" {
			limit := 350
			if i < len(active) {
				limit = 1800
			}
			row["complete_note"] = truncateConversationText(note, limit)
		}
		if attempt, ok := item["latest_attempt"].(map[string]any); ok {
			latest := make(map[string]any, 6)
			for _, key := range []string{"id", "status", "created_at", "started_at", "finished_at", "exit_code"} {
				if value, exists := attempt[key]; exists && value != nil {
					latest[key] = value
				}
			}
			row["latest_attempt"] = latest
		}
		compact = append(compact, row)
	}
	return compact, more
}

func compactInboxRequestSummaries(requests []map[string]any) ([]map[string]any, bool) {
	more := len(requests) > conversationRequestSummaryLimit
	if more {
		requests = requests[len(requests)-conversationRequestSummaryLimit:]
	}
	compact := make([]map[string]any, 0, len(requests))
	for _, item := range requests {
		if item == nil {
			continue
		}
		row := make(map[string]any, 12)
		for _, key := range []string{"request_id", "message_id", "reply_id", "created_at", "state", "recovery_action", "queue_reason", "step_count", "steps_truncated"} {
			if value, ok := item[key]; ok && value != nil {
				row[key] = value
			}
		}
		if safeError, ok := item["safe_error"].(string); ok && safeError != "" {
			row["safe_error"] = truncateConversationText(safeError, 700)
		}
		if steps, ok := item["steps"].([]any); ok {
			if len(steps) > 6 {
				steps = steps[len(steps)-6:]
				row["steps_truncated"] = true
			}
			trimmed := make([]map[string]any, 0, len(steps))
			for _, raw := range steps {
				step, ok := raw.(map[string]any)
				if !ok || step == nil {
					continue
				}
				entry := make(map[string]any, 4)
				for _, key := range []string{"seq", "at", "kind"} {
					if value, exists := step[key]; exists && value != nil {
						entry[key] = value
					}
				}
				if text, ok := step["text"].(string); ok && text != "" {
					entry["text"] = truncateConversationText(text, 450)
				}
				trimmed = append(trimmed, entry)
			}
			row["steps"] = trimmed
		}
		compact = append(compact, row)
	}
	return compact, more
}

func truncateConversationText(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "… [truncated]"
}

// ReadInboxAttachment downloads an attachment only after confirming that the
// exact message in the requested conversation references it. The server API
// remains the authority for Owner access; callers cannot use this method to
// fetch an arbitrary attachment ID from another conversation.
func (c *CuanClient) ReadInboxAttachment(ctx context.Context, roomID, messageID, attachmentID string) (string, string, []byte, error) {
	roomID, messageID, attachmentID = strings.TrimSpace(roomID), strings.TrimSpace(messageID), strings.TrimSpace(attachmentID)
	if roomID == "" || messageID == "" || attachmentID == "" {
		return "", "", nil, fmt.Errorf("room_id, message_id, and attachment_id are required")
	}
	snapshot, err := c.GetConversationSnapshot(ctx, roomID, -1)
	if err != nil {
		return "", "", nil, err
	}
	messages, _ := snapshot["messages"].([]map[string]any)
	var name, mimeType string
	found := false
	for _, message := range messages {
		id := fmt.Sprint(message["id"])
		uuid, _ := message["uuid"].(string)
		if id != messageID && uuid != messageID {
			continue
		}
		attachments, _ := message["attachments"].([]any)
		for _, raw := range attachments {
			attachment, _ := raw.(map[string]any)
			id := fmt.Sprint(attachment["id"])
			if id != attachmentID {
				continue
			}
			name, _ = attachment["name"].(string)
			mimeType, _ = attachment["type"].(string)
			found = true
			break
		}
		break
	}
	if !found {
		return "", "", nil, fmt.Errorf("attachment is not referenced by that message in this conversation")
	}
	response, err := c.doRequest(ctx, http.MethodGet, "/api/v1/chat/attachments/"+url.PathEscape(attachmentID), nil)
	if err != nil {
		return "", "", nil, fmt.Errorf("download inbox attachment: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", "", nil, fmt.Errorf("download inbox attachment failed (status %d)", response.StatusCode)
	}
	const maxAttachmentBytes = 10 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAttachmentBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxAttachmentBytes {
		return "", "", nil, fmt.Errorf("inbox attachment was empty, incomplete, or exceeded 10 MB")
	}
	if contentType := strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]); contentType != "" {
		mimeType = contentType
	}
	return name, mimeType, data, nil
}

// DeleteMessage deletes a message by its UUID via /api/v1/messages/{id}.
func (c *CuanClient) DeleteMessage(ctx context.Context, messageID string) (map[string]any, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, fmt.Errorf("message_id is required")
	}
	endpoint := fmt.Sprintf("/api/v1/messages/%s", url.PathEscape(messageID))
	resp, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("delete message: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("delete message failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var result map[string]any
	if err := json.Unmarshal(bodyBytes, &result); err != nil || result == nil {
		return map[string]any{"ok": true, "deleted": true, "id": messageID}, nil
	}
	return result, nil
}

// ConversationListPage represents a paginated list of inbox conversations.
type ConversationListPage struct {
	Conversations []map[string]any `json:"conversations"`
	Total         int              `json:"total"`
	TotalCount    int              `json:"total_count"`
	Limit         int              `json:"limit"`
	Offset        int              `json:"offset"`
	HasMore       bool             `json:"has_more"`
	NextOffset    *int             `json:"next_offset,omitempty"`
}

// ListConversations returns available inbox conversations and contacts.
func (c *CuanClient) ListConversations(ctx context.Context, projectID string, limit int) ([]map[string]any, error) {
	page, err := c.ListConversationsPage(ctx, projectID, limit, 0)
	if err != nil {
		return nil, err
	}
	return page.Conversations, nil
}

// ListConversationsPage returns a paginated list of inbox conversations with optional project filtering.
func (c *CuanClient) ListConversationsPage(ctx context.Context, projectID string, limit, offset int) (*ConversationListPage, error) {
	return c.ListConversationsPageWithSearch(ctx, projectID, "", "", limit, offset)
}

// ListConversationsPageWithSearch is ListConversationsPage with inbox search:
// query matches room title, contact name/email, project, and message content;
// status is a workflow tab filter (all, done, working, discussion).
func (c *CuanClient) ListConversationsPageWithSearch(ctx context.Context, projectID, query, status string, limit, offset int) (*ConversationListPage, error) {
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	projectID = strings.TrimSpace(projectID)
	query = strings.TrimSpace(query)
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "all" {
		status = ""
	}

	params := url.Values{}
	if projectID != "" {
		params.Set("project_id", projectID)
	}
	if query != "" {
		params.Set("q", query)
		params.Set("view", "list")
	}
	if status != "" {
		params.Set("tab", status)
		params.Set("view", "list")
	}
	endpoint := "/api/v1/chat/contacts"
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list conversations failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Contacts          []map[string]any `json:"contacts"`
		FilteredProjectID string           `json:"filtered_project_id"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal contacts: %w", err)
	}
	serverFilteredProject := strings.TrimSpace(data.FilteredProjectID) != ""

	filtered := make([]map[string]any, 0, len(data.Contacts))
	for _, contact := range data.Contacts {
		convID, _ := contact["conversation_id"].(string)
		title, _ := contact["name"].(string)
		agentID, _ := contact["agent_id"].(string)
		lastMsg, _ := contact["last_message"].(string)
		updatedAt, _ := contact["updated_at"].(string)
		rowProjectID, _ := contact["project_id"].(string)
		rowProduct, _ := contact["product"].(string)

		if projectID != "" && !serverFilteredProject {
			matchesProject := strings.EqualFold(strings.TrimSpace(rowProjectID), projectID) ||
				(strings.TrimSpace(rowProjectID) == "" && strings.EqualFold(strings.TrimSpace(rowProduct), projectID))
			if !matchesProject {
				continue
			}
		}

		item := map[string]any{
			"id":                     convID,
			"conversation_id":        convID,
			"title":                  title,
			"agent_id":               agentID,
			"last_message":           lastMsg,
			"updated_at":             updatedAt,
			"resolved":               contact["resolved"],
			"resolved_at":            contact["resolved_at"],
			"resolution_observed_at": contact["resolution_observed_at"],
			"has_messages":           contact["has_messages"],
		}
		for _, optKey := range []string{
			"project_id", "project_name", "type", "product", "actor_type", "actor_handle", "created_by_task_id",
			"message_count", "task_count", "active_tasks", "review_tasks", "queued_tasks",
			"done_tasks", "failed_tasks", "canceled_tasks",
			"name", "email", "last_message_at", "workflow_status",
			"search_snippet", "search_message_id", "related_tasks",
		} {
			if val, exists := contact[optKey]; exists && val != nil && val != "" {
				item[optKey] = val
			}
		}
		filtered = append(filtered, item)
	}

	totalCount := len(filtered)
	var pageItems []map[string]any
	if offset >= totalCount {
		pageItems = []map[string]any{}
	} else {
		end := offset + limit
		if end > totalCount {
			end = totalCount
		}
		pageItems = filtered[offset:end]
	}

	hasMore := offset+len(pageItems) < totalCount
	var nextOffset *int
	if hasMore {
		next := offset + len(pageItems)
		nextOffset = &next
	}

	return &ConversationListPage{
		Conversations: pageItems,
		Total:         len(pageItems),
		TotalCount:    totalCount,
		Limit:         limit,
		Offset:        offset,
		HasMore:       hasMore,
		NextOffset:    nextOffset,
	}, nil
}

// TaskListPage represents a paginated response from the tasks API.
type TaskListPage struct {
	Tasks      []map[string]any `json:"tasks"`
	Total      int              `json:"total"`
	TotalCount int              `json:"total_count"`
	Limit      int              `json:"limit"`
	Offset     int              `json:"offset"`
	HasMore    bool             `json:"has_more"`
	NextOffset *int             `json:"next_offset,omitempty"`
}

// ListTasks queries tasks from the Cuan API.
func (c *CuanClient) ListTasks(ctx context.Context, projectID, status string, limit int) ([]map[string]any, error) {
	page, err := c.ListTasksPage(ctx, projectID, status, limit, 0)
	if err != nil {
		return nil, err
	}
	return page.Tasks, nil
}

// ListTasksPage queries a paginated list of tasks from the Cuan API.
func (c *CuanClient) ListTasksPage(ctx context.Context, projectID, status string, limit, offset int) (*TaskListPage, error) {
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	endpoint := fmt.Sprintf("/api/v1/tasks?limit=%d&offset=%d", limit, offset)
	if projectID != "" {
		endpoint += "&project_id=" + url.QueryEscape(projectID)
	}
	if status != "" {
		endpoint += "&status=" + url.QueryEscape(status)
	}

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list tasks failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Tasks      []map[string]any `json:"tasks"`
		Total      int              `json:"total"`
		TotalCount *int             `json:"total_count"`
		Offset     *int             `json:"offset"`
		HasMore    *bool            `json:"has_more"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal tasks: %w", err)
	}

	tasks := data.Tasks
	if tasks == nil {
		tasks = []map[string]any{}
	}

	var totalCount int
	if data.TotalCount != nil {
		totalCount = *data.TotalCount
		if limit > 0 && len(tasks) > limit {
			tasks = tasks[:limit]
		}
	} else {
		// Legacy server that did not apply offset/limit or return total_count.
		totalCount = data.Total
		if len(tasks) > totalCount {
			totalCount = len(tasks)
		}
		if offset > 0 {
			if offset >= len(tasks) {
				tasks = []map[string]any{}
			} else {
				tasks = tasks[offset:]
			}
		}
		if limit > 0 && len(tasks) > limit {
			tasks = tasks[:limit]
		}
	}

	hasMore := offset+len(tasks) < totalCount
	if data.HasMore != nil && data.TotalCount != nil {
		hasMore = *data.HasMore
	}
	var nextOffset *int
	if hasMore {
		next := offset + len(tasks)
		nextOffset = &next
	}

	return &TaskListPage{
		Tasks:      tasks,
		Total:      len(tasks),
		TotalCount: totalCount,
		Limit:      limit,
		Offset:     offset,
		HasMore:    hasMore,
		NextOffset: nextOffset,
	}, nil
}

// GetTask returns a specific task by ID.
func (c *CuanClient) GetTask(ctx context.Context, taskID string) (map[string]any, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}

	endpoint := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{
			"error":   "task_not_found",
			"task_id": taskID,
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal task: %w", err)
	}
	return res, nil
}

// CreateTask delegates guidance snapshots and task identity to the Owner API.
// An uncertain response must be reconciled before retrying this mutation.
func (c *CuanClient) CreateTask(ctx context.Context, projectID, title, instructions, priority string, checklist []string) (map[string]any, error) {
	return c.CreateTaskWithRoom(ctx, projectID, title, instructions, priority, "", checklist)
}

// CreateTaskWithRoom delegates guidance snapshots, task identity and room binding to the Owner API.
func (c *CuanClient) CreateTaskWithRoom(ctx context.Context, projectID, title, instructions, priority, roomID string, checklist []string) (map[string]any, error) {
	items := make([]map[string]any, 0, len(checklist))
	for _, text := range checklist {
		items = append(items, map[string]any{"text": text, "completed": false})
	}
	payload := map[string]any{"project_id": projectID, "title": title, "instructions": instructions, "priority": priority, "dod_checklist": items}
	if strings.TrimSpace(roomID) != "" {
		payload["source_room_id"] = strings.TrimSpace(roomID)
	}
	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/tasks", payload)
	if err != nil {
		return nil, fmt.Errorf("task creation could not be confirmed; inspect the task board before retrying")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("task creation was not confirmed (status %d); inspect the task board before retrying", resp.StatusCode)
	}
	var result map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("task creation returned an unreadable receipt; inspect the task board before retrying")
	}
	if id, ok := result["id"].(string); !ok || strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("task creation returned no task identity; inspect the task board before retrying")
	}
	redactTaskDiagnostic(result)
	return result, nil
}

// UpdateTask updates task status, summary, verification evidence, and optional
// evidence for the task's existing acceptance checklist.
func (c *CuanClient) UpdateTask(ctx context.Context, taskID, status, summary, completeNote string, checklist *[]task.DoDItem) (map[string]any, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}

	payload := map[string]any{}
	if status != "" {
		// Normalize status synonyms
		switch strings.ToLower(status) {
		case "doing", "in_progress", "progress":
			payload["status"] = "in_progress"
		case "ready_for_review", "review":
			payload["status"] = "review"
		case "done", "completed":
			payload["status"] = "done"
		case "blocked":
			payload["status"] = "blocked"
		case "todo", "backlog":
			payload["status"] = "backlog"
		case "canceled", "cancelled":
			payload["status"] = "canceled"
		default:
			payload["status"] = status
		}
	}
	if summary != "" {
		payload["summary"] = summary
	}
	if completeNote != "" {
		payload["complete_note"] = completeNote
	}
	if checklist != nil {
		payload["dod_checklist"] = *checklist
	}

	endpoint := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("update task: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal updated task: %w", err)
	}
	return res, nil
}

// ReassignTaskProject moves an inactive task to a project through the Owner API.
// The server validates task state and refreshes the task's project guidance snapshot.
func (c *CuanClient) ReassignTaskProject(ctx context.Context, taskID, projectID string) (map[string]any, error) {
	taskID = strings.TrimSpace(taskID)
	projectID = strings.TrimSpace(projectID)
	if taskID == "" || projectID == "" {
		return nil, fmt.Errorf("task_id and project_id are required")
	}
	endpoint := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, map[string]any{"project_ids": []string{projectID}})
	if err != nil {
		return nil, fmt.Errorf("reassign task project: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("reassign task project failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var result map[string]any
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		return nil, fmt.Errorf("reassign task project returned an unreadable response: %w", err)
	}
	return result, nil
}

// LinkTaskToRoom binds an existing task to an inbox room (source_room_id).
func (c *CuanClient) LinkTaskToRoom(ctx context.Context, taskID, roomID string) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/tasks/%s", url.PathEscape(taskID))
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, map[string]any{"source_room_id": roomID})
	if err != nil {
		return nil, fmt.Errorf("link task to room: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("link task to room failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal linked task: %w", err)
	}
	return res, nil
}

// ListProjects queries projects from the Cuan API.
func (c *CuanClient) ListProjects(ctx context.Context, limit int) ([]map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/projects", nil)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list projects failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Projects []map[string]any `json:"projects"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal projects: %w", err)
	}

	if data.Projects == nil {
		data.Projects = []map[string]any{}
	}
	return data.Projects, nil
}

// GetProject queries a single project from the Cuan API.
func (c *CuanClient) GetProject(ctx context.Context, projectRef string) (map[string]any, error) {
	projectRef = strings.TrimSpace(projectRef)
	if projectRef == "" {
		return nil, fmt.Errorf("project ID or name is required")
	}
	result, status, err := c.getProjectByID(ctx, projectRef)
	if err != nil || status != http.StatusNotFound {
		return result, err
	}

	// The public tool accepts a project name as well as an ID. The detail route
	// is ID-only, so resolve a name through the Owner-scoped project inventory
	// rather than returning a false not-found result.
	projects, err := c.ListProjects(ctx, 100)
	if err != nil {
		return nil, fmt.Errorf("resolve project name from project inventory: %w", err)
	}
	needle := strings.ToLower(projectRef)
	matches := make(map[string]map[string]any)
	for _, project := range projects {
		id, _ := project["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		name, _ := project["name"].(string)
		repoName, _ := project["repo_name"].(string)
		if strings.EqualFold(strings.TrimSpace(name), needle) || strings.EqualFold(strings.TrimSpace(repoName), needle) {
			matches[id] = project
		}
	}
	if len(matches) == 0 {
		return map[string]any{"error": "project_not_found", "project_id": projectRef}, nil
	}
	if len(matches) > 1 {
		ids := make([]string, 0, len(matches))
		for id := range matches {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return map[string]any{"error": "project_name_ambiguous", "project_name": projectRef, "project_ids": ids}, nil
	}
	for id := range matches {
		resolved, status, err := c.getProjectByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			return map[string]any{"error": "project_not_found", "project_id": projectRef}, nil
		}
		return resolved, nil
	}
	return map[string]any{"error": "project_not_found", "project_id": projectRef}, nil
}

func (c *CuanClient) getProjectByID(ctx context.Context, projectID string) (map[string]any, int, error) {
	endpoint := fmt.Sprintf("/api/v1/projects/%s", url.PathEscape(projectID))
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("get project: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{
			"error":      "project_not_found",
			"project_id": projectID,
		}, resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("get project failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("unmarshal project: %w", err)
	}
	return res, resp.StatusCode, nil
}

// RotateProjectTerminalGitToken rotates the git askpass token for an active project terminal session.
func (c *CuanClient) RotateProjectTerminalGitToken(ctx context.Context, projectID string) (map[string]any, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/terminal/rotate-git-token", url.PathEscape(projectID))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("rotate terminal git token: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("rotate terminal git token failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal rotate terminal git token response: %w", err)
	}
	return res, nil
}

// ListProjectDeployments queries recent deployments for a project from the Cuan API.
func (c *CuanClient) ListProjectDeployments(ctx context.Context, projectID string, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 20
	}
	if boundTaskSession() {
		subPath := "/reads/deployments?limit=" + fmt.Sprintf("%d", limit)
		if strings.TrimSpace(projectID) != "" {
			subPath += "&project_id=" + url.QueryEscape(strings.TrimSpace(projectID))
		}
		result, err := doTaskSessionReadRequest(ctx, subPath)
		if err != nil {
			return nil, fmt.Errorf("list project deployments: %w", err)
		}
		mapped, _ := result.(map[string]any)
		return withoutDeploymentWebhookSecret(mapped), nil
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/deployments?limit=%d", url.PathEscape(projectID), limit)
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list project deployments: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list project deployments failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal deployments: %w", err)
	}
	return withoutDeploymentWebhookSecret(res), nil
}

// GetProjectServerMetrics reads recent cached telemetry for BYOS servers
// assigned to a project's deployments. It never initiates an SSH probe.
func (c *CuanClient) GetProjectServerMetrics(ctx context.Context, projectID string, limit int) (map[string]any, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if limit < 1 || limit > 30 {
		return nil, fmt.Errorf("limit must be an integer from 1 to 30")
	}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if boundTaskSession() {
		query.Set("project_id", projectID)
		result, err := doTaskSessionReadRequest(ctx, "/reads/server-metrics?"+query.Encode())
		if err != nil {
			return nil, fmt.Errorf("get project server metrics: %w", err)
		}
		mapped, _ := result.(map[string]any)
		return mapped, nil
	}
	proj, err := c.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	resolved, _ := proj["id"].(string)
	if resolved == "" {
		return proj, nil
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/server-metrics?%s", url.PathEscape(resolved), query.Encode())
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get project server metrics: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get project server metrics failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var result map[string]any
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		return nil, fmt.Errorf("unmarshal project server metrics response: %w", err)
	}
	return result, nil
}

// Deployment history is safe to show to agents and CLI callers, but the
// owner-facing API response also carries the signing secret used by the deploy
// webhook. Keep that credential out of the generic read surface.
func withoutDeploymentWebhookSecret(result map[string]any) map[string]any {
	if result != nil {
		delete(result, "webhook_secret")
	}
	return result
}

// GetProjectDeployment queries a single deployment (including build/deploy logs) from the Cuan API.
func (c *CuanClient) GetProjectDeployment(ctx context.Context, projectID, deploymentID string) (map[string]any, error) {
	if boundTaskSession() {
		// Scoped capability read: compact deployment + step summaries for
		// the bound project only; raw logs and webhook secrets stay Owner-side.
		subPath := "/reads/deployments/" + url.PathEscape(strings.TrimSpace(deploymentID))
		if strings.TrimSpace(projectID) != "" {
			subPath += "?project_id=" + url.QueryEscape(strings.TrimSpace(projectID))
		}
		result, err := doTaskSessionReadRequest(ctx, subPath)
		if err != nil {
			return nil, fmt.Errorf("get project deployment: %w", err)
		}
		mapped, _ := result.(map[string]any)
		return mapped, nil
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/deployments/%s", url.PathEscape(projectID), url.PathEscape(deploymentID))
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get project deployment: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get project deployment failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal deployment detail: %w", err)
	}
	return res, nil
}

// GetProjectTerminalStatus queries the project terminal status, upstream integrity, and worker log tail.
func (c *CuanClient) GetProjectTerminalStatus(ctx context.Context, projectID string) (map[string]any, error) {
	return c.projectTerminalStatus(ctx, projectID, false)
}

func (c *CuanClient) projectTerminalStatus(ctx context.Context, projectID string, verifyMCP bool, scope ...string) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/projects/%s/terminal/status", url.PathEscape(projectID))
	query := url.Values{}
	if verifyMCP {
		query.Set("verify_mcp", "1")
	}
	if len(scope) != 0 && scope[0] != "" {
		mode := "isolated"
		if len(scope) > 1 && scope[1] == "recovery" {
			mode = "recovery"
		}
		query.Set("workspace", mode)
		query.Set("task_id", scope[0])
	}
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get project terminal status: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get project terminal status failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal terminal status: %w", err)
	}
	return res, nil
}

// ListScheduledTasks queries user-defined recurring routines from Cuan.
func (c *CuanClient) ListScheduledTasks(ctx context.Context) ([]map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/system/scheduler/tasks", nil)
	if err != nil {
		return nil, fmt.Errorf("list scheduled tasks: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list scheduled tasks failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal scheduled tasks: %w", err)
	}
	if data.Tasks == nil {
		data.Tasks = []map[string]any{}
	}
	return data.Tasks, nil
}

// CreateScheduledTask registers a new recurring routine in Cuan.
func (c *CuanClient) CreateScheduledTask(ctx context.Context, payload map[string]any) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/system/scheduler/tasks", payload)
	if err != nil {
		return nil, fmt.Errorf("create scheduled task: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create scheduled task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal created scheduled task: %w", err)
	}
	return res, nil
}

// UpdateScheduledTask modifies an existing recurring routine in Cuan by ID.
func (c *CuanClient) UpdateScheduledTask(ctx context.Context, id string, payload map[string]any) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/system/scheduler/tasks/%s", url.PathEscape(id))
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("update scheduled task: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update scheduled task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal updated scheduled task: %w", err)
	}
	return res, nil
}

// DeleteScheduledTask removes a recurring routine in Cuan by ID.
func (c *CuanClient) DeleteScheduledTask(ctx context.Context, id string) error {
	endpoint := fmt.Sprintf("/api/v1/system/scheduler/tasks/%s", url.PathEscape(id))
	resp, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return fmt.Errorf("delete scheduled task: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete scheduled task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	return nil
}

// ToggleScheduledTask enables or disables a recurring routine in Cuan.
func (c *CuanClient) ToggleScheduledTask(ctx context.Context, id string, enabled *bool) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/system/scheduler/tasks/%s/toggle", url.PathEscape(id))
	var body any
	if enabled != nil {
		body = map[string]any{"enabled": *enabled}
	}
	resp, err := c.doRequest(ctx, http.MethodPatch, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("toggle scheduled task: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("toggle scheduled task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal toggle result: %w", err)
	}
	return res, nil
}

// TriggerScheduledTask triggers an immediate execution of a scheduled routine in Cuan.
func (c *CuanClient) TriggerScheduledTask(ctx context.Context, id string) error {
	endpoint := fmt.Sprintf("/api/v1/system/scheduler/tasks/%s/trigger", url.PathEscape(id))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return fmt.Errorf("trigger scheduled task: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("trigger scheduled task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	return nil
}

// CreateProject creates a new project in Cuan.
func (c *CuanClient) CreateProject(ctx context.Context, name, description, repoURL, branch string) (map[string]any, error) {
	payload := map[string]any{"name": name}
	if description != "" {
		payload["description"] = description
	}
	if repoURL != "" {
		payload["repo_url"] = repoURL
	}
	if branch != "" {
		payload["default_branch"] = branch
	}
	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/projects", payload)
	if err != nil {
		return nil, fmt.Errorf("create project: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create project failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal create project result: %w", err)
	}
	return res, nil
}

// ListApps lists apps from the running Cuan server.
func (c *CuanClient) ListApps(ctx context.Context) (map[string]any, error) {
	return c.getJSONMap(ctx, "/api/v1/apps", "list apps")
}

// ListRemoteMCPTools lists active tools from connected custom Remote MCP servers.
// If CUAN_AGENT_ID is configured in the environment, listing is filtered to that agent's
// permitted skills.
func (c *CuanClient) ListRemoteMCPTools(ctx context.Context) ([]mcp.ToolDefinition, error) {
	return c.ListRemoteMCPToolsForAgent(ctx, strings.TrimSpace(os.Getenv("CUAN_AGENT_ID")))
}

// ListRemoteMCPToolsForAgent lists active remote MCP tools permitted for agentID
// (or all connected remote tools when agentID is empty).
func (c *CuanClient) ListRemoteMCPToolsForAgent(ctx context.Context, agentID string) ([]mcp.ToolDefinition, error) {
	return c.ListRemoteMCPToolsForAgentInProject(ctx, agentID, "")
}

func (c *CuanClient) ListRemoteMCPToolsForAgentInProject(ctx context.Context, agentID, projectID string) ([]mcp.ToolDefinition, error) {
	result, err := c.DiscoverRemoteMCPToolsForAgentInProject(ctx, agentID, projectID)
	return result.Tools, err
}

func (c *CuanClient) DiscoverRemoteMCPToolsForAgentInProject(ctx context.Context, agentID, projectID string) (mcp.RemoteMCPToolDiscovery, error) {
	endpoint := "/api/v1/mcp/remote-tools"
	query := url.Values{}
	if normAgent := mcp.NormalizeSkillAgentID(agentID); normAgent != "" {
		query.Set("agent_id", normAgent)
	}
	if strings.TrimSpace(projectID) != "" {
		query.Set("project_id", strings.TrimSpace(projectID))
	}
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("list remote mcp tools: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("list remote mcp tools failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var payload mcp.RemoteMCPToolDiscovery
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("unmarshal remote mcp tools: %w", err)
	}
	return payload, nil
}

func (c *CuanClient) ListRemoteMCPContextForAgentInProject(ctx context.Context, agentID, projectID string, kind mcp.RemoteMCPContextKind) (mcp.RemoteMCPContext, error) {
	endpoint := remoteMCPContextEndpoint(agentID, projectID, "", kind)
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return mcp.RemoteMCPContext{}, fmt.Errorf("list remote mcp context: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mcp.RemoteMCPContext{}, fmt.Errorf("list remote mcp context failed (status %d): %s", resp.StatusCode, string(body))
	}
	var payload mcp.RemoteMCPContext
	if err := json.Unmarshal(body, &payload); err != nil {
		return mcp.RemoteMCPContext{}, fmt.Errorf("unmarshal remote mcp context: %w", err)
	}
	if payload.Resources == nil {
		payload.Resources = []map[string]any{}
	}
	if payload.Prompts == nil {
		payload.Prompts = []map[string]any{}
	}
	return payload, nil
}

func (c *CuanClient) ReadRemoteMCPResourceForAgentInProject(ctx context.Context, agentID, projectID, uri string) (map[string]any, error) {
	return c.remoteMCPContextCall(ctx, agentID, projectID, "/resources/read", map[string]any{"uri": uri})
}

func (c *CuanClient) GetRemoteMCPPromptForAgentInProject(ctx context.Context, agentID, projectID, name string, arguments map[string]any) (map[string]any, error) {
	return c.remoteMCPContextCall(ctx, agentID, projectID, "/prompts/get", map[string]any{"name": name, "arguments": arguments})
}

func (c *CuanClient) remoteMCPContextCall(ctx context.Context, agentID, projectID, subPath string, payload map[string]any) (map[string]any, error) {
	endpoint := remoteMCPContextEndpoint(agentID, projectID, subPath, mcp.RemoteMCPAllContext)
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("remote mcp context request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("remote mcp context request failed (status %d): %s", resp.StatusCode, string(body))
	}
	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("unmarshal remote mcp context result: %w", err)
	}
	return result, nil
}

func remoteMCPContextEndpoint(agentID, projectID, subPath string, kind mcp.RemoteMCPContextKind) string {
	endpoint := "/api/v1/mcp/remote-context" + subPath
	query := url.Values{}
	if normAgent := mcp.NormalizeSkillAgentID(agentID); normAgent != "" {
		query.Set("agent_id", normAgent)
	}
	if strings.TrimSpace(projectID) != "" {
		query.Set("project_id", strings.TrimSpace(projectID))
	}
	if kind != mcp.RemoteMCPAllContext {
		query.Set("kind", string(kind))
	}
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	return endpoint
}

// ExecuteRemoteMCPTool invokes a tool on a connected custom Remote MCP server.
func (c *CuanClient) ExecuteRemoteMCPTool(ctx context.Context, name string, args map[string]any) (*mcp.ToolCallResponse, error) {
	return c.ExecuteRemoteMCPToolForAgent(ctx, strings.TrimSpace(os.Getenv("CUAN_AGENT_ID")), name, args)
}

// ExecuteRemoteMCPToolForAgent invokes a remote MCP tool scoped by agentID permissions.
func (c *CuanClient) ExecuteRemoteMCPToolForAgent(ctx context.Context, agentID, name string, args map[string]any) (*mcp.ToolCallResponse, error) {
	return c.ExecuteRemoteMCPToolForAgentInProject(ctx, agentID, "", name, args)
}

func (c *CuanClient) ExecuteRemoteMCPToolForAgentInProject(ctx context.Context, agentID, projectID, name string, args map[string]any) (*mcp.ToolCallResponse, error) {
	return c.ExecuteRemoteMCPToolWithInputForAgentInProject(ctx, agentID, projectID, name, args, "", nil)
}

// ExecuteRemoteMCPToolWithInputForAgentInProject resumes a remote MCP call
// after the provider requested typed input, preserving its opaque continuation
// state within the same agent and project scope.
func (c *CuanClient) ExecuteRemoteMCPToolWithInputForAgentInProject(ctx context.Context, agentID, projectID, name string, args map[string]any, requestState string, inputResponses map[string]any) (*mcp.ToolCallResponse, error) {
	payload := map[string]any{
		"name":      name,
		"arguments": args,
	}
	if invocationID := remoteMCPInvocationID(ctx); invocationID != "" {
		payload["invocation_id"] = invocationID
	}
	if strings.TrimSpace(requestState) != "" {
		payload["request_state"] = requestState
	}
	if len(inputResponses) > 0 {
		payload["input_responses"] = inputResponses
	}
	if normAgent := mcp.NormalizeSkillAgentID(agentID); normAgent != "" {
		payload["agent_id"] = normAgent
	}
	if strings.TrimSpace(projectID) != "" {
		payload["project_id"] = strings.TrimSpace(projectID)
	}
	baseHTTPClient := c.HTTPClient
	if baseHTTPClient == nil {
		baseHTTPClient = http.DefaultClient
	}
	remoteHTTPClient := &http.Client{
		Transport:     baseHTTPClient.Transport,
		CheckRedirect: baseHTTPClient.CheckRedirect,
		Jar:           baseHTTPClient.Jar,
		Timeout:       configuredRemoteMCPToolExecutionTimeout(),
	}
	resp, err := c.doRequestWithHTTPClient(ctx, http.MethodPost, "/api/v1/mcp/remote-tools/call", payload, remoteHTTPClient)
	if err != nil {
		return nil, fmt.Errorf("execute remote mcp tool: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil, errRemoteMCPToolNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("execute remote mcp tool failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var callResp mcp.ToolCallResponse
	if err := json.Unmarshal(bodyBytes, &callResp); err != nil {
		return nil, fmt.Errorf("unmarshal remote mcp tool response: %w", err)
	}
	return &callResp, nil
}

var errRemoteMCPToolNotFound = fmt.Errorf("remote mcp tool not found")

// ListSkills lists skills from the running Cuan server.
func (c *CuanClient) ListSkills(ctx context.Context) (map[string]any, error) {
	return c.getJSONMap(ctx, "/api/v1/skills", "list skills")
}

// ToggleAgentSkill toggles a skill for an agent via the running Cuan server.
func (c *CuanClient) ToggleAgentSkill(ctx context.Context, agentID, skillID string, enabled bool) (map[string]any, error) {
	targetAgent := mcp.NormalizeSkillAgentID(agentID)
	if targetAgent == "" {
		targetAgent = "agent_cuan"
	}
	endpoint := fmt.Sprintf("/api/v1/agents/%s/skills", url.PathEscape(targetAgent))
	payload := map[string]any{
		"skills": []map[string]any{{"skill_id": skillID, "enabled": enabled}},
	}
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("toggle agent skill: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("toggle agent skill failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal toggle agent skill: %w", err)
	}
	return res, nil
}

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
func (c *CuanClient) UpdateProject(ctx context.Context, id, name, description, repoURL, branch string) (map[string]any, error) {
	proj, err := c.GetProject(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get current project: %w", err)
	}
	realID, _ := proj["id"].(string)
	if realID == "" {
		realID = id
	}
	currentName, _ := proj["name"].(string)
	if name == "" {
		name = currentName
	}
	currentRepo, _ := proj["repo_url"].(string)
	if repoURL == "" {
		repoURL = currentRepo
	}
	currentBranch, _ := proj["default_branch"].(string)
	if branch == "" {
		branch = currentBranch
		if branch == "" {
			branch = "main"
		}
	}
	var cuanSettings map[string]any
	if meta, ok := proj["metadata"].(map[string]any); ok {
		if cs, ok := meta["cuan_settings"].(map[string]any); ok {
			cuanSettings = cs
		}
	}
	goal, _ := proj["goal"].(string)
	if goal == "" && cuanSettings != nil {
		goal, _ = cuanSettings["goal"].(string)
	}
	if description != "" {
		goal = description
	}
	instructions, _ := proj["instructions"].(string)
	if instructions == "" && cuanSettings != nil {
		instructions, _ = cuanSettings["instructions"].(string)
	}

	payload := map[string]any{
		"name":           name,
		"repo_url":       repoURL,
		"default_branch": branch,
		"goal":           goal,
		"instructions":   instructions,
	}
	if cuanSettings != nil {
		for _, k := range []string{"deploy_branch", "deploy_script", "auto_deploy", "environment"} {
			if v, ok := cuanSettings[k]; ok {
				payload[k] = v
			}
		}
	}
	if updatedAtStr, ok := proj["updated_at"].(string); ok && updatedAtStr != "" {
		if t, parseErr := time.Parse(time.RFC3339Nano, updatedAtStr); parseErr == nil {
			payload["expected_updated_at"] = t
		} else if t, parseErr := time.Parse(time.RFC3339, updatedAtStr); parseErr == nil {
			payload["expected_updated_at"] = t
		}
	}

	endpoint := fmt.Sprintf("/api/v1/projects/%s/settings", url.PathEscape(realID))
	resp, err := c.doRequest(ctx, http.MethodPatch, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("update project: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update project failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal update project result: %w", err)
	}
	return res, nil
}

// GetProjectDeploymentConfig retrieves deployment configuration for a project.
func (c *CuanClient) GetProjectDeploymentConfig(ctx context.Context, id string) (map[string]any, error) {
	proj, err := c.GetProject(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get current project: %w", err)
	}
	realID, _ := proj["id"].(string)
	if realID == "" {
		realID = id
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/deployment-config", url.PathEscape(realID))
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get project deployment config: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get project deployment config failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal deployment config result: %w", err)
	}
	return res, nil
}

// UpdateProjectDeploymentConfig updates deployment configuration for a project.
func (c *CuanClient) UpdateProjectDeploymentConfig(ctx context.Context, id string, autoDeploy *bool, branch string, script *string) (map[string]any, error) {
	proj, err := c.GetProject(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get current project: %w", err)
	}
	realID, _ := proj["id"].(string)
	if realID == "" {
		realID = id
	}
	payload := map[string]any{
		"deploy_branch": branch,
	}
	if script != nil {
		payload["deploy_script"] = *script
	}
	if autoDeploy != nil {
		payload["auto_deploy"] = *autoDeploy
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/deployment-config", url.PathEscape(realID))
	resp, err := c.doRequest(ctx, http.MethodPut, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("update project deployment config: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update project deployment config failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal update deployment config result: %w", err)
	}
	return res, nil
}

// PushProjectRepo pushes a branch from a project's workspace via the server's saved GitHub connection.
func (c *CuanClient) PushProjectRepo(ctx context.Context, id, branch string, allowDefault bool) (map[string]any, error) {
	return c.pushProjectRepo(ctx, id, branch, "", "", "", "", allowDefault)
}

func (c *CuanClient) pushProjectRepo(ctx context.Context, id, branch, terminalCommit, scope, taskID, attemptID string, allowDefault bool) (map[string]any, error) {
	payload := map[string]any{}
	if strings.TrimSpace(branch) != "" {
		payload["branch"] = strings.TrimSpace(branch)
	}
	if allowDefault {
		payload["allow_default"] = true
	}
	if terminalCommit != "" {
		payload["terminal_commit"] = terminalCommit
		if scope != "" {
			payload["terminal_scope"] = scope
		}
		if taskID != "" && attemptID != "" {
			payload["terminal_task_id"] = taskID
			payload["terminal_attempt_id"] = attemptID
		}
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/repo/push", url.PathEscape(id))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("push project repo: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("push project repo failed (status %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal push result: %w", err)
	}
	return res, nil
}

// CreateContact creates a new contact in Cuan.
func (c *CuanClient) CreateContact(ctx context.Context, name, email, phone, role, company, notes string) (map[string]any, error) {
	reqID := db.GenerateUUID()
	payload := map[string]any{
		"request_id": reqID,
		"name":       name,
		"email":      email,
	}
	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/contacts", payload)
	if err != nil {
		return nil, fmt.Errorf("create contact: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create contact failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal create contact result: %w", err)
	}
	if notes != "" {
		contactID, _ := res["id"].(string)
		if contactID == "" {
			contactID = reqID
		}
		notePayload := map[string]any{
			"request_id": db.GenerateUUID(),
			"kind":       "note",
			"body":       notes,
		}
		noteEndpoint := fmt.Sprintf("/api/v1/contacts/%s/memory", url.PathEscape(contactID))
		if noteResp, noteErr := c.doRequest(ctx, http.MethodPost, noteEndpoint, notePayload); noteErr == nil {
			noteResp.Body.Close()
		}
	}
	return res, nil
}

// UpdateContact updates an existing contact in Cuan.
func (c *CuanClient) UpdateContact(ctx context.Context, id, name, email, phone, role, company, notes string) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/contacts/%s", url.PathEscape(id))
	var tags []string
	if role != "" {
		tags = append(tags, role)
	}
	if company != "" {
		tags = append(tags, company)
	}
	payload := map[string]any{"tags": tags}
	resp, err := c.doRequest(ctx, http.MethodPatch, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("update contact: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update contact failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal update contact result: %w", err)
	}
	if notes != "" {
		notePayload := map[string]any{
			"request_id": db.GenerateUUID(),
			"kind":       "note",
			"body":       notes,
		}
		noteEndpoint := fmt.Sprintf("/api/v1/contacts/%s/memory", url.PathEscape(id))
		if noteResp, noteErr := c.doRequest(ctx, http.MethodPost, noteEndpoint, notePayload); noteErr == nil {
			noteResp.Body.Close()
		}
	}
	return res, nil
}

// ListTeamMembers lists human team members in Cuan.
func (c *CuanClient) ListTeamMembers(ctx context.Context) ([]map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/team/members", nil)
	if err != nil {
		return nil, fmt.Errorf("list team members: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list team members failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var wrapper struct {
		Members     []map[string]any `json:"members"`
		Invitations []map[string]any `json:"invitations"`
	}
	if err := json.Unmarshal(bodyBytes, &wrapper); err == nil && (wrapper.Members != nil || wrapper.Invitations != nil) {
		result := make([]map[string]any, 0, len(wrapper.Members)+len(wrapper.Invitations))
		result = append(result, wrapper.Members...)
		for _, inv := range wrapper.Invitations {
			inv["status"] = "invited"
			result = append(result, inv)
		}
		return result, nil
	}
	var members []map[string]any
	if err := json.Unmarshal(bodyBytes, &members); err != nil {
		return nil, fmt.Errorf("unmarshal team members: %w", err)
	}
	return members, nil
}

// UpdateProviderAccount updates AI provider account settings.
func (c *CuanClient) UpdateProviderAccount(ctx context.Context, accountID, label, modelID, fallbackModelID string, allowFallback, allowFailover *bool) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/provider-accounts/%s", url.PathEscape(accountID))
	payload := map[string]any{}
	if label != "" || modelID != "" {
		// Preserve existing label/model_id because PATCH /provider-accounts/{id}
		// requires non-empty label and overwrites both fields.
		if accounts, listErr := c.ListProviderAccounts(ctx); listErr == nil {
			for _, acct := range accounts {
				if acct != nil && acct.ID == accountID {
					if label == "" {
						label = acct.Label
					}
					if modelID == "" {
						modelID = acct.ModelID
					}
					break
				}
			}
		}
	}
	if label != "" {
		payload["label"] = label
	}
	if modelID != "" {
		payload["model_id"] = modelID
	}
	var res map[string]any
	if len(payload) > 0 {
		resp, err := c.doRequest(ctx, http.MethodPatch, endpoint, payload)
		if err != nil {
			return nil, fmt.Errorf("update provider account: %w", err)
		}
		defer resp.Body.Close()
		bodyBytes, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("update provider account failed (status %d): %s", resp.StatusCode, string(bodyBytes))
		}
		_ = json.Unmarshal(bodyBytes, &res)
	}
	if allowFallback != nil || fallbackModelID != "" {
		fallbackEndpoint := fmt.Sprintf("/api/v1/provider-accounts/%s/model-fallback", url.PathEscape(accountID))
		fbPayload := map[string]any{}
		if allowFallback != nil {
			fbPayload["enabled"] = *allowFallback
		} else {
			fbPayload["enabled"] = true
		}
		if fallbackModelID != "" {
			fbPayload["model_id"] = fallbackModelID
		}
		resp, err := c.doRequest(ctx, http.MethodPatch, fallbackEndpoint, fbPayload)
		if err != nil {
			return nil, fmt.Errorf("update provider account fallback: %w", err)
		}
		defer resp.Body.Close()
		bodyBytes, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("update provider account fallback failed (status %d): %s", resp.StatusCode, string(bodyBytes))
		}
		_ = json.Unmarshal(bodyBytes, &res)
	}
	if allowFailover != nil {
		failoverEndpoint := fmt.Sprintf("/api/v1/provider-accounts/%s/failover", url.PathEscape(accountID))
		resp, err := c.doRequest(ctx, http.MethodPatch, failoverEndpoint, map[string]any{"enabled": *allowFailover})
		if err != nil {
			return nil, fmt.Errorf("update provider account failover: %w", err)
		}
		defer resp.Body.Close()
		bodyBytes, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("update provider account failover failed (status %d): %s", resp.StatusCode, string(bodyBytes))
		}
		_ = json.Unmarshal(bodyBytes, &res)
	}
	if res == nil {
		res = map[string]any{"account_id": accountID, "status": "updated"}
	}
	return res, nil
}

// GetBrandMemory reads brand taste guidelines and memory in Cuan.
func (c *CuanClient) GetBrandMemory(ctx context.Context) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/taste", nil)
	if err != nil {
		return nil, fmt.Errorf("get brand memory: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get brand memory failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal brand memory: %w", err)
	}
	return res, nil
}

// UpdateBrandMemory updates brand taste guidelines in Cuan.
func (c *CuanClient) UpdateBrandMemory(ctx context.Context, guidelines string) (map[string]any, error) {
	payload := map[string]any{
		"category": "brand",
		"topic":    "guidelines",
		"content":  guidelines,
	}
	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/taste/items", payload)
	if err != nil {
		return nil, fmt.Errorf("update brand memory: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update brand memory failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal update brand memory result: %w", err)
	}
	return res, nil
}

// RunTask dispatches an execution attempt for a task in Cuan.
func (c *CuanClient) RunTask(ctx context.Context, taskID, agentID, revision string) (map[string]any, error) {
	reqID := db.GenerateUUID()
	payload := map[string]any{
		"request_id": reqID,
		"agent_id":   agentID,
		"revision":   revision,
	}
	endpoint := fmt.Sprintf("/api/v1/tasks/%s/run-agent", url.PathEscape(taskID))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("run task: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("run task failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal run task result: %w", err)
	}
	return res, nil
}
