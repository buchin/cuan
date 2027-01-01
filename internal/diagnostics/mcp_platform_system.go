package diagnostics

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/mcp"
)


// ContactSummary represents a CRM contact.
type ContactSummary struct {
	ID          string   `json:"id"`
	Product     string   `json:"product"`
	GuestUUID   string   `json:"guest_uuid"`
	SessionUUID string   `json:"session_uuid"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	Tags        []string `json:"tags,omitempty"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// ListContacts reads the configured installation, never an ambient host database.
func ListContacts(ctx context.Context, query, product string, limit int) (any, error) {
	return ownerContactList(ctx, query, product, limit)
}

// GetContact resolves a contact or conversation identity through the Owner API.
func GetContact(ctx context.Context, contactID string) (any, error) {
	return ownerContactDetail(ctx, contactID)
}

// ListScheduledJobs returns scheduled background jobs and recurring automations.
func ListScheduledJobs(ctx context.Context) (any, error) {
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to inspect actual scheduler state")
	}
	jobs, err := client.ScheduledJobs(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"jobs": jobs, "total": len(jobs)}, nil
}

// GetSystemSettings reports connected platform settings separately from the MCP runtime database.
func GetSystemSettings(ctx context.Context) (any, error) {
	version := os.Getenv("CUAN_APP_VERSION")
	if version == "" {
		version = "0.1.0"
	}
	env := os.Getenv("CUAN_ENV")
	if env == "" {
		env = "development"
	}
	baseDomain := os.Getenv("BASE_DOMAIN")
	if baseDomain == "" {
		baseDomain = "localhost"
	}
	appMode := os.Getenv("APP_MODE")
	if appMode == "" {
		appMode = "marketing"
	}
	platformSource := "mcp_runtime"
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		remote, err := client.GetSystemMode(ctx)
		if err != nil {
			return nil, fmt.Errorf("read connected Cuan platform settings: %w", err)
		}
		version = remote.Version
		env = remote.Environment
		baseDomain = remote.BaseDomain
		appMode = remote.AppMode
		platformSource = "connected_cuan_api"
	}

	db := getPlatformDB()
	dbConnected := false
	var counts map[string]any

	if db != nil {
		if err := db.PingContext(ctx); err == nil {
			dbConnected = true
			var agentCount, projectCount, taskCount int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agents").Scan(&agentCount); err == nil {
				if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM projects").Scan(&projectCount); err == nil {
					if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks").Scan(&taskCount); err == nil {
						counts = map[string]any{"projects": projectCount, "tasks": taskCount, "agents": agentCount}
					}
				}
			}
		}
	}

	dbInfo := map[string]any{
		"connected": dbConnected,
		"engine":    "PostgreSQL",
		"source":    "mcp_runtime_database",
	}
	if platformDBDisabled {
		dbInfo["status"] = "disabled_in_mcp_sandbox"
		dbInfo["note"] = "Direct DB access is intentionally disabled in this MCP sandbox; this does NOT mean the live Cuan API database is disconnected. Check /readyz for live API database health."
	}

	platformInfo := map[string]any{
		"name":        "Cuan Server",
		"version":     version,
		"app_mode":    appMode,
		"environment": env,
		"base_domain": baseDomain,
		"source":      platformSource,
		"license":     "Apache-2.0",
		"repository":  "https://github.com/buchin/cuan",
	}
	if appMode == "marketing" {
		platformInfo["app_mode_note"] = "Normal hosted/public app mode (landing + authenticated app routes enabled); not a defect."
	}

	result := map[string]any{
		"platform": platformInfo,
		"database": dbInfo,
	}
	if counts != nil {
		result["counts"] = counts
	}
	return result, nil
}

