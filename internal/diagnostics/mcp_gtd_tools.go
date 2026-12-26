package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

func requireOwnerCuanClient(action string) (*CuanClient, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to %s", action)
	}
	return client, nil
}

func decodeAPIJSONResponse(resp *http.Response, op string) (any, error) {
	defer resp.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if readErr != nil {
		return nil, fmt.Errorf("%s failed: could not read response", op)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(bodyBytes, &errResp) == nil {
			if msg := strings.TrimSpace(errResp.Error); msg != "" {
				return nil, fmt.Errorf("%s failed: %s", op, msg)
			}
			if msg := strings.TrimSpace(errResp.Message); msg != "" {
				return nil, fmt.Errorf("%s failed: %s", op, msg)
			}
		}
		return nil, fmt.Errorf("%s failed (HTTP %d)", op, resp.StatusCode)
	}
	if len(strings.TrimSpace(string(bodyBytes))) == 0 {
		return map[string]any{"ok": true}, nil
	}
	var out any
	if err := json.Unmarshal(bodyBytes, &out); err != nil {
		return nil, fmt.Errorf("%s returned invalid JSON", op)
	}
	return out, nil
}

// UpdateTask updates editable fields of an existing task via the Owner API.
func UpdateTask(ctx context.Context, taskID string, fields map[string]any) (any, error) {
	client, err := requireOwnerCuanClient("update tasks")
	if err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	payload := make(map[string]any)
	for _, key := range []string{
		"title", "instructions", "priority", "status", "summary",
		"complete_note", "assigned_agent", "branch_name", "pr_url",
		"source_room_id", "execution_category", "diff_summary", "test_summary",
	} {
		if v, ok := fields[key]; ok && v != nil {
			if s, isStr := v.(string); isStr {
				payload[key] = s
			}
		}
	}
	if v, ok := fields["pr_number"]; ok && v != nil {
		if n, isNum := v.(float64); isNum {
			payload["pr_number"] = int(n)
		}
	}
	if v, ok := fields["dod_checklist"]; ok && v != nil {
		payload["dod_checklist"] = v
	}
	if v, ok := fields["project_ids"]; ok && v != nil {
		payload["project_ids"] = v
	}
	if len(payload) == 0 {
		return nil, fmt.Errorf("at least one task field to update is required")
	}
	resp, err := client.doRequest(ctx, http.MethodPut, "/api/v1/tasks/"+url.PathEscape(taskID), payload)
	if err != nil {
		return nil, fmt.Errorf("update task: %w", err)
	}
	return decodeAPIJSONResponse(resp, "update task")
}

// CancelTask cancels an active or queued task execution via the Owner API.
func CancelTask(ctx context.Context, taskID string) (any, error) {
	client, err := requireOwnerCuanClient("cancel tasks")
	if err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(taskID)+"/cancel", map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("cancel task: %w", err)
	}
	return decodeAPIJSONResponse(resp, "cancel task")
}

// RetryTask queues a retry attempt for a failed, cancelled, or interrupted task.
func RetryTask(ctx context.Context, taskID, agentName, reason string) (any, error) {
	client, err := requireOwnerCuanClient("retry tasks")
	if err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	payload := map[string]any{}
	if strings.TrimSpace(agentName) != "" {
		payload["agent_name"] = strings.TrimSpace(agentName)
	}
	if strings.TrimSpace(reason) != "" {
		payload["reason"] = strings.TrimSpace(reason)
	}
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(taskID)+"/retry", payload)
	if err != nil {
		return nil, fmt.Errorf("retry task: %w", err)
	}
	return decodeAPIJSONResponse(resp, "retry task")
}

// SteerTask sends a live steering instruction to a running task attempt.
func SteerTask(ctx context.Context, taskID, prompt string) (any, error) {
	client, err := requireOwnerCuanClient("steer tasks")
	if err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	prompt = strings.TrimSpace(prompt)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(taskID)+"/steer", map[string]any{"prompt": prompt})
	if err != nil {
		return nil, fmt.Errorf("steer task: %w", err)
	}
	return decodeAPIJSONResponse(resp, "steer task")
}

