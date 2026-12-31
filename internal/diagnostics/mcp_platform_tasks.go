package diagnostics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// TaskSummary represents a task record for MCP.
type TaskSummary struct {
	ID           string   `json:"id"`
	ProjectID    string   `json:"project_id"`
	SourceRoomID string   `json:"source_room_id,omitempty"`
	Title        string   `json:"title"`
	Instructions string   `json:"instructions"`
	Status       string   `json:"status"`
	Priority     string   `json:"priority"`
	Summary      string   `json:"summary,omitempty"`
	CompleteNote string   `json:"complete_note,omitempty"`
	DoDChecklist []string `json:"dod_checklist,omitempty"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

// ListTasksOptions configures filtering, pagination, and verbosity for ListTasksWithOptions.
type ListTasksOptions struct {
	ProjectID string
	Status    string
	Limit     int
	Offset    int
	Full      bool
}

// GetTaskOptions configures verbosity for GetTaskWithOptions.
type GetTaskOptions struct {
	Full bool
}

// ListTasks lists tasks with optional project and status filters using compact defaults.
func ListTasks(ctx context.Context, projectID, status string, limit int) (any, error) {
	return ListTasksWithOptions(ctx, ListTasksOptions{
		ProjectID: projectID,
		Status:    status,
		Limit:     limit,
	})
}

// ListTasksWithOptions lists tasks with optional project, status, pagination, and full-payload options.
func ListTasksWithOptions(ctx context.Context, opts ListTasksOptions) (any, error) {
	if boundTaskSession() {
		// Scoped capability read: only the bound task's own project(s),
		// compact previews, enforced server-side. Owner-wide listing and
		// host-database access stay denied.
		return listTaskSessionTasks(ctx, opts)
	}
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
	// A configured Owner endpoint is authoritative. Do not replace a remote
	// failure with local database contents or a fabricated empty task board.
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		page, err := client.ListTasksPage(ctx, opts.ProjectID, opts.Status, limit, offset)
		if err != nil {
			return nil, fmt.Errorf("Cuan connection unavailable; task list could not be confirmed")
		}
		tasks := page.Tasks
		for i, item := range tasks {
			redactTaskDiagnostic(item)
			if !opts.Full {
				tasks[i] = compactTaskListItem(item)
			}
		}
		res := map[string]any{
			"tasks":       tasks,
			"total":       len(tasks),
			"total_count": page.TotalCount,
			"limit":       limit,
			"offset":      offset,
			"has_more":    page.HasMore,
			"compact":     !opts.Full,
		}
		if page.NextOffset != nil {
			res["next_offset"] = *page.NextOffset
		}
		return res, nil
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("Configure a Cuan connection before reading tasks")
	}

	whereClause := " WHERE 1=1"
	args := []any{}
	argIdx := 1

	if opts.ProjectID != "" {
		whereClause += fmt.Sprintf(" AND (project_id = $%d OR project_id IN (SELECT id FROM projects WHERE LOWER(name) = LOWER($%d)))", argIdx, argIdx)
		args = append(args, opts.ProjectID)
		argIdx++
	}
	if opts.Status != "" {
		whereClause += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, opts.Status)
		argIdx++
	}

	var totalCount int
	countQuery := "SELECT COUNT(*) FROM tasks" + whereClause
	if err := db.QueryRowContext(ctx, countQuery, args...).Scan(&totalCount); err != nil {
		return nil, fmt.Errorf("count tasks: %w", err)
	}

	// source_room_id is a uuid column. COALESCE against a text literal makes
	// Postgres parse '' as a uuid and fails with 22P02, which broke list_tasks
	// and get_task outright for every Cuan CLI and MCP read. Cast the column
	// first so the fallback stays text.
	query := "SELECT id, project_id, COALESCE(source_room_id::text, ''), title, instructions, status, priority, summary, complete_note, dod_checklist, created_at, updated_at FROM tasks" + whereClause
	query += fmt.Sprintf(" ORDER BY updated_at DESC LIMIT $%d OFFSET $%d", argIdx, argIdx+1)
	queryArgs := append(append([]any{}, args...), limit, offset)

	rows, err := db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}
	defer rows.Close()

	var fullTasks []TaskSummary
	for rows.Next() {
		var t TaskSummary
		var dodRaw []byte
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.SourceRoomID, &t.Title, &t.Instructions, &t.Status, &t.Priority, &t.Summary, &t.CompleteNote, &dodRaw, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		if len(dodRaw) > 0 {
			var rawList []any
			if json.Unmarshal(dodRaw, &rawList) == nil {
				for _, item := range rawList {
					if str, ok := item.(string); ok {
						t.DoDChecklist = append(t.DoDChecklist, str)
					} else if m, ok := item.(map[string]any); ok {
						if text, ok := m["text"].(string); ok {
							t.DoDChecklist = append(t.DoDChecklist, text)
						}
					}
				}
			}
		}
		t.CreatedAt = createdAt.Format(time.RFC3339)
		redactTaskSummary(&t)
		t.UpdatedAt = updatedAt.Format(time.RFC3339)
		fullTasks = append(fullTasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tasks: %w", err)
	}
	if fullTasks == nil {
		fullTasks = []TaskSummary{}
	}
	if limit > 0 && len(fullTasks) > limit {
		fullTasks = fullTasks[:limit]
	}

	hasMore := offset+len(fullTasks) < totalCount
	res := map[string]any{
		"total":       len(fullTasks),
		"total_count": totalCount,
		"limit":       limit,
		"offset":      offset,
		"has_more":    hasMore,
		"compact":     !opts.Full,
	}
	if hasMore {
		res["next_offset"] = offset + len(fullTasks)
	}
	if opts.Full {
		res["tasks"] = fullTasks
	} else {
		compactTasks := make([]map[string]any, 0, len(fullTasks))
		for _, t := range fullTasks {
			compactTasks = append(compactTasks, compactTaskSummaryItem(t))
		}
		res["tasks"] = compactTasks
	}

	return res, nil
}

// GetTask returns details of a single task using compact defaults.
func GetTask(ctx context.Context, taskID string) (any, error) {
	return GetTaskWithOptions(ctx, taskID, GetTaskOptions{})
}

// GetTaskWithOptions returns details of a single task, compacted by default or full when opts.Full is true.
func GetTaskWithOptions(ctx context.Context, taskID string, opts GetTaskOptions) (any, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	if boundTaskSession() {
		capData, err := loadTaskSessionCapability()
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(capData.TaskID) == taskID {
			return callTaskSessionTool("get_current_task", nil)
		}
		// Same-project tasks only (server-enforced): previous phases and
		// duplicate checks are legitimate bound-worker context.
		return getTaskSessionTask(ctx, taskID)
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		result, err := client.GetTask(ctx, taskID)
		if err != nil {
			return nil, fmt.Errorf("Cuan connection unavailable; task state could not be confirmed")
		}
		redactTaskDiagnostic(result)
		if !opts.Full {
			return compactTaskDetail(result), nil
		}
		return result, nil
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("Configure a Cuan connection before reading a task")
	}

	var t TaskSummary
	var dodRaw []byte
	var createdAt, updatedAt time.Time
	err := db.QueryRowContext(ctx,
		"SELECT id, project_id, COALESCE(source_room_id::text, ''), title, instructions, status, priority, summary, complete_note, dod_checklist, created_at, updated_at FROM tasks WHERE id = $1 LIMIT 1",
		taskID,
	).Scan(&t.ID, &t.ProjectID, &t.SourceRoomID, &t.Title, &t.Instructions, &t.Status, &t.Priority, &t.Summary, &t.CompleteNote, &dodRaw, &createdAt, &updatedAt)
	if err == sql.ErrNoRows {
		return map[string]any{
			"error":   "task_not_found",
			"task_id": taskID,
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}

	if len(dodRaw) > 0 {
		var rawList []any
		if json.Unmarshal(dodRaw, &rawList) == nil {
			for _, item := range rawList {
				if str, ok := item.(string); ok {
					t.DoDChecklist = append(t.DoDChecklist, str)
				} else if m, ok := item.(map[string]any); ok {
					if text, ok := m["text"].(string); ok {
						t.DoDChecklist = append(t.DoDChecklist, text)
					}
				}
			}
		}
	}
	t.CreatedAt = createdAt.Format(time.RFC3339)
	redactTaskSummary(&t)
	t.UpdatedAt = updatedAt.Format(time.RFC3339)

	// Fetch attempts summary
	rows, _ := db.QueryContext(ctx, "SELECT id, runner_id, agent_name, status, exit_code, peak_rss_bytes, started_at, finished_at, error_message FROM task_attempts WHERE task_id = $1 ORDER BY created_at DESC LIMIT 5", taskID)
	var attempts []map[string]any
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var attID, runnerID, agentName, attStatus string
			var exitCode *int
			var peakRSS int64
			var startedAt, finishedAt *time.Time
			var errMsg *string
			if err := rows.Scan(&attID, &runnerID, &agentName, &attStatus, &exitCode, &peakRSS, &startedAt, &finishedAt, &errMsg); err == nil {
				attMap := map[string]any{
					"id":             attID,
					"runner_id":      runnerID,
					"agent_name":     agentName,
					"status":         attStatus,
					"peak_rss_bytes": peakRSS,
				}
				if exitCode != nil {
					attMap["exit_code"] = *exitCode
				}
				if errMsg != nil {
					attMap["error_message"] = *errMsg
				}
				attempts = append(attempts, attMap)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate task attempts: %w", err)
		}
	}

	res := map[string]any{
		"task":     t,
		"attempts": attempts,
	}
	if !opts.Full {
		return compactTaskDetail(res), nil
	}
	return res, nil
}

const (
	compactListSummaryMaxChars   = 240
	compactDetailInstructionsMax = 600
	compactDetailSummaryMax      = 500
	compactDetailCompleteNoteMax = 800
	compactDetailProgressMax     = 500
	compactDetailDiffTestMax     = 500
	compactDetailDoDEvidenceMax  = 200
	compactDetailAttemptErrMax   = 300
	compactDetailActivityMsgMax  = 200
	compactDetailMaxAttempts     = 3
	compactDetailMaxActivities   = 5
)

func truncateDiagnosticText(s string, maxChars int) (string, bool) {
	if maxChars <= 0 || s == "" {
		return s, false
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s, false
	}
	if maxChars < 80 {
		return string(runes[:maxChars]) + "...", true
	}
	const marker = "\n... (truncated) ...\n"
	headLen := (maxChars - len([]rune(marker))) / 2
	tailLen := maxChars - len([]rune(marker)) - headLen
	if headLen < 1 || tailLen < 1 {
		return string(runes[:maxChars]) + "...", true
	}
	return string(runes[:headLen]) + marker + string(runes[len(runes)-tailLen:]), true
}

func compactTaskAttempt(raw map[string]any) (map[string]any, bool) {
	if raw == nil {
		return nil, false
	}
	out := map[string]any{}
	for _, key := range []string{"id", "status", "attempt_number", "runner_id", "agent_name", "exit_code", "started_at", "finished_at"} {
		if val, ok := raw[key]; ok && val != nil && val != "" {
			out[key] = val
		}
	}
	truncated := false
	if errMsg, ok := raw["error_message"].(string); ok && errMsg != "" {
		trimmed, didTrunc := truncateDiagnosticText(errMsg, compactDetailAttemptErrMax)
		out["error_message"] = trimmed
		truncated = didTrunc
	}
	return out, truncated
}

func compactTaskListItem(item map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"id", "project_id", "project_name", "source_room_id", "title", "status", "priority", "execution_category", "assigned_agent", "review_state", "created_at", "updated_at"} {
		if val, ok := item[key]; ok && val != nil && val != "" {
			out[key] = val
		}
	}
	if summary, ok := item["summary"].(string); ok && summary != "" {
		out["summary"], _ = truncateDiagnosticText(summary, compactListSummaryMaxChars)
	}
	if la, ok := item["latest_attempt"].(map[string]any); ok && la != nil {
		compactedLA, _ := compactTaskAttempt(la)
		out["latest_attempt"] = compactedLA
	}
	return out
}

func compactTaskSummaryItem(t TaskSummary) map[string]any {
	out := map[string]any{
		"id":         t.ID,
		"project_id": t.ProjectID,
		"title":      t.Title,
		"status":     t.Status,
		"priority":   t.Priority,
		"created_at": t.CreatedAt,
		"updated_at": t.UpdatedAt,
	}
	if t.SourceRoomID != "" {
		out["source_room_id"] = t.SourceRoomID
	}
	if t.Summary != "" {
		out["summary"], _ = truncateDiagnosticText(t.Summary, compactListSummaryMaxChars)
	}
	return out
}

func compactTaskDetail(result map[string]any) map[string]any {
	if result == nil {
		return nil
	}
	if _, hasErr := result["error"]; hasErr {
		return result
	}

	// Normalize DB fallback shape {"task": TaskSummary|map, "attempts": ...}
	src := result
	if nestedTask, ok := result["task"]; ok && nestedTask != nil {
		flat := map[string]any{}
		switch t := nestedTask.(type) {
		case TaskSummary:
			flat["id"] = t.ID
			flat["project_id"] = t.ProjectID
			flat["source_room_id"] = t.SourceRoomID
			flat["title"] = t.Title
			flat["instructions"] = t.Instructions
			flat["status"] = t.Status
			flat["priority"] = t.Priority
			flat["summary"] = t.Summary
			flat["complete_note"] = t.CompleteNote
			flat["dod_checklist"] = t.DoDChecklist
			flat["created_at"] = t.CreatedAt
			flat["updated_at"] = t.UpdatedAt
		case map[string]any:
			for k, v := range t {
				flat[k] = v
			}
		}
		if attempts, ok := result["attempts"]; ok {
			flat["attempts"] = attempts
		}
		src = flat
	}

	out := map[string]any{
		"compact": true,
	}
	truncated := false

	for _, key := range []string{
		"id", "project_id", "project_ids", "project_name", "source_room_id", "title",
		"status", "priority", "execution_category", "assigned_agent",
		"branch_name", "pr_url", "pr_number", "commit_sha",
		"result_kind", "review_state", "review_finding", "review_action",
		"created_at", "updated_at", "completed_at",
	} {
		if val, ok := src[key]; ok && val != nil && val != "" {
			out[key] = val
		}
	}

	textLimits := []struct {
		key string
		max int
	}{
		{"instructions", compactDetailInstructionsMax},
		{"summary", compactDetailSummaryMax},
		{"complete_note", compactDetailCompleteNoteMax},
		{"latest_progress", compactDetailProgressMax},
		{"diff_summary", compactDetailDiffTestMax},
		{"test_summary", compactDetailDiffTestMax},
	}
	for _, spec := range textLimits {
		if val, ok := src[spec.key].(string); ok && val != "" {
			trimmed, didTrunc := truncateDiagnosticText(val, spec.max)
			out[spec.key] = trimmed
			if didTrunc {
				truncated = true
			}
		}
	}

	if la, ok := src["latest_attempt"].(map[string]any); ok && la != nil {
		compactedLA, didTrunc := compactTaskAttempt(la)
		out["latest_attempt"] = compactedLA
		if didTrunc {
			truncated = true
		}
	}

	if dodRaw, ok := src["dod_checklist"]; ok && dodRaw != nil {
		switch items := dodRaw.(type) {
		case []any:
			compactedDoD := make([]any, 0, len(items))
			for _, item := range items {
				if m, ok := item.(map[string]any); ok {
					entry := map[string]any{}
					if id, ok := m["id"]; ok && id != "" {
						entry["id"] = id
					}
					if text, ok := m["text"]; ok {
						entry["text"] = text
					}
					if completed, ok := m["completed"]; ok {
						entry["completed"] = completed
					}
					if na, ok := m["not_applicable"]; ok && na == true {
						entry["not_applicable"] = true
					}
					if ev, ok := m["evidence"].(string); ok && ev != "" {
						trimmedEv, didTrunc := truncateDiagnosticText(ev, compactDetailDoDEvidenceMax)
						entry["evidence"] = trimmedEv
						if didTrunc {
							truncated = true
						}
					}
					compactedDoD = append(compactedDoD, entry)
				} else {
					compactedDoD = append(compactedDoD, item)
				}
			}
			out["dod_checklist"] = compactedDoD
		case []string:
			out["dod_checklist"] = items
		}
	}

	if rawAttempts, ok := src["attempts"]; ok && rawAttempts != nil {
		var attemptList []map[string]any
		switch typed := rawAttempts.(type) {
		case []any:
			for _, a := range typed {
				if m, ok := a.(map[string]any); ok {
					attemptList = append(attemptList, m)
				}
			}
		case []map[string]any:
			attemptList = typed
		}
		if len(attemptList) > 0 {
			if len(attemptList) > compactDetailMaxAttempts {
				out["attempts_total"] = len(attemptList)
				attemptList = attemptList[:compactDetailMaxAttempts]
				truncated = true
			}
			compacted := make([]map[string]any, 0, len(attemptList))
			for _, a := range attemptList {
				ca, didTrunc := compactTaskAttempt(a)
				compacted = append(compacted, ca)
				if didTrunc {
					truncated = true
				}
			}
			out["attempts"] = compacted
		}
	}

	if rawActivities, ok := src["activities"].([]any); ok && len(rawActivities) > 0 {
		if len(rawActivities) > compactDetailMaxActivities {
			out["activities_total"] = len(rawActivities)
			rawActivities = rawActivities[len(rawActivities)-compactDetailMaxActivities:]
			truncated = true
		}
		compacted := make([]map[string]any, 0, len(rawActivities))
		for _, rawAct := range rawActivities {
			if m, ok := rawAct.(map[string]any); ok {
				entry := map[string]any{}
				for _, k := range []string{"id", "activity_type", "author", "old_status", "new_status", "created_at"} {
					if val, exists := m[k]; exists && val != nil && val != "" {
						entry[k] = val
					}
				}
				if msg, ok := m["message"].(string); ok && msg != "" {
					trimmedMsg, didTrunc := truncateDiagnosticText(msg, compactDetailActivityMsgMax)
					entry["message"] = trimmedMsg
					if didTrunc {
						truncated = true
					}
				}
				compacted = append(compacted, entry)
			}
		}
		out["activities"] = compacted
	}

	if truncated {
		out["truncated"] = true
	}
	return out
}

// Diagnostic consumers need approved scope, not the frozen execution environment.
// This operates only on the response; stored context and worker reads stay intact.
func redactTaskDiagnostic(value map[string]any) {
	for key, item := range value {
		value[key] = redactTaskDiagnosticValue(item)
	}
}

func redactTaskDiagnosticValue(value any) any {
	switch item := value.(type) {
	case string:
		return agent.MaskSecrets(project.TaskScopeInstructions(item), nil)
	case map[string]any:
		redactTaskDiagnostic(item)
	case []any:
		for i := range item {
			item[i] = redactTaskDiagnosticValue(item[i])
		}
	}
	return value
}

func redactTaskSummary(t *TaskSummary) {
	t.Instructions = redactTaskDiagnosticValue(t.Instructions).(string)
	t.Summary = agent.MaskSecrets(t.Summary, nil)
	t.CompleteNote = agent.MaskSecrets(t.CompleteNote, nil)
	for i := range t.DoDChecklist {
		t.DoDChecklist[i] = agent.MaskSecrets(t.DoDChecklist[i], nil)
	}
}

// CreateTaskDraft proposes or creates a new task draft for user approval or queueing.
func CreateTaskDraft(ctx context.Context, projectID, title, instructions, priority string, dodChecklist []string) (any, error) {
	return CreateTaskDraftWithRoom(ctx, projectID, title, instructions, priority, "", dodChecklist)
}

// CreateTaskDraftWithRoom proposes or creates a new task draft with an optional source room binding.
func CreateTaskDraftWithRoom(ctx context.Context, projectID, title, instructions, priority, roomID string, dodChecklist []string) (any, error) {
	return CreateTaskDraftWithRoomAndCategory(ctx, projectID, title, instructions, priority, roomID, "", dodChecklist)
}

// CreateTaskDraftWithRoomAndCategory proposes or creates a new task draft with an
// optional source room binding and explicit execution_category (code, ops, or readonly).
func CreateTaskDraftWithRoomAndCategory(ctx context.Context, projectID, title, instructions, priority, roomID, executionCategory string, dodChecklist []string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}

	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	instructions = strings.TrimSpace(instructions)
	if instructions == "" {
		return nil, fmt.Errorf("instructions is required")
	}
	if priority == "" {
		priority = "normal"
	}
	execCat := strings.TrimSpace(executionCategory)
	if execCat != "" {
		normalized := task.NormalizeExecutionCategory(execCat)
		if normalized == "" {
			return nil, fmt.Errorf("invalid execution_category %q: must be code, ops, or readonly", execCat)
		}
		execCat = normalized
	}
	projectID = strings.TrimSpace(projectID)
	roomID = strings.TrimSpace(roomID)
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		created, err := client.CreateTaskWithRoomAndCategory(ctx, projectID, title, instructions, priority, roomID, execCat, dodChecklist)
		if err != nil {
			return nil, err
		}
		return created, nil
	}

	db := getPlatformDB()
	if db == nil || projectID == "" {
		return nil, fmt.Errorf("task was not created: configure the Cuan Owner API or a local database with an explicit project")
	}
	var realProjectID string
	if db != nil {
		var p project.ProjectResponse
		var metadata []byte
		err := db.QueryRowContext(ctx, "SELECT id, name, COALESCE(repo_url,''), COALESCE(default_branch,''), COALESCE(metadata,'{}'::jsonb) FROM projects WHERE id = $1 OR LOWER(name) = LOWER($1) LIMIT 1", projectID).Scan(&p.ID, &p.Name, &p.RepoURL, &p.DefaultBranch, &metadata)
		if err != nil {
			return nil, fmt.Errorf("project guidance is unavailable; draft was not created")
		}
		p.Metadata = metadata
		realProjectID = p.ID
		instructions = project.SnapshotProjectGuidance(instructions, &p)
		if len([]rune(instructions)) > 24000 {
			return nil, fmt.Errorf("instructions and project guidance exceed 24000 characters")
		}
	}
	if realProjectID == "" {
		realProjectID = projectID
	}

	if execCat == "" {
		execCat = task.InferExecutionCategory(title, instructions)
	}
	taskID := fmt.Sprintf("task_%d", time.Now().UnixNano())
	dodJSON, _ := json.Marshal(dodChecklist)

	if db != nil && realProjectID != "" {
		if roomID != "" {
			_, err := db.ExecContext(ctx,
				"INSERT INTO tasks (id, project_id, title, instructions, status, priority, execution_category, dod_checklist, source_room_id, created_at, updated_at) VALUES ($1, $2, $3, $4, 'backlog', $5, $6, $7, $8, NOW(), NOW())",
				taskID, realProjectID, title, instructions, priority, execCat, dodJSON, roomID,
			)
			if err != nil {
				return nil, fmt.Errorf("insert task: %w", err)
			}
		} else {
			_, err := db.ExecContext(ctx,
				"INSERT INTO tasks (id, project_id, title, instructions, status, priority, execution_category, dod_checklist, created_at, updated_at) VALUES ($1, $2, $3, $4, 'backlog', $5, $6, $7, NOW(), NOW())",
				taskID, realProjectID, title, instructions, priority, execCat, dodJSON,
			)
			if err != nil {
				return nil, fmt.Errorf("insert task: %w", err)
			}
		}
	}

	return map[string]any{
		"id":                 taskID,
		"project_id":         realProjectID,
		"title":              title,
		"instructions":       instructions,
		"priority":           priority,
		"execution_category": execCat,
		"dod_checklist":      dodChecklist,
		"status":             "backlog",
		"action":             "task_draft_created",
	}, nil
}

// UpdateTaskStatus updates task status and report fields, with an optional
// evidence-only update to the task's existing acceptance checklist.
func UpdateTaskStatus(ctx context.Context, taskID, status, summary, completeNote string, checklist *[]task.DoDItem) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}

	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	status = strings.TrimSpace(status)
	if status == "" && summary == "" && completeNote == "" {
		if checklist == nil {
			return nil, fmt.Errorf("at least one of status, summary, complete_note, or dod_checklist is required")
		}
	}
	if checklist != nil {
		if len(*checklist) > 50 {
			return nil, fmt.Errorf("dod_checklist must contain at most 50 criteria")
		}
		for i, item := range *checklist {
			if strings.TrimSpace(item.Text) == "" {
				return nil, fmt.Errorf("dod_checklist[%d].text is required", i)
			}
			if strings.TrimSpace(item.Evidence) == "" {
				return nil, fmt.Errorf("dod_checklist[%d].evidence is required; record an observation or a factual unmet gap", i)
			}
			if len([]rune(item.Evidence)) > 4000 {
				return nil, fmt.Errorf("dod_checklist[%d].evidence must be at most 4000 characters", i)
			}
			if item.Completed && item.NotApplicable {
				return nil, fmt.Errorf("dod_checklist[%d] cannot be both completed and not applicable", i)
			}
		}
	}

	client := GetCuanClient()
	var db *sql.DB
	if checklist != nil {
		var current []task.DoDItem
		if client != nil && client.IsConfigured() {
			currentTask, getErr := client.GetTask(ctx, taskID)
			if getErr != nil {
				return nil, fmt.Errorf("read current task criteria before updating evidence: %w", getErr)
			}
			raw, ok := currentTask["dod_checklist"]
			if !ok {
				return nil, fmt.Errorf("current task did not return its acceptance criteria")
			}
			encoded, marshalErr := json.Marshal(raw)
			if marshalErr != nil {
				return nil, fmt.Errorf("read current task criteria: %w", marshalErr)
			}
			if unmarshalErr := json.Unmarshal(encoded, &current); unmarshalErr != nil {
				return nil, fmt.Errorf("read current task criteria: %w", unmarshalErr)
			}
		} else {
			db = getPlatformDB()
			if db == nil {
				return nil, fmt.Errorf("cuan client is not configured and database connection is unavailable")
			}
			var encoded []byte
			if err := db.QueryRowContext(ctx, "SELECT dod_checklist FROM tasks WHERE id = $1", taskID).Scan(&encoded); err != nil {
				return nil, fmt.Errorf("read current task criteria: %w", err)
			}
			if err := json.Unmarshal(encoded, &current); err != nil {
				return nil, fmt.Errorf("read current task criteria: %w", err)
			}
		}
		merged, mergeErr := mergeTaskChecklistEvidence(current, *checklist)
		if mergeErr != nil {
			return nil, mergeErr
		}
		checklist = &merged
	}
	if client != nil && client.IsConfigured() {
		return client.UpdateTask(ctx, taskID, status, summary, completeNote, checklist)
	}

	if db == nil {
		db = getPlatformDB()
	}
	if db == nil {
		return nil, fmt.Errorf("cuan client is not configured and database connection is unavailable")
	}

	var err error
	var checklistJSON any
	if checklist != nil {
		encoded, marshalErr := json.Marshal(*checklist)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode dod_checklist: %w", marshalErr)
		}
		checklistJSON = string(encoded)
	}
	_, err = db.ExecContext(ctx,
		"UPDATE tasks SET status = CASE WHEN $1 <> '' THEN $1 ELSE status END, summary = CASE WHEN $2 <> '' THEN $2 ELSE summary END, complete_note = CASE WHEN $3 <> '' THEN $3 ELSE complete_note END, dod_checklist = CASE WHEN $4::jsonb IS NOT NULL THEN $4::jsonb ELSE dod_checklist END, updated_at = NOW() WHERE id = $5",
		status, summary, completeNote, checklistJSON, taskID)
	if err != nil {
		return nil, fmt.Errorf("update task: %w", err)
	}

	return map[string]any{
		"task_id":       taskID,
		"status":        status,
		"summary":       summary,
		"complete_note": completeNote,
		"dod_checklist": checklist,
		"updated_at":    time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// mergeTaskChecklistEvidence allows the coordinator to record current review
// evidence without changing the task's approved acceptance scope.
func mergeTaskChecklistEvidence(current, proposed []task.DoDItem) ([]task.DoDItem, error) {
	if len(current) != len(proposed) {
		return nil, fmt.Errorf("dod_checklist must preserve every original criterion; expected %d items", len(current))
	}
	merged := append([]task.DoDItem(nil), current...)
	for i, item := range proposed {
		original := current[i]
		if item.Text != original.Text || (original.ID != "" && item.ID != original.ID) {
			return nil, fmt.Errorf("dod_checklist[%d] must preserve the original criterion ID, text, and order", i)
		}
		if strings.TrimSpace(item.Evidence) == "" {
			return nil, fmt.Errorf("dod_checklist[%d].evidence is required; record an observation or a factual unmet gap", i)
		}
		if len([]rune(item.Evidence)) > 4000 {
			return nil, fmt.Errorf("dod_checklist[%d].evidence must be at most 4000 characters", i)
		}
		if item.Completed && item.NotApplicable {
			return nil, fmt.Errorf("dod_checklist[%d] cannot be both completed and not applicable", i)
		}
		merged[i].Completed = item.Completed
		merged[i].NotApplicable = item.NotApplicable
		merged[i].Evidence = strings.TrimSpace(item.Evidence)
	}
	return merged, nil
}

// ReassignTaskProject exposes the guarded Owner API project move to trusted Cuan
// coordinators. Task-bound agents cannot move task execution between workspaces.
func ReassignTaskProject(ctx context.Context, taskID, projectID string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	projectID = strings.TrimSpace(projectID)
	if taskID == "" || projectID == "" {
		return nil, fmt.Errorf("task_id and project_id are required")
	}
	client := GetCuanClient()
	if client == nil || !client.IsConfigured() {
		return nil, fmt.Errorf("reassigning a task project requires an authenticated Cuan API client")
	}
	return client.ReassignTaskProject(ctx, taskID, projectID)
}
