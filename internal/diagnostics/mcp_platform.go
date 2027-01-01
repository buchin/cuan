package diagnostics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	dbPkg "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	_ "github.com/jackc/pgx/v5/stdlib"
)

var (
	platformDB         *sql.DB
	platformDBOnce     sync.Once
	platformDBDisabled bool
)

// DisablePlatformDB prevents fallback to ambient DATABASE_URL or host .env files.
func DisablePlatformDB() {
	platformDBDisabled = true
	platformDB = nil
}

// SetPlatformDB allows injecting a database connection for tests or custom environments.
func SetPlatformDB(db *sql.DB) {
	platformDB = db
}

func getPlatformDB() *sql.DB {
	if platformDBDisabled {
		return nil
	}
	platformDBOnce.Do(func() {
		if platformDB != nil {
			return
		}
		var candidates []string
		if envURL := os.Getenv("DATABASE_URL"); envURL != "" {
			candidates = append(candidates, envURL)
		}
		for _, envPath := range []string{
			"/opt/cuan/.env",
			"/opt/cuan/current/.env",
			".env",
		} {
			if data, err := os.ReadFile(envPath); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					line = strings.TrimSpace(line)
					if strings.HasPrefix(line, "DATABASE_URL=") {
						u := strings.Trim(strings.TrimPrefix(line, "DATABASE_URL="), "\"'")
						if u != "" {
							candidates = append(candidates, u)
						}
						break
					}
				}
			}
		}
		candidates = append(candidates, "postgres://cuan:cuan@localhost:5432/cuan?sslmode=disable")

		for _, candidate := range candidates {
			conn, err := sql.Open("pgx", candidate)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = conn.PingContext(ctx)
			cancel()
			if err == nil {
				platformDB = conn
				return
			}
			conn.Close()
		}
	})
	return platformDB
}