// DeleteTask deletes an inactive task draft or duplicate via the Owner API.
func DeleteTask(ctx context.Context, taskID string) (any, error) {
	client, err := requireOwnerCuanClient("delete tasks")
	if err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	resp, err := client.doRequest(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(taskID), nil)
	if err != nil {
		return nil, fmt.Errorf("delete task: %w", err)
	}
	return decodeAPIJSONResponse(resp, "delete task")
}

// GetTaskDiff returns git diff stat and working tree status for a task workspace.
func GetTaskDiff(ctx context.Context, taskID string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to inspect task diffs")
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	resp, err := client.doRequest(ctx, http.MethodGet, "/api/v1/tasks/"+url.PathEscape(taskID)+"/diff", nil)
	if err != nil {
		return nil, fmt.Errorf("get task diff: %w", err)
	}
	return decodeAPIJSONResponse(resp, "get task diff")
}

// GetTaskLogs returns execution logs for a task attempt (latest attempt when attemptID is omitted).
func GetTaskLogs(ctx context.Context, taskID, attemptID string, afterID int64, limit int, tail bool) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to inspect task logs")
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	attemptID = strings.TrimSpace(attemptID)
	if attemptID == "" {
		detail, err := client.GetTask(ctx, taskID)
		if err != nil {
			return nil, fmt.Errorf("could not resolve latest attempt for task: %w", err)
		}
		if latest, ok := detail["latest_attempt"].(map[string]any); ok {
			if id, ok := latest["id"].(string); ok {
				attemptID = strings.TrimSpace(id)
			}
		}
		if attemptID == "" {
			return nil, fmt.Errorf("no execution attempts found for task %s", taskID)
		}
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if tail {
		q.Set("tail", "true")
	} else if afterID > 0 {
		q.Set("after_id", fmt.Sprintf("%d", afterID))
	}
	endpoint := fmt.Sprintf("/api/v1/tasks/%s/attempts/%s/logs?%s", url.PathEscape(taskID), url.PathEscape(attemptID), q.Encode())
	resp, err := client.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get task logs: %w", err)
	}
	return decodeAPIJSONResponse(resp, "get task logs")
}

func prepareGitHubListMCP(action, repo, localPath string) (*CuanClient, string, string, error) {
	client := GetCuanClient()
	if boundTaskSession() {
		// In a bound task session the server authenticates via the task
		// capability and fixes the repository to the task's project; no Owner
		// API credentials are expected or used.
		return client, "", "", nil
	}
	if client == nil || !client.IsConfigured() {
		return nil, "", "", fmt.Errorf("Connect Cuan to %s", action)
	}
	ownerName, repoName, err := resolveGitHubRepoTarget(strings.TrimSpace(localPath), strings.TrimSpace(repo))
	if err != nil {
		return nil, "", "", err
	}
	return client, ownerName, repoName, nil
}

// ListGitHubIssuesMCP lists open GitHub issues through the saved Cuan connection.
func ListGitHubIssuesMCP(ctx context.Context, repo, localPath string) (any, error) {
	client, ownerName, repoName, err := prepareGitHubListMCP("list GitHub issues", repo, localPath)
	if err != nil {
		return nil, err
	}
	return client.ListGitHubIssues(ctx, ownerName, repoName)
}

// ListGitHubPullRequestsMCP lists open GitHub pull requests through the saved Cuan connection.
func ListGitHubPullRequestsMCP(ctx context.Context, repo, localPath string) (any, error) {
	client, ownerName, repoName, err := prepareGitHubListMCP("list GitHub pull requests", repo, localPath)
	if err != nil {
		return nil, err
	}
	return client.ListGitHubPullRequests(ctx, ownerName, repoName)
}

