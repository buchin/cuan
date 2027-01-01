package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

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

// TriggerProjectDeployment enqueues a new deployment for a project (optionally pinned to a branch/commit SHA).
func (c *CuanClient) TriggerProjectDeployment(ctx context.Context, projectID, branch, commitSHA string) (map[string]any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	payload := map[string]any{
		"trigger_source": "manual",
	}
	if b := strings.TrimSpace(branch); b != "" {
		payload["branch"] = b
	}
	if sha := strings.TrimSpace(commitSHA); sha != "" {
		payload["commit_sha"] = sha
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/deployments", url.PathEscape(projectID))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("trigger project deployment: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("trigger project deployment failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal trigger deployment result: %w", err)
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
func (c *CuanClient) UpdateProject(ctx context.Context, id, name, description, repoURL, branch string) (map[string]any, error) {
	proj, err := c.GetProject(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get current project: %w", err)
	}
	if errCode, _ := proj["error"].(string); errCode != "" {
		return nil, fmt.Errorf("cannot resolve project %q: %s", id, errCode)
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
	if errCode, _ := proj["error"].(string); errCode != "" {
		return nil, fmt.Errorf("cannot resolve project %q: %s", id, errCode)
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
	if errCode, _ := proj["error"].(string); errCode != "" {
		return nil, fmt.Errorf("cannot resolve project %q: %s", id, errCode)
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

// DeleteProject permanently deletes a project workspace in Cuan via DELETE /api/v1/projects/{id}.
func (c *CuanClient) DeleteProject(ctx context.Context, id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	proj, err := c.GetProject(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get current project: %w", err)
	}
	if errCode, _ := proj["error"].(string); errCode != "" {
		return nil, fmt.Errorf("cannot resolve project %q: %s", id, errCode)
	}
	realID, _ := proj["id"].(string)
	if realID == "" {
		realID = id
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s", url.PathEscape(realID))
	resp, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("delete project: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("delete project failed (status %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	res := map[string]any{"id": realID, "status": "deleted"}
	if len(strings.TrimSpace(string(bodyBytes))) > 0 {
		var parsed map[string]any
		if err := json.Unmarshal(bodyBytes, &parsed); err == nil && len(parsed) > 0 {
			return parsed, nil
		}
	}
	return res, nil
}

// CreateContact creates a new contact in Cuan.