// ProjectSummary represents a project record for MCP.
type ProjectSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	RepoURL       string `json:"repo_url"`
	DefaultBranch string `json:"default_branch"`
	LocalPath     string `json:"local_path,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// ListProjects lists projects managed by Cuan.
func ListProjects(ctx context.Context, limit int) (any, error) {
	if boundTaskSession() {
		return listTaskSessionProjects(ctx, limit)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		projects, err := client.ListProjects(ctx, limit)
		if err != nil {
			return nil, fmt.Errorf("Cuan connection unavailable; project list could not be confirmed")
		}
		return map[string]any{"projects": redactProjectsSensitiveSettings(projects), "total": len(projects)}, nil
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("Configure a Cuan connection before reading projects")
	}

	rows, err := db.QueryContext(ctx, "SELECT id, name, repo_url, default_branch, COALESCE(local_path, ''), created_at, updated_at FROM projects ORDER BY updated_at DESC LIMIT $1", limit)
	if err != nil {
		return nil, fmt.Errorf("query projects: %w", err)
	}
	defer rows.Close()

	var projects []ProjectSummary
	for rows.Next() {
		var p ProjectSummary
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&p.ID, &p.Name, &p.RepoURL, &p.DefaultBranch, &p.LocalPath, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		p.CreatedAt = createdAt.Format(time.RFC3339)
		p.UpdatedAt = updatedAt.Format(time.RFC3339)
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate projects: %w", err)
	}
	if projects == nil {
		projects = []ProjectSummary{}
	}

	return map[string]any{
		"projects": projects,
		"total":    len(projects),
	}, nil
}

// GetProject returns detailed project info by ID or Name.
func GetProject(ctx context.Context, projectID string) (any, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if boundTaskSession() {
		return getTaskSessionProject(ctx, projectID)
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		result, err := client.GetProject(ctx, projectID)
		if err != nil {
			return nil, fmt.Errorf("Cuan connection unavailable; project state could not be confirmed")
		}
		redactProjectSensitiveSettings(result)
		return result, nil
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("Configure a Cuan connection before reading a project")
	}

	var p ProjectSummary
	var createdAt, updatedAt time.Time
	err := db.QueryRowContext(ctx,
		"SELECT id, name, repo_url, default_branch, COALESCE(local_path, ''), created_at, updated_at FROM projects WHERE id = $1 OR LOWER(name) = LOWER($1) LIMIT 1",
		projectID,
	).Scan(&p.ID, &p.Name, &p.RepoURL, &p.DefaultBranch, &p.LocalPath, &createdAt, &updatedAt)
	if err == sql.ErrNoRows {
		return map[string]any{
			"error":      "project_not_found",
			"project_id": projectID,
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}

	p.CreatedAt = createdAt.Format(time.RFC3339)
	p.UpdatedAt = updatedAt.Format(time.RFC3339)

	// Fetch active tasks count
	var activeTasks int
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE project_id = $1 AND status IN ('backlog', 'doing', 'review')", p.ID).Scan(&activeTasks)

	return map[string]any{
		"project":      p,
		"active_tasks": activeTasks,
	}, nil
}

// CreateProject creates a new project in Cuan.
func CreateProject(ctx context.Context, name, description, repoURL, branch string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		result, err := client.CreateProject(ctx, name, description, repoURL, branch)
		if err == nil {
			redactProjectSensitiveSettings(result)
		}
		return result, err
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure Cuan connection or database before creating projects")
	}
	id := dbPkg.GenerateUUID()
	if branch == "" {
		branch = "main"
	}
	_, err := db.ExecContext(ctx, "INSERT INTO projects (id, name, repo_url, default_branch, created_at, updated_at) VALUES ($1, $2, $3, $4, NOW(), NOW())", id, name, repoURL, branch)
	if err != nil {
		return nil, fmt.Errorf("create project in db: %w", err)
	}
	return map[string]any{
		"id":             id,
		"name":           name,
		"repo_url":       repoURL,
		"default_branch": branch,
		"status":         "created",
	}, nil
}

// UpdateProject updates an existing project in Cuan.
func UpdateProject(ctx context.Context, id, name, description, repoURL, branch string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		result, err := client.UpdateProject(ctx, id, name, description, repoURL, branch)
		if err == nil {
			redactProjectSensitiveSettings(result)
		}
		return result, err
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure Cuan connection or database before updating projects")
	}
	_, err := db.ExecContext(ctx,
		"UPDATE projects SET name = CASE WHEN $1 <> '' THEN $1 ELSE name END, repo_url = CASE WHEN $2 <> '' THEN $2 ELSE repo_url END, default_branch = CASE WHEN $3 <> '' THEN $3 ELSE default_branch END, updated_at = NOW() WHERE id = $4 OR LOWER(name) = LOWER($4)",
		name, repoURL, branch, id)
	if err != nil {
		return nil, fmt.Errorf("update project: %w", err)
	}
	return map[string]any{"id": id, "status": "updated"}, nil
}

// DeleteProject deletes an existing project in Cuan.
func DeleteProject(ctx context.Context, id string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.DeleteProject(ctx, id)
	}
	return nil, fmt.Errorf("configure Cuan API connection before deleting projects")
}

// ListRunners returns registered task runners and heartbeat status from Cuan.
func ListRunners(ctx context.Context) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.ListRunners(ctx)
	}
	return nil, fmt.Errorf("configure Cuan API connection before listing runners")
}

// GetInstaboxStatus returns Instabox runner lifecycle status (owner-only, no secrets).
func GetInstaboxStatus(ctx context.Context) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.GetInstaboxStatus(ctx)
	}
	return nil, fmt.Errorf("configure Cuan API connection before checking Instabox status")
}

// GetProjectDeploymentConfig reads deployment configuration for a project.
func GetProjectDeploymentConfig(ctx context.Context, projectID string) (any, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if boundTaskSession() {
		// Scoped read: bound project facts including auto_deploy and
		// deploy_branch. The deploy script (potentially credential-bearing)
		// is never exposed to a bound worker.
		return getTaskSessionProject(ctx, projectID)
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.GetProjectDeploymentConfig(ctx, projectID)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure Cuan connection or database before reading project deployment config")
	}
	var id, name string
	var metadataRaw []byte
	err := db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(metadata, '{}'::jsonb) FROM projects WHERE id = $1 OR LOWER(name) = LOWER($1) LIMIT 1",
		projectID,
	).Scan(&id, &name, &metadataRaw)
	if err == sql.ErrNoRows {
		return map[string]any{"error": "project_not_found", "project_id": projectID}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get project deployment config: %w", err)
	}
	settings := project.SettingsFromMetadata(metadataRaw)
	return map[string]any{
		"project_id":    id,
		"project_name":  name,
		"auto_deploy":   settings.IsAutoDeployEnabled(),
		"deploy_branch": settings.DeployBranch,
		"deploy_script": settings.DeployScript,
	}, nil
}

// UpdateProjectDeploymentConfig updates deployment configuration for a project.
func UpdateProjectDeploymentConfig(ctx context.Context, projectID string, autoDeploy *bool, branch string, script *string) (any, error) {
	projectID = strings.TrimSpace(projectID)
	if boundTaskSession() {
		capData, err := loadTaskSessionCapability()
		if err != nil {
			return nil, taskSessionOwnerWriteError()
		}
		payload := map[string]any{}
		if projectID != "" {
			payload["project_id"] = projectID
		}
		if autoDeploy != nil {
			payload["auto_deploy"] = *autoDeploy
		}
		if strings.TrimSpace(branch) != "" {
			payload["deploy_branch"] = strings.TrimSpace(branch)
		}
		if script != nil {
			payload["deploy_script"] = *script
		}
		status, raw, reqErr := doTaskSessionCapabilityRequest(ctx, capData, http.MethodPost, "/deployment-config", payload)
		if reqErr != nil {
			return nil, fmt.Errorf("update project deployment config: %w", reqErr)
		}
		if status == http.StatusForbidden {
			return nil, fmt.Errorf("%w: %s", ErrOwnerBoundaryDenied, strings.TrimSpace(string(raw)))
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("update project deployment config failed (status %d): %s", status, strings.TrimSpace(string(raw)))
		}
		var result map[string]any
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("decode deployment config response: %w", err)
		}
		return result, nil
	}
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if projectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.UpdateProjectDeploymentConfig(ctx, projectID, autoDeploy, branch, script)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure Cuan connection or database before updating project deployment config")
	}
	var id, name string
	var metadataRaw []byte
	err := db.QueryRowContext(ctx,
		"SELECT id, name, COALESCE(metadata, '{}'::jsonb) FROM projects WHERE id = $1 OR LOWER(name) = LOWER($1) LIMIT 1",
		projectID,
	).Scan(&id, &name, &metadataRaw)
	if err == sql.ErrNoRows {
		return map[string]any{"error": "project_not_found", "project_id": projectID}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("update project deployment config: %w", err)
	}
	changes := map[string]any{}
	if autoDeploy != nil {
		changes["auto_deploy"] = *autoDeploy
	}
	if strings.TrimSpace(branch) != "" {
		changes["deploy_branch"] = strings.TrimSpace(branch)
	}
	if script != nil {
		changes["deploy_script"] = strings.TrimSpace(*script)
	}
	if len(changes) != 0 {
		patch, err := json.Marshal(changes)
		if err != nil {
			return nil, fmt.Errorf("marshal deployment settings: %w", err)
		}
		err = db.QueryRowContext(ctx, `
			UPDATE projects SET metadata = jsonb_set(
				COALESCE(metadata, '{}'::jsonb), '{cuan_settings}',
				COALESCE(NULLIF(metadata->'cuan_settings', 'null'::jsonb), '{}'::jsonb) || $1::jsonb
			) || jsonb_build_object('cuan_settings_updated_at', NOW()),
			updated_at = NOW() WHERE id = $2 RETURNING metadata
		`, string(patch), id).Scan(&metadataRaw)
		if err != nil {
			return nil, fmt.Errorf("update project metadata: %w", err)
		}
	}
	settings := project.SettingsFromMetadata(metadataRaw)
	return map[string]any{
		"message":       "Deployment configuration updated successfully",
		"project_id":    id,
		"project_name":  name,
		"auto_deploy":   settings.IsAutoDeployEnabled(),
		"deploy_branch": settings.DeployBranch,
		"deploy_script": settings.DeployScript,
	}, nil
}