// AddContactMemory saves a note, fact, or birthday to a CRM contact's relationship memory.
func AddContactMemory(ctx context.Context, contactID, kind, body string) (any, error) {
	client, err := requireOwnerCuanClient("save contact memory")
	if err != nil {
		return nil, err
	}
	contactID = strings.TrimSpace(contactID)
	if contactID == "" {
		return nil, fmt.Errorf("contact_id is required")
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "fact"
	}
	if kind != "note" && kind != "fact" && kind != "birthday" {
		return nil, fmt.Errorf("kind must be one of: note, fact, birthday")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	payload := map[string]any{
		"request_id": uuid.NewString(),
		"kind":       kind,
		"body":       body,
	}
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/contacts/"+url.PathEscape(contactID)+"/memory", payload)
	if err != nil {
		return nil, fmt.Errorf("add contact memory: %w", err)
	}
	return decodeAPIJSONResponse(resp, "add contact memory")
}

// SearchCuan searches contacts, notes, conversations, projects, tasks, and files via the Owner API.
func SearchCuan(ctx context.Context, query string, offset int) (any, error) {
	client, err := requireOwnerCuanClient("search Cuan")
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 || len([]rune(query)) > 200 {
		return nil, fmt.Errorf("q must be between 2 and 200 characters")
	}
	if offset < 0 {
		offset = 0
	}
	if offset > 1000 {
		offset = 1000
	}
	q := url.Values{}
	q.Set("q", query)
	if offset > 0 {
		q.Set("offset", fmt.Sprintf("%d", offset))
	}
	resp, err := client.doRequest(ctx, http.MethodGet, "/api/v1/search?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("search cuan: %w", err)
	}
	return decodeAPIJSONResponse(resp, "search cuan")
}

// ListContactMemory lists saved notes, facts, and birthdays for a CRM contact.
func ListContactMemory(ctx context.Context, contactID, query string, offset int) (any, error) {
	client, err := requireOwnerCuanClient("read contact memory")
	if err != nil {
		return nil, err
	}
	contactID = strings.TrimSpace(contactID)
	if contactID == "" {
		return nil, fmt.Errorf("contact_id is required")
	}
	if offset < 0 {
		offset = 0
	}
	q := url.Values{}
	if s := strings.TrimSpace(query); s != "" {
		q.Set("q", s)
	}
	if offset > 0 {
		q.Set("offset", fmt.Sprintf("%d", offset))
	}
	endpoint := "/api/v1/contacts/" + url.PathEscape(contactID) + "/memory"
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	resp, err := client.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list contact memory: %w", err)
	}
	return decodeAPIJSONResponse(resp, "list contact memory")
}

// DeleteContactMemory removes a saved CRM contact memory item.
func DeleteContactMemory(ctx context.Context, contactID, memoryID string) (any, error) {
	client, err := requireOwnerCuanClient("delete contact memory")
	if err != nil {
		return nil, err
	}
	contactID = strings.TrimSpace(contactID)
	memoryID = strings.TrimSpace(memoryID)
	if contactID == "" || memoryID == "" {
		return nil, fmt.Errorf("contact_id and memory_id are required")
	}
	endpoint := "/api/v1/contacts/" + url.PathEscape(contactID) + "/memory/" + url.PathEscape(memoryID)
	resp, err := client.doRequest(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("delete contact memory: %w", err)
	}
	return decodeAPIJSONResponse(resp, "delete contact memory")
}

// ListCannedResponses lists saved inbox reply templates.
func ListCannedResponses(ctx context.Context, query, category string) (any, error) {
	client, err := requireOwnerCuanClient("list canned responses")
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if s := strings.TrimSpace(query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(category); s != "" {
		q.Set("category", s)
	}
	endpoint := "/api/v1/chat/canned-responses"
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	resp, err := client.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list canned responses: %w", err)
	}
	return decodeAPIJSONResponse(resp, "list canned responses")
}

