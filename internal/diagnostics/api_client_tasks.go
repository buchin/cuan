package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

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
	return c.CreateTaskWithRoomAndCategory(ctx, projectID, title, instructions, priority, roomID, "", checklist)
}

// CreateTaskWithRoomAndCategory delegates task creation with an optional explicit execution_category.
func (c *CuanClient) CreateTaskWithRoomAndCategory(ctx context.Context, projectID, title, instructions, priority, roomID, executionCategory string, checklist []string) (map[string]any, error) {
	items := make([]map[string]any, 0, len(checklist))
	for _, text := range checklist {
		items = append(items, map[string]any{"text": text, "completed": false})
	}
	payload := map[string]any{"project_id": projectID, "title": title, "instructions": instructions, "priority": priority, "dod_checklist": items}
	if strings.TrimSpace(roomID) != "" {
		payload["source_room_id"] = strings.TrimSpace(roomID)
	}
	if cat := task.NormalizeExecutionCategory(executionCategory); cat != "" {
		payload["execution_category"] = cat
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