// GetSecretsStatus returns boolean-only readiness flags for critical server secrets
// from the connected Cuan API. It never exposes secret values, lengths, or hashes.
func GetSecretsStatus(ctx context.Context) (any, error) {
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Cuan API connection is required to inspect live secrets status")
	}
	status, err := client.GetSecretsStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("read connected Cuan secrets status: %w", err)
	}
	return map[string]any{
		"source":                  "connected_cuan_api",
		"auth_secret_strong":      status.AuthSecretStrong,
		"runner_token_configured": status.RunnerTokenConfigured,
		"runner_token_strong":     status.RunnerTokenStrong,
		"runner_token_distinct":   status.RunnerTokenDistinct,
		"dojo_webhook_configured": status.DojoWebhookConfigured,
		"dojo_webhook_note":       "Optional integration for sponsorship webhooks; not required for Cuan OSS or beta releases (fails closed when unset).",
		"production_ready":        status.ProductionReady,
	}, nil
}

// InspectDatabaseQuery executes a bounded, strictly read-only SQL query against the platform PostgreSQL database.
func InspectDatabaseQuery(ctx context.Context, query string, limit int) (any, error) {
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("database connection unavailable")
	}

	clean := strings.TrimSpace(query)
	if clean == "" {
		return nil, fmt.Errorf("empty query")
	}

	// Safety checks: Reject any statements that aren't SELECT, EXPLAIN, WITH (CTE select), or SHOW
	upper := strings.ToUpper(clean)
	for strings.HasPrefix(upper, "--") || strings.HasPrefix(upper, "/*") {
		if strings.HasPrefix(upper, "--") {
			if idx := strings.Index(upper, "\n"); idx != -1 {
				upper = strings.TrimSpace(upper[idx+1:])
				clean = strings.TrimSpace(clean[idx+1:])
			} else {
				return nil, fmt.Errorf("invalid comment-only query")
			}
		} else if strings.HasPrefix(upper, "/*") {
			if idx := strings.Index(upper, "*/"); idx != -1 {
				upper = strings.TrimSpace(upper[idx+2:])
				clean = strings.TrimSpace(clean[idx+2:])
			} else {
				return nil, fmt.Errorf("unclosed comment in query")
			}
		}
	}

	if !strings.HasPrefix(upper, "SELECT") &&
		!strings.HasPrefix(upper, "EXPLAIN") &&
		!strings.HasPrefix(upper, "WITH") &&
		!strings.HasPrefix(upper, "SHOW") {
		return nil, fmt.Errorf("only read-only queries (SELECT, EXPLAIN, WITH, SHOW) are permitted")
	}

	forbidden := []string{
		"INSERT ", "UPDATE ", "DELETE ", "DROP ", "ALTER ", "TRUNCATE ", "GRANT ",
		"REVOKE ", "CREATE ", "REPLACE ", "EXEC ", "EXECUTE ", "CALL ", "COPY ",
		"VACUUM ", "REINDEX ", "LOCK ", "DISCARD ", "DO ",
	}
	for _, word := range forbidden {
		if strings.Contains(upper, word) {
			return nil, fmt.Errorf("query contains forbidden mutating keyword: %s", strings.TrimSpace(word))
		}
	}

	semiIdx := strings.Index(clean, ";")
	if semiIdx != -1 && strings.TrimSpace(clean[semiIdx+1:]) != "" {
		return nil, fmt.Errorf("multiple SQL statements are not permitted")
	}
	clean = strings.TrimSuffix(clean, ";")

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	execQuery := clean
	if strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "WITH") {
		if !strings.Contains(upper, "LIMIT ") {
			execQuery = fmt.Sprintf("SELECT * FROM (%s) AS _cuan_ro_q LIMIT %d", clean, limit)
		}
	}

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := db.BeginTx(queryCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("failed to start read-only transaction: %w", err)
	}
	defer tx.Rollback()

	_, _ = tx.ExecContext(queryCtx, "SET LOCAL statement_timeout = '5000'")

	start := time.Now()
	rows, err := tx.QueryContext(queryCtx, execQuery)
	if err != nil {
		return nil, fmt.Errorf("query execution failed: %w", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("failed to get columns: %w", err)
	}

	isMasked := make([]bool, len(cols))
	for i, col := range cols {
		colLower := strings.ToLower(col)
		if strings.Contains(colLower, "password") ||
			strings.Contains(colLower, "secret") ||
			strings.Contains(colLower, "token") ||
			strings.Contains(colLower, "private_key") ||
			strings.Contains(colLower, "access_key") {
			isMasked[i] = true
		}
	}

	var resultRows []map[string]any
	for rows.Next() {
		if len(resultRows) >= limit {
			break
		}
		columnPointers := make([]any, len(cols))
		columnValues := make([]any, len(cols))
		for i := range columnValues {
			columnPointers[i] = &columnValues[i]
		}

		if err := rows.Scan(columnPointers...); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		rowMap := make(map[string]any, len(cols))
		for i, col := range cols {
			if isMasked[i] {
				rowMap[col] = "[REDACTED_SECRET]"
				continue
			}
			val := columnValues[i]
			if b, ok := val.([]byte); ok {
				rowMap[col] = string(b)
			} else {
				rowMap[col] = val
			}
		}
		resultRows = append(resultRows, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate query rows: %w", err)
	}

	duration := time.Since(start)

	return map[string]any{
		"columns":        cols,
		"rows":           resultRows,
		"row_count":      len(resultRows),
		"execution_time": fmt.Sprintf("%.2fms", float64(duration.Microseconds())/1000.0),
		"limit_applied":  limit,
	}, nil
}

// InspectDatabaseSchema returns tables in the public schema or detailed column information for a table.
func InspectDatabaseSchema(ctx context.Context, tableName string) (any, error) {
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("database connection unavailable")
	}

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tableName = strings.TrimSpace(tableName)
	if tableName == "" {
		rows, err := db.QueryContext(queryCtx, `
			SELECT table_name,
			       COALESCE((SELECT n_live_tup FROM pg_stat_user_tables WHERE relname = table_name), 0) AS estimated_rows
			FROM information_schema.tables
			WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
			ORDER BY table_name;
		`)
		if err != nil {
			return nil, fmt.Errorf("failed to list tables: %w", err)
		}
		defer rows.Close()

		type TableInfo struct {
			Name          string `json:"table_name"`
			EstimatedRows int64  `json:"estimated_rows"`
		}
		var tables []TableInfo
		for rows.Next() {
			var t TableInfo
			if err := rows.Scan(&t.Name, &t.EstimatedRows); err == nil {
				tables = append(tables, t)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate tables: %w", err)
		}
		return map[string]any{
			"schema":       "public",
			"tables_count": len(tables),
			"tables":       tables,
		}, nil
	}

	rows, err := db.QueryContext(queryCtx, `
		SELECT column_name, data_type, is_nullable, column_default
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = $1
		ORDER BY ordinal_position;
	`, tableName)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect table columns: %w", err)
	}
	defer rows.Close()

	type ColumnInfo struct {
		Name       string  `json:"column_name"`
		DataType   string  `json:"data_type"`
		IsNullable string  `json:"is_nullable"`
		Default    *string `json:"default,omitempty"`
	}
	var columns []ColumnInfo
	for rows.Next() {
		var c ColumnInfo
		if err := rows.Scan(&c.Name, &c.DataType, &c.IsNullable, &c.Default); err == nil {
			columns = append(columns, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate table columns: %w", err)
	}

	if len(columns) == 0 {
		return nil, fmt.Errorf("table %q not found in public schema", tableName)
	}

	return map[string]any{
		"table_name":   tableName,
		"column_count": len(columns),
		"columns":      columns,
	}, nil
}

// InspectAppLogs retrieves recent application logs via the authenticated Cuan API
// when configured, falling back to local journalctl or agent_logs table.
func InspectAppLogs(ctx context.Context, lines int, filter string, service ...string) (any, error) {
	if lines <= 0 || lines > 200 {
		lines = 50
	}
	filter = strings.TrimSpace(filter)
	svc := "all"
	if len(service) > 0 && strings.TrimSpace(service[0]) != "" {
		svc = strings.TrimSpace(service[0])
	}

	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		if res, err := client.GetSystemLogs(ctx, lines, svc, filter); err == nil {
			return res, nil
		}
	}

	queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmdArgs := []string{"-u", "cuan", "-u", "cuan-chat@*.service", "-u", "cuan-runner", "-n", fmt.Sprintf("%d", lines), "--no-pager"}
	if svc == "cuan" || svc == "cuan-runner" {
		cmdArgs = []string{"-u", svc, "-n", fmt.Sprintf("%d", lines), "--no-pager"}
	}
	if filter != "" {
		cmdArgs = append(cmdArgs, "-g", filter)
	}
	cmd := exec.CommandContext(queryCtx, "journalctl", cmdArgs...)
	out, err := cmd.CombinedOutput()
	if err == nil && len(out) > 0 {
		rawLines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return map[string]any{
			"source":     "journalctl",
			"line_count": len(rawLines),
			"lines":      rawLines,
		}, nil
	}

	db := getPlatformDB()
	if db != nil {
		var query string
		var args []any
		if filter != "" {
			query = `SELECT id, stream, line, logged_at 
			         FROM agent_logs 
			         WHERE line ILIKE $1 
			         ORDER BY id DESC LIMIT $2`
			args = []any{"%" + filter + "%", lines}
		} else {
			query = `SELECT id, stream, line, logged_at 
			         FROM agent_logs 
			         ORDER BY id DESC LIMIT $1`
			args = []any{lines}
		}
		rows, qErr := db.QueryContext(queryCtx, query, args...)
		if qErr == nil {
			defer rows.Close()
			type LogEntry struct {
				ID       int64      `json:"id"`
				Stream   string     `json:"stream"`
				Line     string     `json:"line"`
				LoggedAt *time.Time `json:"logged_at,omitempty"`
			}
			var entries []LogEntry
			for rows.Next() {
				var e LogEntry
				if err := rows.Scan(&e.ID, &e.Stream, &e.Line, &e.LoggedAt); err == nil {
					entries = append(entries, e)
				}
			}
			if err := rows.Err(); err != nil {
				return nil, fmt.Errorf("iterate app logs: %w", err)
			}
			return map[string]any{
				"source":      "agent_logs",
				"entry_count": len(entries),
				"entries":     entries,
			}, nil
		}
	}

	return map[string]any{
		"source":  "none",
		"message": "No recent logs found via journalctl or agent_logs",
	}, nil
}

// ListApps lists external third-party applications in Cuan.
func ListApps(ctx context.Context) (any, error) {
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.ListApps(ctx)
	}
	reg := mcp.GetDefaultRegistry()
	apps := reg.ListApps()
	return map[string]any{
		"status": "success",
		"apps":   apps,
		"total":  len(apps),
	}, nil
}

