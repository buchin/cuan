package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type DBStore struct {
	db *sql.DB
}

func NewDBStore(db *sql.DB) *DBStore {
	return &DBStore{db: db}
}

func (s *DBStore) CountWorkerTasks(ctx context.Context) (queued, running int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM tasks WHERE status IN ('queued', 'pending')),
			(SELECT COUNT(*) FROM tasks WHERE status = 'doing') +
			(SELECT COUNT(DISTINCT a.task_id)
			 FROM task_attempts a JOIN tasks t ON t.id = a.task_id
			 WHERE a.status = 'running' AND t.status <> 'doing')
	`).Scan(&queued, &running)
	if err != nil {
		return 0, 0, fmt.Errorf("count worker tasks: %w", err)
	}
	return queued, running, nil
}

func (s *DBStore) HasTasksByStatus(ctx context.Context, status string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE status=$1)`, status).Scan(&exists)
	return exists, err
}

func (s *DBStore) RecentTaskIDsByStatus(ctx context.Context, status string, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE status=$1 ORDER BY updated_at DESC, created_at DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent task ids: %w", err)
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan recent task id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read recent task ids: %w", err)
	}
	return ids, nil
}

func (s *DBStore) TaskStatusReferences(ctx context.Context, status, instructionsPrefix string) ([]TaskStatusReference, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, status, COALESCE(source_room_id::text,''),
		       LEFT(COALESCE(instructions,''), LENGTH($2)) = $2, created_at
		FROM tasks
		WHERE status=$1
		ORDER BY created_at DESC
	`, status, instructionsPrefix)
	if err != nil {
		return nil, fmt.Errorf("list task status references: %w", err)
	}
	defer rows.Close()
	refs := make([]TaskStatusReference, 0)
	for rows.Next() {
		var ref TaskStatusReference
		if err := rows.Scan(&ref.ID, &ref.Status, &ref.SourceRoomID, &ref.ManagedDelegation, &ref.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan task status reference: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read task status references: %w", err)
	}
	return refs, nil
}

func (s *DBStore) TaskNotificationReferences(ctx context.Context) ([]TaskNotificationReference, error) {
	return s.taskNotificationReferences(ctx, nil, false)
}

func (s *DBStore) TaskNotificationCandidates(ctx context.Context, retainedTaskIDs []string) ([]TaskNotificationReference, error) {
	return s.taskNotificationReferences(ctx, retainedTaskIDs, true)
}

func (s *DBStore) taskNotificationReferences(ctx context.Context, retainedTaskIDs []string, candidatesOnly bool) ([]TaskNotificationReference, error) {
	query := `
		SELECT t.id, COALESCE(t.project_id,''), t.title, COALESCE(t.summary,''),
		       t.status, COALESCE(t.source_room_id::text,''), t.updated_at,
		       COALESCE((SELECT a.id FROM task_attempts a WHERE a.task_id=t.id
	                 ORDER BY a.created_at DESC, a.id DESC LIMIT 1),'')
		FROM tasks t`
	args := []any{}
	if candidatesOnly {
		query = `
			WITH candidate_ids AS (
				SELECT id FROM tasks
				WHERE status IN ('done','review','blocked') AND title NOT LIKE 'Terminal ·%'
				ORDER BY updated_at DESC, id DESC
				LIMIT $2
			), selected_ids AS (
				SELECT id FROM candidate_ids
				UNION
				SELECT unnest($1::text[])
			)
			SELECT t.id, COALESCE(t.project_id,''), t.title, COALESCE(t.summary,''),
			       t.status, COALESCE(t.source_room_id::text,''), t.updated_at,
			       COALESCE((SELECT a.id FROM task_attempts a WHERE a.task_id=t.id
			                 ORDER BY a.created_at DESC, a.id DESC LIMIT 1),'')
			FROM tasks t JOIN selected_ids ON selected_ids.id=t.id
			WHERE t.title NOT LIKE 'Terminal ·%'
			ORDER BY t.updated_at DESC, t.id DESC`
		args = append(args, retainedTaskIDs, notificationTaskCandidateLimit)
	} else {
		query += ` ORDER BY t.created_at DESC, t.id DESC`
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list task notification references: %w", err)
	}
	defer rows.Close()
	refs := make([]TaskNotificationReference, 0)
	for rows.Next() {
		var ref TaskNotificationReference
		if err := rows.Scan(&ref.ID, &ref.ProjectID, &ref.Title, &ref.Summary, &ref.Status, &ref.SourceRoomID, &ref.UpdatedAt, &ref.LatestAttemptID); err != nil {
			return nil, fmt.Errorf("scan task notification reference: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read task notification references: %w", err)
	}
	return refs, nil
}

func (s *DBStore) TaskRefreshState(ctx context.Context, taskID string) (*TaskRefreshState, error) {
	state := &TaskRefreshState{TaskID: taskID}
	err := s.db.QueryRowContext(ctx, `
		SELECT t.updated_at, t.status,
		       COALESCE(a.id,''), COALESCE(a.status,''),
		       (SELECT COUNT(*) FROM task_activities x WHERE x.task_id=t.id)
		FROM tasks t
		LEFT JOIN LATERAL (
			SELECT id,status FROM task_attempts WHERE task_id=t.id
			ORDER BY created_at DESC, id DESC LIMIT 1
		) a ON true
		WHERE t.id=$1
	`, taskID).Scan(&state.UpdatedAt, &state.Status, &state.LatestAttemptID, &state.LatestAttemptStatus, &state.ActivityCount)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("get task refresh state: %w", err)
	}
	return state, nil
}

func (s *DBStore) CreateTask(ctx context.Context, t *Task) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.CreatedAt = t.CreatedAt.Truncate(time.Microsecond)
	t.UpdatedAt = t.CreatedAt

	if t.ExecutionCategory == "" {
		t.ExecutionCategory = ExecutionCategoryCode
	}
	if t.ProjectID == "" && len(t.ProjectIDs) > 0 {
		t.ProjectID = strings.TrimSpace(t.ProjectIDs[0])
	}

	query := `
		INSERT INTO tasks (
			id, project_id, title, instructions, status, priority, assigned_agent,
			branch_name, pr_url, pr_number, commit_sha, diff_summary, test_summary,
			created_at, updated_at,source_room_id,source_message_id,summary,complete_note,dod_checklist,creation_hash,
			execution_category, required_stages
		) VALUES (
			$1, NULLIF($2,''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15,NULLIF($16,'')::uuid,NULLIF($17,'')::uuid,$18,$19,$20::jsonb,$21,
			$22, $23
		)
	`
	_, err = tx.ExecContext(ctx, query,
		t.ID,
		t.ProjectID,
		t.Title,
		t.Instructions,
		t.Status,
		t.Priority,
		t.AssignedAgent,
		t.BranchName,
		t.PRURL,
		t.PRNumber,
		t.CommitSHA,
		t.DiffSummary,
		t.TestSummary,
		t.CreatedAt,
		t.UpdatedAt, t.SourceRoomID, t.SourceMessageID, t.Summary, t.CompleteNote, checklistJSON(t.DoDChecklist), t.CreationHash,
		t.ExecutionCategory,
		t.RequiredStages,
	)
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}

	// Synchronize task_projects relation
	pids := t.ProjectIDs
	if len(pids) == 0 && t.ProjectID != "" {
		pids = []string{t.ProjectID}
	}
	for _, pid := range pids {
		pid = strings.TrimSpace(pid)
		if pid == "" {
			continue
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO task_projects (task_id, project_id, created_at)
			VALUES ($1, $2, $3)
			ON CONFLICT (task_id, project_id) DO NOTHING
		`, t.ID, pid, t.CreatedAt)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *DBStore) GetTask(ctx context.Context, id string) (*Task, error) {
	query := `
		SELECT 
			id, COALESCE(project_id,''), title, instructions, status, priority,
			COALESCE(assigned_agent, 'agy'),
			COALESCE(branch_name, ''),
			COALESCE(pr_url, ''),
			COALESCE(pr_number, 0),
			COALESCE(commit_sha, ''),
			COALESCE(diff_summary, ''),
			COALESCE(test_summary, ''),
			created_at, updated_at,COALESCE(source_room_id::text,''),COALESCE(source_message_id::text,''),summary,complete_note,dod_checklist,creation_hash,
			COALESCE(execution_category, 'code'), required_stages
		FROM tasks
		WHERE id = $1
	`
	var t Task
	var checklist []byte
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&t.ID,
		&t.ProjectID,
		&t.Title,
		&t.Instructions,
		&t.Status,
		&t.Priority,
		&t.AssignedAgent,
		&t.BranchName,
		&t.PRURL,
		&t.PRNumber,
		&t.CommitSHA,
		&t.DiffSummary,
		&t.TestSummary,
		&t.CreatedAt,
		&t.UpdatedAt, &t.SourceRoomID, &t.SourceMessageID, &t.Summary, &t.CompleteNote, &checklist, &t.CreationHash,
		&t.ExecutionCategory,
		&t.RequiredStages,
	)
	if err == sql.ErrNoRows {
		return nil, ErrTaskNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}

	if err := json.Unmarshal(checklist, &t.DoDChecklist); err != nil {
		return nil, fmt.Errorf("read acceptance criteria: %w", err)
	}

	// Populate linked project IDs from task_projects
	rows, qErr := s.db.QueryContext(ctx, `SELECT project_id FROM task_projects WHERE task_id = $1 ORDER BY created_at ASC`, id)
	if qErr == nil {
		defer rows.Close()
		var pids []string
		for rows.Next() {
			var pid string
			if err := rows.Scan(&pid); err == nil {
				pids = append(pids, pid)
			}
		}
		if rows.Err() == nil {
			t.ProjectIDs = pids
		}
	}
	if len(t.ProjectIDs) == 0 && t.ProjectID != "" {
		t.ProjectIDs = []string{t.ProjectID}
	}

	return &t, nil
}