// GetProjectBranches lists git branches for a project via the Owner API.
func GetProjectBranches(ctx context.Context, projectID string) (any, error) {
	client, err := requireOwnerCuanClient("list project branches")
	if err != nil {
		return nil, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	resp, err := client.doRequest(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(projectID)+"/branches", nil)
	if err != nil {
		return nil, fmt.Errorf("get project branches: %w", err)
	}
	return decodeAPIJSONResponse(resp, "get project branches")
}

// GetProjectGitLog returns recent commits for a project via the Owner API.
func GetProjectGitLog(ctx context.Context, projectID string, limit int) (any, error) {
	client, err := requireOwnerCuanClient("read project git log")
	if err != nil {
		return nil, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	endpoint := fmt.Sprintf("/api/v1/projects/%s/git-log?limit=%d", url.PathEscape(projectID), limit)
	resp, err := client.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("get project git log: %w", err)
	}
	return decodeAPIJSONResponse(resp, "get project git log")
}

// CancelInboxRequest cancels an active inbox conversation turn.
func CancelInboxRequest(ctx context.Context, roomID, requestID string) (any, error) {
	client, err := requireOwnerCuanClient("cancel inbox requests")
	if err != nil {
		return nil, err
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	if roomID == "" || requestID == "" {
		return nil, fmt.Errorf("room_id and request_id are required")
	}
	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/requests/%s/cancel", url.PathEscape(roomID), url.PathEscape(requestID))
	resp, err := client.doRequest(ctx, http.MethodPost, endpoint, map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("cancel inbox request: %w", err)
	}
	return decodeAPIJSONResponse(resp, "cancel inbox request")
}

// RetryInboxRequest retries a failed inbox conversation turn.
func RetryInboxRequest(ctx context.Context, roomID, requestID string) (any, error) {
	client, err := requireOwnerCuanClient("retry inbox requests")
	if err != nil {
		return nil, err
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	if roomID == "" || requestID == "" {
		return nil, fmt.Errorf("room_id and request_id are required")
	}
	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/requests/%s/retry", url.PathEscape(roomID), url.PathEscape(requestID))
	resp, err := client.doRequest(ctx, http.MethodPost, endpoint, map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("retry inbox request: %w", err)
	}
	return decodeAPIJSONResponse(resp, "retry inbox request")
}

var gtdMCPToolDefinitions = []mcpToolDefinition{
	{
		Name:        "update_task",
		Description: "Update fields of an existing task (title, instructions, priority, status, summary, complete_note, dod_checklist, assigned_agent, branch_name, pr_url, pr_number, project_ids).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id":        map[string]any{"type": "string", "description": "Task ID"},
				"title":          map[string]any{"type": "string", "description": "Updated task title"},
				"instructions":   map[string]any{"type": "string", "description": "Updated task instructions"},
				"priority":       map[string]any{"type": "string", "description": "Priority: low, normal, high, urgent"},
				"status":         map[string]any{"type": "string", "description": "Status: todo, doing, review, done, blocked, cancelled, failed"},
				"summary":        map[string]any{"type": "string", "description": "Short outcome summary"},
				"complete_note":  map[string]any{"type": "string", "description": "Verification evidence / completion note"},
				"assigned_agent": map[string]any{"type": "string", "description": "Assigned agent ID or handle"},
				"branch_name":    map[string]any{"type": "string", "description": "Git branch name"},
				"pr_url":         map[string]any{"type": "string", "description": "Pull request URL"},
				"pr_number":      map[string]any{"type": "integer", "description": "Pull request number"},
				"project_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional list of project IDs to associate with this task",
				},
				"dod_checklist": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "object"},
					"description": "Updated acceptance checklist items",
				},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "cancel_task",
		Description: "Cancel an active or queued task execution and close any open task terminal session.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID to cancel"},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "retry_task",
		Description: "Queue a retry attempt for a failed, cancelled, or interrupted task.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id":    map[string]any{"type": "string", "description": "Task ID to retry"},
				"agent_name": map[string]any{"type": "string", "description": "Optional agent handle/ID to run the retry"},
				"reason":     map[string]any{"type": "string", "description": "Optional reason for retrying"},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "steer_task",
		Description: "Send a live steering instruction/prompt to a currently running task attempt.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Running task ID"},
				"prompt":  map[string]any{"type": "string", "description": "Steering instruction to send to the running attempt"},
			},
			"required": []string{"task_id", "prompt"},
		},
	},
	{
		Name:        "delete_task",
		Description: "Delete an inactive task draft or duplicate. Active tasks must be cancelled first.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID to delete"},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "get_task_diff",
		Description: "Inspect the git diff summary and working tree status of a task's workspace.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID"},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "get_task_logs",
		Description: "Read execution logs for a task attempt. Defaults to the latest attempt when attempt_id is omitted.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id":    map[string]any{"type": "string", "description": "Task ID"},
				"attempt_id": map[string]any{"type": "string", "description": "Optional attempt ID (defaults to latest_attempt)"},
				"after_id":   map[string]any{"type": "integer", "description": "Return log records after this log ID"},
				"limit":      map[string]any{"type": "integer", "description": "Maximum number of log lines (default 200, max 1000)"},
				"tail":       map[string]any{"type": "boolean", "description": "When true, return the most recent log lines (cannot be combined with after_id)"},
			},
			"required": []string{"task_id"},
		},
	},
	{
		Name:        "list_github_issues",
		Description: "List open GitHub issues (pull requests excluded) through the saved Cuan GitHub connection.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "GitHub repository as owner/repo (optional if path has an origin remote)"},
				"path": map[string]any{"type": "string", "description": "Optional local repository path to resolve origin remote"},
			},
		},
	},
	{
		Name:        "list_github_pull_requests",
		Description: "List open GitHub pull requests through the saved Cuan GitHub connection.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "GitHub repository as owner/repo (optional if path has an origin remote)"},
				"path": map[string]any{"type": "string", "description": "Optional local repository path to resolve origin remote"},
			},
		},
	},
	{
		Name:        "add_contact_memory",
		Description: "Save a durable note, fact, or birthday to a CRM contact's relationship memory.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"contact_id": map[string]any{"type": "string", "description": "CRM contact ID"},
				"kind":       map[string]any{"type": "string", "description": "Memory kind: fact (default), note, or birthday"},
				"body":       map[string]any{"type": "string", "description": "Fact, note, or birthday (MM-DD or YYYY-MM-DD)"},
			},
			"required": []string{"contact_id", "body"},
		},
	},
	{
		Name:        "search_cuan",
		Description: "Search across contacts, notes, conversations, projects, tasks, and files in Cuan.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":      map[string]any{"type": "string", "description": "Search query (2-200 characters)"},
				"offset": map[string]any{"type": "integer", "description": "Pagination offset (0-1000)"},
			},
			"required": []string{"q"},
		},
	},
	{
		Name:        "list_contact_memory",
		Description: "Read saved notes, facts, and birthdays from a CRM contact's relationship memory.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"contact_id": map[string]any{"type": "string", "description": "CRM contact ID"},
				"q":          map[string]any{"type": "string", "description": "Optional search query"},
				"offset":     map[string]any{"type": "integer", "description": "Pagination offset"},
			},
			"required": []string{"contact_id"},
		},
	},
	{
		Name:        "delete_contact_memory",
		Description: "Delete a saved note, fact, or birthday from a CRM contact's relationship memory.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"contact_id": map[string]any{"type": "string", "description": "CRM contact ID"},
				"memory_id":  map[string]any{"type": "string", "description": "Memory item ID to delete"},
			},
			"required": []string{"contact_id", "memory_id"},
		},
	},
	{
		Name:        "list_canned_responses",
		Description: "List saved inbox canned reply templates.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":        map[string]any{"type": "string", "description": "Optional search query"},
				"category": map[string]any{"type": "string", "description": "Optional category filter"},
			},
		},
	},
	{
		Name:        "get_project_branches",
		Description: "List git branches and default branch for any Cuan project via the API (works from chat without a local checkout).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project_id": map[string]any{"type": "string", "description": "Project ID"},
			},
			"required": []string{"project_id"},
		},
	},
	{
		Name:        "get_project_git_log",
		Description: "Inspect recent commits for any Cuan project via the API (works from chat without a local checkout).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project_id": map[string]any{"type": "string", "description": "Project ID"},
				"limit":      map[string]any{"type": "integer", "description": "Maximum number of commits (default 50, max 200)"},
			},
			"required": []string{"project_id"},
		},
	},
	{
		Name:        "cancel_inbox_request",
		Description: "Cancel an active or stuck inbox conversation turn.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"room_id":    map[string]any{"type": "string", "description": "Conversation room ID"},
				"request_id": map[string]any{"type": "string", "description": "Inbox request ID to cancel"},
			},
			"required": []string{"room_id", "request_id"},
		},
	},
	{
		Name:        "retry_inbox_request",
		Description: "Retry a failed inbox conversation turn.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"room_id":    map[string]any{"type": "string", "description": "Conversation room ID"},
				"request_id": map[string]any{"type": "string", "description": "Inbox request ID to retry"},
			},
			"required": []string{"room_id", "request_id"},
		},
	},
}