// ListSkills lists modular intelligence skills in Cuan.
func ListSkills(ctx context.Context) (any, error) {
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.ListSkills(ctx)
	}
	reg := mcp.GetDefaultRegistry()
	skills := reg.ListSkills()
	return map[string]any{
		"status": "success",
		"skills": skills,
		"total":  len(skills),
	}, nil
}

// ToggleAgentSkill activates or deactivates a skill for an agent.
func ToggleAgentSkill(ctx context.Context, agentID, skillID string, enabled bool) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}

	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.ToggleAgentSkill(ctx, agentID, skillID, enabled)
	}
	reg := mcp.GetDefaultRegistry()
	if err := reg.ToggleAgentSkill(agentID, skillID, enabled); err != nil {
		return nil, err
	}
	statusStr := "enabled"
	if !enabled {
		statusStr = "disabled"
	}
	return map[string]any{
		"status":   "success",
		"agent_id": agentID,
		"skill_id": skillID,
		"enabled":  enabled,
		"message":  fmt.Sprintf("Skill %s successfully %s for agent %s", skillID, statusStr, agentID),
	}, nil
}

// CreateContact creates a new CRM contact in Cuan.
func CreateContact(ctx context.Context, name, email, phone, role, company, notes string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to create CRM contacts")
	}
	return client.CreateContact(ctx, name, email, phone, role, company, notes)
}