func (s *DBStore) ListTasks(ctx context.Context, filter TaskFilter) ([]*Task, error) {
	query := `
		SELECT 
			id, COALESCE(project_id,''), title, instructions, status, priority,
			COALESCE(assigned_agent, 'agy'),
			COALESCE(branch_name, ''),
			COALESCE(pr_url, ''),
			COALESCE(pr_number, 0),
			COALESCE(commit_sha, ''),
			COALESCE(diff_summary, ''),
			COALESCE(test_summary, ''),
			created_at, updated_at,COALESCE(source_room_id::text,''),COALESCE(source_message_id::text,''),summary,complete_note,dod_checklist,creation_hash,
			COALESCE(execution_category, 'code'), required_stages
		FROM tasks
		WHERE ($1 = '' OR project_id = $1 OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = tasks.id AND tp.project_id = $1))
		  AND ($2 = '' OR status = $2)
		  AND ($3 = '' OR LOWER(title) LIKE '%' || LOWER($3) || '%' OR LOWER(instructions) LIKE '%' || LOWER($3) || '%')
		AND ($4='' OR source_room_id::text=$4)
 AND ($5::text[] IS NULL OR id=ANY($5::text[]))
		AND ($6::text[] IS NULL OR project_id = ANY($6::text[]) OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = tasks.id AND tp.project_id = ANY($6::text[])))
 ORDER BY created_at DESC, id DESC
	`
	args := []any{filter.ProjectID, filter.Status, filter.Search, filter.SourceRoomID, filter.IDs, filter.ProjectIDs}
	if filter.Limit > 0 {
		query += ` LIMIT $7 OFFSET $8`
		args = append(args, filter.Limit, max(filter.Offset, 0))
	} else if filter.Offset > 0 {
		query += ` OFFSET $7`
		args = append(args, filter.Offset)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var result []*Task
	taskMap := make(map[string]*Task)
	for rows.Next() {
		var t Task
		var checklist []byte
		if err := rows.Scan(
			&t.ID,
			&t.ProjectID,
			&t.Title,
			&t.Instructions,
			&t.Status,
			&t.Priority,
			&t.AssignedAgent,
			&t.BranchName,
			&t.PRURL,
			&t.PRNumber,
			&t.CommitSHA,
			&t.DiffSummary,
			&t.TestSummary,
			&t.CreatedAt,
			&t.UpdatedAt, &t.SourceRoomID, &t.SourceMessageID, &t.Summary, &t.CompleteNote, &checklist, &t.CreationHash,
			&t.ExecutionCategory,
			&t.RequiredStages,
		); err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		if err := json.Unmarshal(checklist, &t.DoDChecklist); err != nil {
			return nil, fmt.Errorf("read acceptance criteria: %w", err)
		}
		if t.ProjectID != "" {
			t.ProjectIDs = []string{t.ProjectID}
		} else {
			t.ProjectIDs = []string{}
		}
		result = append(result, &t)
		taskMap[t.ID] = &t
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tasks: %w", err)
	}

	if len(result) > 0 {
		ids := make([]string, 0, len(result))
		for _, t := range result {
			ids = append(ids, t.ID)
		}
		tpRows, tpErr := s.db.QueryContext(ctx, `SELECT task_id, project_id FROM task_projects WHERE task_id=ANY($1::text[]) ORDER BY created_at ASC`, ids)
		if tpErr == nil {
			defer tpRows.Close()
			pidsMap := make(map[string][]string)
			for tpRows.Next() {
				var tid, pid string
				if err := tpRows.Scan(&tid, &pid); err == nil {
					pidsMap[tid] = append(pidsMap[tid], pid)
				}
			}
			if tpRows.Err() == nil {
				for tid, pids := range pidsMap {
					if t, ok := taskMap[tid]; ok {
						t.ProjectIDs = pids
					}
				}
			}
		}
	}

	// Apply filter.ProjectIDs (multi-project filtering)
	if len(filter.ProjectIDs) > 0 {
		var multiFiltered []*Task
		reqSet := make(map[string]bool)
		for _, pid := range filter.ProjectIDs {
			reqSet[pid] = true
		}
		for _, t := range result {
			match := false
			if reqSet[t.ProjectID] {
				match = true
			} else {
				for _, pid := range t.ProjectIDs {
					if reqSet[pid] {
						match = true
						break
					}
				}
			}
			if match {
				multiFiltered = append(multiFiltered, t)
			}
		}
		return multiFiltered, nil
	}

	return result, nil
}

const workspaceRetentionCandidateIDs = `
	SELECT id FROM tasks WHERE status IN ('done', 'cancelled', 'canceled')
	UNION
	SELECT t.id FROM project_rooms r JOIN tasks t ON t.source_room_id = r.id
	WHERE r.resolved_at IS NOT NULL
`

// WorkspaceRetentionCandidates pages a narrow projection of tasks that can
// actually be considered for workspace retirement. Active tasks without a
// resolved source room never enter the hourly retention scan.
func (s *DBStore) WorkspaceRetentionCandidates(ctx context.Context, offset, limit int) ([]*Task, int, error) {
	if offset < 0 {
		offset = 0
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+workspaceRetentionCandidateIDs+`) candidates`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count workspace retention candidates: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,COALESCE(t.project_id,''),t.instructions,t.status,t.updated_at,COALESCE(t.source_room_id::text,'')
		FROM (`+workspaceRetentionCandidateIDs+`) candidates JOIN tasks t ON t.id=candidates.id
		ORDER BY t.created_at DESC,t.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list workspace retention candidates: %w", err)
	}
	defer rows.Close()
	items := make([]*Task, 0, min(limit, max(0, total-offset)))
	for rows.Next() {
		item := &Task{}
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Instructions, &item.Status, &item.UpdatedAt, &item.SourceRoomID); err != nil {
			return nil, 0, fmt.Errorf("scan workspace retention candidate: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read workspace retention candidates: %w", err)
	}
	return items, total, nil
}

// IdleWorkspaceTasks returns only old terminal tasks with a project checkout.
// The cleanup pass needs the task ID and instructions to find both checkout
// roots; it does not need the rest of the saved task and acceptance payload.
func (s *DBStore) IdleWorkspaceTasks(ctx context.Context, before time.Time, offset, limit int) ([]*Task, int, error) {
	if offset < 0 {
		offset = 0
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks
		WHERE status IN ('done','cancelled','canceled')
		AND project_id IS NOT NULL AND project_id <> '' AND updated_at <= $1`, before).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count idle workspace tasks: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,instructions,status,updated_at
		FROM tasks
		WHERE status IN ('done','cancelled','canceled')
		AND project_id IS NOT NULL AND project_id <> '' AND updated_at <= $1
		ORDER BY updated_at ASC,id ASC LIMIT $2 OFFSET $3`, before, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list idle workspace tasks: %w", err)
	}
	defer rows.Close()
	items := make([]*Task, 0, min(limit, max(0, total-offset)))
	for rows.Next() {
		item := &Task{}
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Instructions, &item.Status, &item.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan idle workspace task: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read idle workspace tasks: %w", err)
	}
	return items, total, nil
}

func (s *DBStore) CountTasks(ctx context.Context, filter TaskFilter) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tasks
		WHERE ($1 = '' OR project_id = $1 OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = tasks.id AND tp.project_id = $1))
		  AND ($2 = '' OR status = $2)
		  AND ($3 = '' OR LOWER(title) LIKE '%' || LOWER($3) || '%' OR LOWER(instructions) LIKE '%' || LOWER($3) || '%')
		  AND ($4 = '' OR source_room_id::text = $4)
		  AND ($5::text[] IS NULL OR id = ANY($5::text[]))
		  AND ($6::text[] IS NULL OR project_id = ANY($6::text[]) OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = tasks.id AND tp.project_id = ANY($6::text[])))
	`, filter.ProjectID, filter.Status, filter.Search, filter.SourceRoomID, filter.IDs, filter.ProjectIDs).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count tasks: %w", err)
	}
	return count, nil
}

func (s *DBStore) UpdateTask(ctx context.Context, t *Task) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if t.ExecutionCategory == "" {
		t.ExecutionCategory = ExecutionCategoryCode
	}
	if t.ProjectID == "" && len(t.ProjectIDs) > 0 {
		t.ProjectID = strings.TrimSpace(t.ProjectIDs[0])
	}

	t.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	query := `
		UPDATE tasks SET
			title = $2,
			instructions = $3,
			status = $4,
			priority = $5,
			assigned_agent = $6,
			branch_name = $7,
			pr_url = $8,
			pr_number = $9,
			commit_sha = $10,
			diff_summary = $11,
			test_summary = $12,
			updated_at = $13,summary=$14,complete_note=$15,dod_checklist=$16::jsonb,project_id=NULLIF($17,''),
			execution_category = $18,
			required_stages = $19,
			source_room_id = COALESCE(NULLIF($20,'')::uuid, source_room_id)
		WHERE id = $1
	`
	res, err := tx.ExecContext(ctx, query,
		t.ID,
		t.Title,
		t.Instructions,
		t.Status,
		t.Priority,
		t.AssignedAgent,
		t.BranchName,
		t.PRURL,
		t.PRNumber,
		t.CommitSHA,
		t.DiffSummary,
		t.TestSummary,
		t.UpdatedAt, t.Summary, t.CompleteNote, checklistJSON(t.DoDChecklist), t.ProjectID,
		t.ExecutionCategory,
		t.RequiredStages,
		t.SourceRoomID,
	)
	if err != nil {
		return fmt.Errorf("update task: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update task rows affected: %w", err)
	}
	if rows == 0 {
		return ErrTaskNotFound
	}

	// Synchronize task_projects if ProjectIDs provided
	if t.ProjectIDs != nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM task_projects WHERE task_id = $1`, t.ID)
		if err != nil {
			return err
		}
		for _, pid := range t.ProjectIDs {
			pid = strings.TrimSpace(pid)
			if pid == "" {
				continue
			}
			_, err = tx.ExecContext(ctx, `
				INSERT INTO task_projects (task_id, project_id, created_at)
				VALUES ($1, $2, $3)
				ON CONFLICT (task_id, project_id) DO NOTHING
			`, t.ID, pid, time.Now().UTC())
			if err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func (s *DBStore) DeleteTask(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "task:"+id); err != nil {
		return err
	}
	var active bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_attempts WHERE task_id=$1 AND status IN ('queued','running'))`, id).Scan(&active); err != nil {
		return err
	}
	if active {
		return ErrTaskActive
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("delete task: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrTaskNotFound
	}
	return tx.Commit()
}

func (s *DBStore) CreateAttempt(ctx context.Context, a *TaskAttempt) error {
	return s.createAttempt(ctx, a, "", nil)
}
func (s *DBStore) CreateAttemptAfter(ctx context.Context, a *TaskAttempt, predecessor string) error {
	if predecessor == "" {
		return ErrInvalidTaskInput
	}
	return s.createAttempt(ctx, a, predecessor, nil)
}
func (s *DBStore) CreateQueuedAttempt(ctx context.Context, a *TaskAttempt, predecessor string, resetReport bool) error {
	if a.RunnerID != "cuan-runner" || a.Status != AttemptStatusQueued {
		return ErrInvalidTaskInput
	}
	return s.createAttempt(ctx, a, predecessor, &resetReport)
}
func (s *DBStore) createAttempt(ctx context.Context, a *TaskAttempt, predecessor string, resetReport *bool) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.AttemptNumber <= 0 {
		a.AttemptNumber = 1
	}
	var tx *sql.Tx
	var execer interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	} = s.db
	if a.RunnerID == "local_terminal" || a.RunnerID == "cuan-runner" || predecessor != "" {
		var err error
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "task:"+a.TaskID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `SELECT id FROM tasks WHERE id=$1 FOR UPDATE`, a.TaskID); err != nil {
			return err
		}
		if predecessor != "" {
			var id, status string
			var cancelled bool
			var canceledAt sql.NullTime
			err = tx.QueryRowContext(ctx, `SELECT id,status,COALESCE(cancel_requested,false),canceled_at FROM task_attempts WHERE task_id=$1 ORDER BY created_at DESC,id DESC LIMIT 1 FOR UPDATE`, a.TaskID).Scan(&id, &status, &cancelled, &canceledAt)
			if err == sql.ErrNoRows {
				return ErrRequestConflict
			}
			if err != nil {
				return err
			}
			inspectionAllowed := false
			if grant, ok := ctx.Value(inspectionAdmissionKey{}).(inspectionAdmission); ok && grant.Predecessor == predecessor {
				err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_launches j JOIN tasks t ON t.id=j.task_id WHERE j.id=$1 AND j.revision=$2 AND j.task_id=$3 AND j.attempt_id=$4 AND j.state='claimed' AND j.lease_until>NOW() AND j.project_id=COALESCE(t.project_id,'') AND j.instructions_hash=encode(digest(t.instructions,'sha256'),'hex'))`, grant.LaunchID, grant.Revision, a.TaskID, a.ID).Scan(&inspectionAllowed)
				if err != nil {
					return err
				}
			}
			if id != predecessor || cancelled || canceledAt.Valid || (status != AttemptStatusFailed && status != AttemptStatusInterrupted && !(status == AttemptStatusSucceeded && inspectionAllowed)) {
				return ErrRequestConflict
			}
		}
		var withdrawn bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_launches j JOIN tasks t ON t.id=j.task_id WHERE j.attempt_id=$1 AND (j.state<>'claimed' OR j.lease_until IS NULL OR j.lease_until<=NOW() OR j.project_id<>COALESCE(t.project_id,'') OR (j.agent_id<>$2 AND t.assigned_agent<>$2) OR j.instructions_hash<>encode(digest(t.instructions,'sha256'),'hex')))`, a.ID, a.AgentName).Scan(&withdrawn); err != nil {
			return err
		}
		if withdrawn {
			return ErrInvalidTaskInput
		}
		var count, maxAttempt int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER(WHERE status IN ('running','queued')),COALESCE(MAX(attempt_number),0) FROM task_attempts WHERE task_id=$1`, a.TaskID).Scan(&count, &maxAttempt); err != nil {
			return err
		}
		if count > 0 {
			return ErrTaskActive
		}
		a.AttemptNumber = maxAttempt + 1
		execer = tx
	}
	query := `
		INSERT INTO task_attempts (
			id, task_id, runner_id, agent_name, status, exit_code, peak_rss_bytes,
			lease_expires_at, cancel_requested, canceled_at, interrupted_at, attempt_number,
			started_at, finished_at, error_message, created_at,request_hash,execution_deadline,queued_revision
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,$17,$18,$19
		)
	`
	_, err := execer.ExecContext(ctx, query,
		a.ID,
		a.TaskID,
		a.RunnerID,
		a.AgentName,
		a.Status,
		a.ExitCode,
		a.PeakRSSBytes,
		a.LeaseExpiresAt,
		a.CancelRequested,
		a.CanceledAt,
		a.InterruptedAt,
		a.AttemptNumber,
		a.StartedAt,
		a.FinishedAt,
		a.ErrorMessage,
		a.CreatedAt, a.RequestHash, a.ExecutionDeadline, a.QueuedRevision,
	)
	if err != nil {
		return fmt.Errorf("create attempt: %w", err)
	}
	if tx != nil {
		if resetReport != nil {
			var checklist []byte
			var status string
			if err := tx.QueryRowContext(ctx, `SELECT status,dod_checklist FROM tasks WHERE id=$1`, a.TaskID).Scan(&status, &checklist); err != nil {
				return err
			}
			if status == TaskStatusDone || status == "cancelled" {
				return ErrInvalidTaskInput
			}
			if *resetReport {
				var criteria []DoDItem
				if err := json.Unmarshal(checklist, &criteria); err != nil {
					return err
				}
				for i := range criteria {
					criteria[i].Completed = false
					criteria[i].NotApplicable = false
					criteria[i].Evidence = ""
				}
				checklist, err = json.Marshal(criteria)
				if err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status='queued',assigned_agent=$2,dod_checklist=$3,summary=CASE WHEN $4 THEN '' ELSE summary END,complete_note=CASE WHEN $4 THEN '' ELSE complete_note END,updated_at=NOW() WHERE id=$1`, a.TaskID, a.AgentName, checklist, *resetReport); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	return nil
}

func (s *DBStore) GetAttempt(ctx context.Context, id string) (*TaskAttempt, error) {
	query := `
		SELECT 
			id, task_id, runner_id, agent_name, status, exit_code, peak_rss_bytes,
			lease_expires_at, COALESCE(cancel_requested, false), canceled_at, interrupted_at,
			COALESCE(attempt_number, 1), started_at, finished_at,
			COALESCE(error_message, ''), created_at,request_hash,execution_deadline
		FROM task_attempts
		WHERE id = $1
	`
	var a TaskAttempt
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&a.ID,
		&a.TaskID,
		&a.RunnerID,
		&a.AgentName,
		&a.Status,
		&a.ExitCode,
		&a.PeakRSSBytes,
		&a.LeaseExpiresAt,
		&a.CancelRequested,
		&a.CanceledAt,
		&a.InterruptedAt,
		&a.AttemptNumber,
		&a.StartedAt,
		&a.FinishedAt,
		&a.ErrorMessage,
		&a.CreatedAt, &a.RequestHash, &a.ExecutionDeadline,
	)
	if err == sql.ErrNoRows {
		return nil, ErrAttemptNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get attempt: %w", err)
	}
	return &a, nil
}

func (s *DBStore) GetLatestAttempt(ctx context.Context, taskID string) (*TaskAttempt, error) {
	query := `
		SELECT 
			id, task_id, runner_id, agent_name, status, exit_code, peak_rss_bytes,
			lease_expires_at, COALESCE(cancel_requested, false), canceled_at, interrupted_at,
			COALESCE(attempt_number, 1), started_at, finished_at,
			COALESCE(error_message, ''), created_at,request_hash,execution_deadline
		FROM task_attempts
		WHERE task_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT 1
	`
	var a TaskAttempt
	err := s.db.QueryRowContext(ctx, query, taskID).Scan(
		&a.ID,
		&a.TaskID,
		&a.RunnerID,
		&a.AgentName,
		&a.Status,
		&a.ExitCode,
		&a.PeakRSSBytes,
		&a.LeaseExpiresAt,
		&a.CancelRequested,
		&a.CanceledAt,
		&a.InterruptedAt,
		&a.AttemptNumber,
		&a.StartedAt,
		&a.FinishedAt,
		&a.ErrorMessage,
		&a.CreatedAt, &a.RequestHash, &a.ExecutionDeadline,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get latest attempt: %w", err)
	}
	return &a, nil
}

func (s *DBStore) ListAttempts(ctx context.Context, taskID string) ([]*TaskAttempt, error) {
	query := `
		SELECT 
			id, task_id, runner_id, agent_name, status, exit_code, peak_rss_bytes,
			lease_expires_at, COALESCE(cancel_requested, false), canceled_at, interrupted_at,
			COALESCE(attempt_number, 1), started_at, finished_at,
			COALESCE(error_message, ''), created_at,request_hash,execution_deadline
		FROM task_attempts
		WHERE task_id = $1
		ORDER BY created_at DESC
	`
	rows, err := s.db.QueryContext(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	defer rows.Close()

	var result []*TaskAttempt
	for rows.Next() {
		var a TaskAttempt
		if err := rows.Scan(
			&a.ID,
			&a.TaskID,
			&a.RunnerID,
			&a.AgentName,
			&a.Status,
			&a.ExitCode,
			&a.PeakRSSBytes,
			&a.LeaseExpiresAt,
			&a.CancelRequested,
			&a.CanceledAt,
			&a.InterruptedAt,
			&a.AttemptNumber,
			&a.StartedAt,
			&a.FinishedAt,
			&a.ErrorMessage,
			&a.CreatedAt, &a.RequestHash, &a.ExecutionDeadline,
		); err != nil {
			return nil, fmt.Errorf("scan attempt: %w", err)
		}
		result = append(result, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate attempts: %w", err)
	}

	return result, nil
}

func (s *DBStore) UpdateAttempt(ctx context.Context, a *TaskAttempt) error {
	query := `
		UPDATE task_attempts SET
			status = $2,
			exit_code = $3,
			peak_rss_bytes = $4,
			lease_expires_at = $5,
			cancel_requested = $6,
			canceled_at = $7,
			interrupted_at = $8,
			attempt_number = $9,
			started_at = $10,
			finished_at = $11,
			error_message = $12,
 execution_deadline = COALESCE(execution_deadline,$13)
		WHERE id = $1 AND (status IN ('queued','running') OR status=$2)
	`
	res, err := s.db.ExecContext(ctx, query,
		a.ID,
		a.Status,
		a.ExitCode,
		a.PeakRSSBytes,
		a.LeaseExpiresAt,
		a.CancelRequested,
		a.CanceledAt,
		a.InterruptedAt,
		a.AttemptNumber,
		a.StartedAt,
		a.FinishedAt,
		a.ErrorMessage, a.ExecutionDeadline,
	)
	if err != nil {
		return fmt.Errorf("update attempt: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update attempt rows affected: %w", err)
	}
	if rows == 0 {
		if _, e := s.GetAttempt(ctx, a.ID); e == nil {
			return ErrAttemptFinal
		}
		return ErrAttemptNotFound
	}
	return nil
}

func (s *DBStore) CreateActivity(ctx context.Context, act *TaskActivity) error {
	if act.CreatedAt.IsZero() {
		act.CreatedAt = time.Now().UTC()
	}
	query := `
		INSERT INTO task_activities (
			id, task_id, attempt_id, activity_type, author, old_status, new_status, message, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9
		)
		ON CONFLICT (id) DO UPDATE SET
			task_id = EXCLUDED.task_id,
			attempt_id = EXCLUDED.attempt_id,
			activity_type = EXCLUDED.activity_type,
			author = EXCLUDED.author,
			old_status = EXCLUDED.old_status,
			new_status = EXCLUDED.new_status,
			message = EXCLUDED.message,
			created_at = EXCLUDED.created_at
	`
	_, err := s.db.ExecContext(ctx, query,
		act.ID,
		act.TaskID,
		act.AttemptID,
		act.ActivityType,
		act.Author,
		act.OldStatus,
		act.NewStatus,
		act.Message,
		act.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("create activity: %w", err)
	}
	return nil
}

func (s *DBStore) ListActivities(ctx context.Context, taskID string) ([]*TaskActivity, error) {
	query := `
		SELECT 
			id, task_id, attempt_id, activity_type, author,
			COALESCE(old_status, ''), COALESCE(new_status, ''), message, created_at
		FROM task_activities
		WHERE task_id = $1
		ORDER BY created_at ASC
	`
	rows, err := s.db.QueryContext(ctx, query, taskID)
	if err != nil {
		return nil, fmt.Errorf("list activities: %w", err)
	}
	defer rows.Close()

	var result []*TaskActivity
	for rows.Next() {
		var act TaskActivity
		if err := rows.Scan(
			&act.ID,
			&act.TaskID,
			&act.AttemptID,
			&act.ActivityType,
			&act.Author,
			&act.OldStatus,
			&act.NewStatus,
			&act.Message,
			&act.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan activity: %w", err)
		}
		result = append(result, &act)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate activities: %w", err)
	}

	return result, nil
}

func (s *DBStore) AppendLogs(ctx context.Context, attemptID string, logs []LogRecord, maxLines int) error {
	if len(logs) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx for logs: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, "INSERT INTO agent_logs (attempt_id, stream, line, logged_at) VALUES ($1, $2, $3, $4)")
	if err != nil {
		return fmt.Errorf("prepare log insert: %w", err)
	}
	defer stmt.Close()

	for _, entry := range logs {
		loggedAt := entry.LoggedAt
		if loggedAt.IsZero() {
			loggedAt = time.Now().UTC()
		}
		if _, err := stmt.ExecContext(ctx, attemptID, entry.Stream, boundedLogLine(entry.Line), loggedAt); err != nil {
			return fmt.Errorf("insert log: %w", err)
		}
	}

	if maxLines > 0 {
		rows, err := tx.QueryContext(ctx, "SELECT id, line FROM agent_logs WHERE attempt_id = $1 ORDER BY id DESC LIMIT $2", attemptID, maxLines)
		if err != nil {
			return fmt.Errorf("read log retention window: %w", err)
		}
		var oldest int64
		size := 0
		for rows.Next() {
			var id int64
			var line string
			if err := rows.Scan(&id, &line); err != nil {
				rows.Close()
				return err
			}
			if size+len(line)+1 > maxRetainedLogBytes {
				break
			}
			size += len(line) + 1
			oldest = id
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if oldest != 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM agent_logs WHERE attempt_id = $1 AND id < $2", attemptID, oldest); err != nil {
				return fmt.Errorf("trim retained logs: %w", err)
			}
		}
	}

	return tx.Commit()
}

func (s *DBStore) GetRecentLogs(ctx context.Context, attemptID string, limit int) ([]*LogRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, attempt_id, stream, line, logged_at FROM (SELECT id, attempt_id, stream, line, logged_at FROM agent_logs WHERE attempt_id = $1 ORDER BY id DESC LIMIT $2) recent ORDER BY id ASC`, attemptID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*LogRecord
	for rows.Next() {
		var rec LogRecord
		if err := rows.Scan(&rec.ID, &rec.AttemptID, &rec.Stream, &rec.Line, &rec.LoggedAt); err != nil {
			return nil, err
		}
		result = append(result, &rec)
	}
	return result, rows.Err()
}

func (s *DBStore) GetLogs(ctx context.Context, attemptID string, afterID int64, limit int) ([]*LogRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}

	query := `
		SELECT id, attempt_id, stream, line, logged_at
		FROM agent_logs
		WHERE attempt_id = $1 AND ($2 = 0 OR id > $2)
		ORDER BY id ASC
		LIMIT $3
	`
	rows, err := s.db.QueryContext(ctx, query, attemptID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("get logs: %w", err)
	}
	defer rows.Close()

	var result []*LogRecord
	for rows.Next() {
		var rec LogRecord
		if err := rows.Scan(&rec.ID, &rec.AttemptID, &rec.Stream, &rec.Line, &rec.LoggedAt); err != nil {
			return nil, fmt.Errorf("scan log: %w", err)
		}
		result = append(result, &rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate logs: %w", err)
	}

	return result, nil
}

func checklistJSON(items []DoDItem) string {
	if items == nil {
		return "[]"
	}
	data, _ := json.Marshal(items)
	return string(data)
}

func (s *DBStore) LatestProgresses(ctx context.Context, ids []string) (map[string]string, error) {
	result := map[string]string{}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT ON (p.task_id) p.task_id, p.message
		FROM (SELECT DISTINCT ON (task_id) id, task_id FROM task_attempts
		      WHERE task_id = ANY($1::text[]) ORDER BY task_id, created_at DESC, id DESC) a
		JOIN task_activities p ON p.task_id = a.task_id AND p.attempt_id = a.id
		WHERE p.activity_type = 'agent_report' AND p.new_status = 'progress'
		  AND p.message NOT LIKE $2 AND p.message NOT LIKE $3
		ORDER BY p.task_id, p.created_at DESC, p.id DESC
	`, ids, StagedReportProgress+"%", "%\n\n"+StagedReportProgress+"%")
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, msg string
			if err := rows.Scan(&id, &msg); err == nil {
				cleaned := CleanTerminalStatusLine(progressTextOf(msg))
				if cleaned != "" {
					result[id] = cleaned
				}
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate latest progresses: %w", err)
		}
	}

	return result, nil
}

func (s *DBStore) IsProjectActive(ctx context.Context, projectID string, excludeTaskID string) (bool, error) {
	return s.IsProjectLaneActive(ctx, projectID, ExecutionCategoryCode, excludeTaskID)
}

func (s *DBStore) IsProjectLaneActive(ctx context.Context, projectID string, lane string, excludeTaskID string) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	normalizedLane := NormalizeExecutionCategory(lane)
	if normalizedLane == "" {
		normalizedLane = ExecutionCategoryCode
	}

	// 1. Any active database schema migration blocks ALL lanes (exclusive barrier)
	var migrationActive bool
	migQuery := `SELECT EXISTS (
		SELECT 1 FROM tasks t
		WHERE (t.project_id = $1 OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = t.id AND tp.project_id = $1))
		  AND ($2 = '' OR t.id != $2)
		  AND t.title NOT LIKE 'Terminal · %'
		  AND t.status NOT IN ('done', 'cancelled', 'failed', 'blocked', 'review', 'queued')
		  AND (
			  EXISTS (SELECT 1 FROM task_attempts a WHERE a.task_id = t.id AND a.status = 'running')
			  OR EXISTS (SELECT 1 FROM task_launches l WHERE l.task_id = t.id AND l.state IN ('claimed', 'started') AND (l.lease_until IS NULL OR l.lease_until > NOW()))
		  )
		  AND COALESCE(t.execution_category, 'code') = 'code'
		  AND (
			  t.instructions ILIKE '%migration%' OR t.instructions ILIKE '%migrate%' OR
			  t.title ILIKE '%migration%' OR t.title ILIKE '%migrate%'
		  )
	)`
	if err := s.db.QueryRowContext(ctx, migQuery, projectID, excludeTaskID).Scan(&migrationActive); err != nil {
		return false, err
	}
	if migrationActive {
		return true, nil
	}

	if normalizedLane == ExecutionCategoryReadOnly {
		// Readonly lane: only blocked by active schema migration (already checked)
		return false, nil
	}

	// 2. Lane-specific concurrency check:
	// - Code lane: checks if another 'code' task is actively writing the repository
	// - Ops lane: checks if another 'ops' task is active (Operational lock)
	laneRule := "COALESCE(t.execution_category, 'code') = $3"
	if normalizedLane == ExecutionCategoryCode {
		laneRule = HoldsCodeLaneSQL("t")
	}
	var laneActive bool
	query := `SELECT EXISTS (
		SELECT 1 FROM tasks t
		WHERE (t.project_id = $1 OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = t.id AND tp.project_id = $1))
		  AND ($2 = '' OR t.id != $2)
		  AND t.title NOT LIKE 'Terminal · %'
		  AND ` + laneRule + `
 AND ((t.status NOT IN ('done', 'cancelled', 'failed', 'blocked', 'review', 'queued') AND (
			  EXISTS (SELECT 1 FROM task_attempts a WHERE a.task_id = t.id AND a.status = 'running')
			  OR EXISTS (SELECT 1 FROM task_launches l WHERE l.task_id = t.id AND l.state IN ('claimed', 'started') AND (l.lease_until IS NULL OR l.lease_until > NOW()))
		  )) OR ($3='code' AND ($2='' OR (t.created_at,t.id)<(SELECT created_at,id FROM tasks WHERE id=$2)) AND ` + WorkflowHandoffSQL("t") + `))
	)`
	err := s.db.QueryRowContext(ctx, query, projectID, excludeTaskID, normalizedLane).Scan(&laneActive)
	return laneActive, err
}