func isOwnerOnlyGTDTool(name string) bool {
	switch name {
	case "update_task", "cancel_task", "retry_task", "steer_task", "delete_task",
		"get_task_diff", "get_task_logs", "add_contact_memory",
		"search_cuan", "list_contact_memory", "delete_contact_memory",
		"list_canned_responses", "get_project_branches", "get_project_git_log",
		"cancel_inbox_request", "retry_inbox_request":
		return true
	default:
		return false
	}
}

func handleGTDMCPTool(ctx context.Context, name string, args map[string]any) (any, error, bool) {
	switch name {
	case "update_task":
		taskID, _ := args["task_id"].(string)
		res, err := UpdateTask(ctx, taskID, args)
		return res, err, true
	case "cancel_task":
		taskID, _ := args["task_id"].(string)
		res, err := CancelTask(ctx, taskID)
		return res, err, true
	case "retry_task":
		taskID, _ := args["task_id"].(string)
		agentName, _ := args["agent_name"].(string)
		reason, _ := args["reason"].(string)
		res, err := RetryTask(ctx, taskID, agentName, reason)
		return res, err, true
	case "steer_task":
		taskID, _ := args["task_id"].(string)
		prompt, _ := args["prompt"].(string)
		res, err := SteerTask(ctx, taskID, prompt)
		return res, err, true
	case "delete_task":
		taskID, _ := args["task_id"].(string)
		res, err := DeleteTask(ctx, taskID)
		return res, err, true
	case "get_task_diff":
		taskID, _ := args["task_id"].(string)
		res, err := GetTaskDiff(ctx, taskID)
		return res, err, true
	case "get_task_logs":
		taskID, _ := args["task_id"].(string)
		attemptID, _ := args["attempt_id"].(string)
		var afterID int64
		if v, ok := args["after_id"].(float64); ok && v > 0 {
			afterID = int64(v)
		}
		limit := 200
		if v, ok := args["limit"].(float64); ok && v > 0 {
			limit = int(v)
		}
		tail, _ := args["tail"].(bool)
		res, err := GetTaskLogs(ctx, taskID, attemptID, afterID, limit, tail)
		return res, err, true
	case "list_github_issues":
		repo, _ := args["repo"].(string)
		localPath, _ := args["path"].(string)
		res, err := ListGitHubIssuesMCP(ctx, repo, localPath)
		return res, err, true
	case "list_github_pull_requests":
		repo, _ := args["repo"].(string)
		localPath, _ := args["path"].(string)
		res, err := ListGitHubPullRequestsMCP(ctx, repo, localPath)
		return res, err, true
	case "add_contact_memory":
		contactID, _ := args["contact_id"].(string)
		kind, _ := args["kind"].(string)
		body, _ := args["body"].(string)
		res, err := AddContactMemory(ctx, contactID, kind, body)
		return res, err, true
	case "search_cuan":
		query, _ := args["q"].(string)
		offset := 0
		if v, ok := args["offset"].(float64); ok && v > 0 {
			offset = int(v)
		}
		res, err := SearchCuan(ctx, query, offset)
		return res, err, true
	case "list_contact_memory":
		contactID, _ := args["contact_id"].(string)
		query, _ := args["q"].(string)
		offset := 0
		if v, ok := args["offset"].(float64); ok && v > 0 {
			offset = int(v)
		}
		res, err := ListContactMemory(ctx, contactID, query, offset)
		return res, err, true
	case "delete_contact_memory":
		contactID, _ := args["contact_id"].(string)
		memoryID, _ := args["memory_id"].(string)
		res, err := DeleteContactMemory(ctx, contactID, memoryID)
		return res, err, true
	case "list_canned_responses":
		query, _ := args["q"].(string)
		category, _ := args["category"].(string)
		res, err := ListCannedResponses(ctx, query, category)
		return res, err, true
	case "get_project_branches":
		projectID, _ := args["project_id"].(string)
		res, err := GetProjectBranches(ctx, projectID)
		return res, err, true
	case "get_project_git_log":
		projectID, _ := args["project_id"].(string)
		limit := 50
		if v, ok := args["limit"].(float64); ok && v > 0 {
			limit = int(v)
		}
		res, err := GetProjectGitLog(ctx, projectID, limit)
		return res, err, true
	case "cancel_inbox_request":
		roomID, _ := args["room_id"].(string)
		requestID, _ := args["request_id"].(string)
		res, err := CancelInboxRequest(ctx, roomID, requestID)
		return res, err, true
	case "retry_inbox_request":
		roomID, _ := args["room_id"].(string)
		requestID, _ := args["request_id"].(string)
		res, err := RetryInboxRequest(ctx, roomID, requestID)
		return res, err, true
	default:
		return nil, nil, false
	}
}