// UpdateContact updates an existing CRM contact in Cuan.
func UpdateContact(ctx context.Context, id, name, email, phone, role, company, notes string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("contact_id is required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to update CRM contacts")
	}
	return client.UpdateContact(ctx, id, name, email, phone, role, company, notes)
}

// ListTeamMembers lists team members and agent personas in Cuan.
func ListTeamMembers(ctx context.Context) (any, error) {
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		members, err := client.ListTeamMembers(ctx)
		if err == nil {
			return map[string]any{"members": members, "total": len(members)}, nil
		}
	}
	db := getPlatformDB()
	if db != nil {
		rows, err := db.QueryContext(ctx, "SELECT id, name, handle, role, status FROM agents ORDER BY name ASC")
		if err == nil {
			defer rows.Close()
			var agents []map[string]any
			for rows.Next() {
				var id, name, handle, role, status string
				if scanErr := rows.Scan(&id, &name, &handle, &role, &status); scanErr == nil {
					agents = append(agents, map[string]any{
						"id":     id,
						"name":   name,
						"handle": handle,
						"role":   role,
						"status": status,
					})
				}
			}
			if err := rows.Err(); err != nil {
				return nil, fmt.Errorf("iterate team members: %w", err)
			}
			return map[string]any{"members": agents, "total": len(agents)}, nil
		}
	}
	return map[string]any{"members": []any{}, "total": 0}, nil
}

