package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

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
// Pass modelID="auto" to explicitly reset a pinned model back to Auto (empty model_id).
func (c *CuanClient) UpdateProviderAccount(ctx context.Context, accountID, label, modelID, fallbackModelID string, allowFallback, allowFailover *bool) (map[string]any, error) {
	endpoint := fmt.Sprintf("/api/v1/provider-accounts/%s", url.PathEscape(accountID))
	resetToAuto := strings.EqualFold(strings.TrimSpace(modelID), "auto")
	if resetToAuto {
		modelID = ""
	}
	payload := map[string]any{}
	if label != "" || modelID != "" || resetToAuto {
		// Preserve existing label/model_id because PATCH /provider-accounts/{id}
		// requires non-empty label and overwrites both fields.
		if accounts, listErr := c.ListProviderAccounts(ctx); listErr == nil {
			for _, acct := range accounts {
				if acct != nil && acct.ID == accountID {
					if label == "" {
						label = acct.Label
					}
					if modelID == "" && !resetToAuto {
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
	if resetToAuto {
		payload["model_id"] = ""
	} else if modelID != "" {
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

// ManageBrandMemory adds, updates, or deletes an entry in Cuan Agent Memory.
func (c *CuanClient) ManageBrandMemory(ctx context.Context, action, id, category, topic, content string) (map[string]any, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = "add"
	}
	id = strings.TrimSpace(id)
	category = strings.ToLower(strings.TrimSpace(category))
	topic = strings.TrimSpace(topic)
	content = strings.TrimSpace(content)

	if category != "" && category != "brand" && category != "technical" {
		return nil, fmt.Errorf("invalid memory category %q: must be 'brand' or 'technical'", category)
	}

	var (
		method  string
		path    string
		payload map[string]any
	)
	switch action {
	case "add":
		if content == "" {
			return nil, fmt.Errorf("guidelines content is required to add an Agent Memory item")
		}
		if category == "" {
			category = "brand"
		}
		if topic == "" {
			topic = "guidelines"
		}
		method = http.MethodPost
		path = "/api/v1/taste/items"
		payload = map[string]any{
			"category": category,
			"topic":    topic,
			"content":  content,
		}
	case "update":
		if id == "" {
			return nil, fmt.Errorf("id is required to update an Agent Memory item (call get_brand_memory first)")
		}
		payload = map[string]any{}
		if category != "" {
			payload["category"] = category
		}
		if topic != "" {
			payload["topic"] = topic
		}
		if content != "" {
			payload["content"] = content
		}
		if len(payload) == 0 {
			return nil, fmt.Errorf("at least one of category, topic, or guidelines is required to update an Agent Memory item")
		}
		method = http.MethodPut
		path = "/api/v1/taste/items/" + url.PathEscape(id)
	case "delete":
		if id == "" {
			return nil, fmt.Errorf("id is required to delete an Agent Memory item (call get_brand_memory first)")
		}
		method = http.MethodDelete
		path = "/api/v1/taste/items/" + url.PathEscape(id)
	default:
		return nil, fmt.Errorf("invalid action %q: must be 'add', 'update', or 'delete'", action)
	}

	resp, err := c.doRequest(ctx, method, path, payload)
	if err != nil {
		return nil, fmt.Errorf("manage agent memory (%s): %w", action, err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("manage agent memory (%s) failed (status %d): %s", action, resp.StatusCode, string(bodyBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal agent memory result: %w", err)
	}
	return res, nil
}

// UpdateBrandMemory appends a brand or technical memory item in Cuan Agent Memory.
func (c *CuanClient) UpdateBrandMemory(ctx context.Context, guidelines string, opts ...string) (map[string]any, error) {
	category := ""
	topic := ""
	if len(opts) > 0 {
		category = opts[0]
	}
	if len(opts) > 1 {
		topic = opts[1]
	}
	return c.ManageBrandMemory(ctx, "add", "", category, topic, guidelines)
}

// RunTask dispatches an execution attempt for a task in Cuan.
