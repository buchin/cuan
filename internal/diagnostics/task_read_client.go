package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Bound-task scoped reads: the capability grant is the credential and the
// server forces scope to the bound task's own project(s). These replace the
// previous hard rejection of list_tasks/get_task/list_projects/get_project
// for bound sessions, which made inventory-style scopes uncompletable:
// workers reported blocked, were retried, and blocked on the same read.

func doTaskSessionReadRequest(ctx context.Context, subPath string) (any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodGet, subPath, nil)
	if err != nil {
		return nil, fmt.Errorf("read bound project context: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("read bound project context failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("unmarshal bound project context: %w", err)
	}
	return result, nil
}

func listTaskSessionTasks(ctx context.Context, opts ListTasksOptions) (any, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	q.Set("offset", fmt.Sprintf("%d", offset))
	if strings.TrimSpace(opts.Status) != "" {
		q.Set("status", strings.TrimSpace(opts.Status))
	}
	if strings.TrimSpace(opts.ProjectID) != "" {
		q.Set("project_id", strings.TrimSpace(opts.ProjectID))
	}
	return doTaskSessionReadRequest(ctx, "/reads/tasks?"+q.Encode())
}

func getTaskSessionTask(ctx context.Context, taskID string) (any, error) {
	return doTaskSessionReadRequest(ctx, "/reads/tasks/"+url.PathEscape(strings.TrimSpace(taskID)))
}

func listTaskSessionProjects(ctx context.Context, limit int) (any, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return doTaskSessionReadRequest(ctx, fmt.Sprintf("/reads/projects?limit=%d", limit))
}

func getTaskSessionProject(ctx context.Context, projectID string) (any, error) {
	return doTaskSessionReadRequest(ctx, "/reads/projects/"+url.PathEscape(strings.TrimSpace(projectID)))
}