// VerifyProviderAccount probes and verifies an AI provider account.
func VerifyProviderAccount(ctx context.Context, accountID string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, fmt.Errorf("account_id is required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to verify AI provider accounts")
	}
	return client.VerifyProviderAccount(ctx, accountID)
}

// UpdateProviderAccount updates an AI provider account's label, models, or fallback policies.
func UpdateProviderAccount(ctx context.Context, accountID, label, modelID, fallbackModelID string, allowFallback, allowFailover *bool) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, fmt.Errorf("account_id is required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to update AI provider accounts")
	}
	return client.UpdateProviderAccount(ctx, accountID, label, modelID, fallbackModelID, allowFallback, allowFailover)
}

// GetBrandMemory retrieves brand guidelines and taste memory in Cuan.
func GetBrandMemory(ctx context.Context) (any, error) {
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.GetBrandMemory(ctx)
	}
	db := getPlatformDB()
	if db != nil {
		var content string
		err := db.QueryRowContext(ctx, "SELECT content FROM system_settings WHERE key = 'brand_taste' LIMIT 1").Scan(&content)
		if err == nil {
			return map[string]any{"content": content}, nil
		}
	}
	return map[string]any{"content": ""}, nil
}

// ManageBrandMemory adds, updates, or deletes an entry in Cuan Agent Memory.
func ManageBrandMemory(ctx context.Context, action, id, category, topic, guidelines string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	normAction := strings.ToLower(strings.TrimSpace(action))
	if normAction == "" {
		normAction = "add"
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.ManageBrandMemory(ctx, normAction, id, category, topic, guidelines)
	}
	if normAction != "add" {
		return nil, fmt.Errorf("Connect Cuan to %s Agent Memory items", normAction)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("Connect Cuan or configure database to update Agent Memory")
	}
	_, err := db.ExecContext(ctx, "INSERT INTO system_settings (key, content, updated_at) VALUES ('brand_taste', $1, NOW()) ON CONFLICT (key) DO UPDATE SET content = $1, updated_at = NOW()", guidelines)
	if err != nil {
		return nil, fmt.Errorf("update Agent Memory: %w", err)
	}
	return map[string]any{"status": "updated", "content": guidelines}, nil
}

// UpdateBrandMemory appends a brand or technical guideline entry to Cuan Agent Memory.
func UpdateBrandMemory(ctx context.Context, guidelines string, opts ...string) (any, error) {
	category := ""
	topic := ""
	if len(opts) > 0 {
		category = opts[0]
	}
	if len(opts) > 1 {
		topic = opts[1]
	}
	return ManageBrandMemory(ctx, "add", "", category, topic, guidelines)
}

// RunTask dispatches an execution attempt for a task in Cuan.
func RunTask(ctx context.Context, taskID, agentID, revision string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("Connect Cuan to run tasks")
	}
	return client.RunTask(ctx, taskID, agentID, revision)
}
