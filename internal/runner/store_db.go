package runner

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/task"
)

type DBStore struct {
	db *sql.DB
}

func NewDBStore(db *sql.DB) *DBStore {
	return &DBStore{db: db}
}

func (s *DBStore) RegisterOrUpdateHeartbeat(ctx context.Context, info *RunnerInfo) error {
	now := time.Now().UTC()
	if info.CreatedAt.IsZero() {
		info.CreatedAt = now
	}
	info.UpdatedAt = now
	if info.LastHeartbeatAt.IsZero() {
		info.LastHeartbeatAt = now
	}
	if info.Status == "" {
		info.Status = StatusIdle
	}

	runtimeJSON, err := json.Marshal(info.RuntimeEvidence)
	if err != nil {
		return err
	}

	query := `
		INSERT INTO runners (
			id, name, hostname, status, last_heartbeat_at,
			current_task_id, current_attempt_id, cpu_percent, memory_used_bytes,
			memory_total_bytes, disk_used_bytes, disk_total_bytes, created_at, updated_at, runtime_evidence
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
		)
		ON CONFLICT (id) DO UPDATE SET
			hostname = EXCLUDED.hostname,
			status = EXCLUDED.status,
			last_heartbeat_at = EXCLUDED.last_heartbeat_at,
			current_task_id = EXCLUDED.current_task_id,
			current_attempt_id = EXCLUDED.current_attempt_id,
			cpu_percent = EXCLUDED.cpu_percent,
			memory_used_bytes = EXCLUDED.memory_used_bytes,
			memory_total_bytes = EXCLUDED.memory_total_bytes,
			disk_used_bytes = EXCLUDED.disk_used_bytes,
			disk_total_bytes = EXCLUDED.disk_total_bytes,
			updated_at = EXCLUDED.updated_at,
 runtime_evidence = EXCLUDED.runtime_evidence
	`
	var taskID, attemptID *string
	if info.CurrentTaskID != "" {
		taskID = &info.CurrentTaskID
	}
	if info.CurrentAttemptID != "" {
		attemptID = &info.CurrentAttemptID
	}

	_, err = s.db.ExecContext(ctx, query,
		info.ID,
		info.Name,
		info.Hostname,
		info.Status,
		info.LastHeartbeatAt,
		taskID,
		attemptID,
		info.CPUPercent,
		info.MemoryUsedBytes,
		info.MemoryTotalBytes,
		info.DiskUsedBytes,
		info.DiskTotalBytes,
		info.CreatedAt,
		info.UpdatedAt,
		string(runtimeJSON),
	)
	if err != nil {
		return fmt.Errorf("register/heartbeat runner: %w", err)
	}
	return nil
}

func (s *DBStore) GetRunner(ctx context.Context, id string) (*RunnerInfo, error) {
	query := `
		SELECT 
			id, name, hostname, status, last_heartbeat_at,
			COALESCE(current_task_id, ''), COALESCE(current_attempt_id, ''),
			cpu_percent, memory_used_bytes, memory_total_bytes, disk_used_bytes, disk_total_bytes,
			created_at, updated_at, runtime_evidence, claims_paused
		FROM runners
		WHERE id = $1
	`
	var r RunnerInfo
	var runtimeJSON []byte
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&r.ID,
		&r.Name,
		&r.Hostname,
		&r.Status,
		&r.LastHeartbeatAt,
		&r.CurrentTaskID,
		&r.CurrentAttemptID,
		&r.CPUPercent,
		&r.MemoryUsedBytes,
		&r.MemoryTotalBytes,
		&r.DiskUsedBytes,
		&r.DiskTotalBytes,
		&r.CreatedAt,
		&r.UpdatedAt,
		&runtimeJSON,
		&r.ClaimsPaused,
	)
	if err == sql.ErrNoRows {
		return nil, ErrRunnerNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get runner: %w", err)
	}
	if err := json.Unmarshal(runtimeJSON, &r.RuntimeEvidence); err != nil {
		return nil, fmt.Errorf("invalid runner runtime evidence: %w", err)
	}
	return &r, nil
}

func (s *DBStore) ListRunners(ctx context.Context) ([]*RunnerInfo, error) {
	query := `
		SELECT 
			id, name, hostname, status, last_heartbeat_at,
			COALESCE(current_task_id, ''), COALESCE(current_attempt_id, ''),
			cpu_percent, memory_used_bytes, memory_total_bytes, disk_used_bytes, disk_total_bytes,
			created_at, updated_at, runtime_evidence, claims_paused
		FROM runners
		ORDER BY id ASC
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list runners: %w", err)
	}
	defer rows.Close()

	var list []*RunnerInfo
	now := time.Now().UTC()
	for rows.Next() {
		var r RunnerInfo
		var runtimeJSON []byte
		if err := rows.Scan(
			&r.ID,
			&r.Name,
			&r.Hostname,
			&r.Status,
			&r.LastHeartbeatAt,
			&r.CurrentTaskID,
			&r.CurrentAttemptID,
			&r.CPUPercent,
			&r.MemoryUsedBytes,
			&r.MemoryTotalBytes,
			&r.DiskUsedBytes,
			&r.DiskTotalBytes,
			&r.CreatedAt,
			&r.UpdatedAt,
			&runtimeJSON,
			&r.ClaimsPaused,
		); err != nil {
			return nil, fmt.Errorf("scan runner: %w", err)
		}
		if err := json.Unmarshal(runtimeJSON, &r.RuntimeEvidence); err != nil {
			return nil, fmt.Errorf("invalid runner runtime evidence: %w", err)
		}
		if now.Sub(r.LastHeartbeatAt) > 30*time.Second {
			r.Status = StatusOffline
		}
		list = append(list, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runners: %w", err)
	}
	return list, nil
}

func (s *DBStore) ClaimNextQueuedAttempt(ctx context.Context, runnerID string, leaseDuration time.Duration, availableLanes ...[]string) (*task.TaskAttempt, *task.Task, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, nil, fmt.Errorf("begin claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Concurrent claims for one runner must observe the preceding lane claim.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, runnerClaimLockKey(runnerID)); err != nil {
		return nil, nil, fmt.Errorf("lock runner claim: %w", err)
	}

	var paused bool
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT claims_paused FROM runners WHERE id = $1), false)`, runnerID).Scan(&paused); err != nil {
		return nil, nil, fmt.Errorf("read runner claim state: %w", err)
	}
	if paused {
		return nil, nil, nil
	}

	// 1. Calculate active executions per lane for this runner. A running
	// read-only observation (verification / live inspection) borrows the task's
	// code category but never writes the repository, so it occupies a reader
	// slot instead of the exclusive code slot.
	var activeCode, activeOps, activeRead int
	err = tx.QueryRowContext(ctx, `
		SELECT 
			COALESCE(SUM(CASE WHEN `+task.HoldsCodeLaneSQL("t")+` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(t.execution_category, 'code') = 'ops' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(t.execution_category, 'code') = 'readonly'
				OR (COALESCE(t.execution_category, 'code') = 'code' AND `+task.TaskObservationRunningSQL("t")+`) THEN 1 ELSE 0 END), 0)
		FROM task_attempts a
		JOIN tasks t ON a.task_id = t.id
		WHERE a.runner_id = $1 AND a.status = 'running'
	`, runnerID).Scan(&activeCode, &activeOps, &activeRead)
	if err != nil {
		return nil, nil, fmt.Errorf("check runner active count: %w", err)
	}

	canClaimCode := activeCode < task.MaxCodeSlots()
	canClaimOps := activeOps == 0
	canClaimRead := activeRead < task.MaxObservationSlots()

	if len(availableLanes) > 0 && len(availableLanes[0]) > 0 {
		requested := make(map[string]bool)
		for _, l := range availableLanes[0] {
			requested[task.NormalizeExecutionCategory(l)] = true
		}
		canClaimCode = canClaimCode && requested[task.ExecutionCategoryCode]
		canClaimOps = canClaimOps && requested[task.ExecutionCategoryOps]
		canClaimRead = canClaimRead && requested[task.ExecutionCategoryReadOnly]
	}

	if !canClaimCode && !canClaimOps && !canClaimRead {
		return nil, nil, nil
	}

	// 2. Multi-lane claim query with separated git deployment lock, operational lock, and shared reader pool
	nativeReleaseFreeSQL := `NOT EXISTS (SELECT 1 FROM task_launches cand_rel WHERE cand_rel.attempt_id = a.id AND cand_rel.revision LIKE '%Cuan native-release intent%')
		AND NOT EXISTS (
			SELECT 1 FROM task_attempts active_rel_att
			JOIN tasks active_rel_t ON active_rel_att.task_id = active_rel_t.id
			JOIN task_launches active_rel_l ON active_rel_l.attempt_id = active_rel_att.id
			WHERE (active_rel_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_rel_t.id AND tp.project_id = t.project_id))
			  AND active_rel_att.status = 'running'
			  AND (active_rel_att.lease_expires_at IS NULL OR active_rel_att.lease_expires_at > NOW())
			  AND active_rel_l.revision LIKE '%Cuan native-release intent%'
		)`
	excludeExtAttemptSQL := func(alias string) string {
		return `($18 = '' OR ` + alias + `.runner_id IS DISTINCT FROM $18 OR NOT (` + nativeReleaseFreeSQL + `))`
	}
	excludeExtLaunchSQL := func(alias string) string {
		return `($18 = '' OR NOT EXISTS (SELECT 1 FROM task_attempts ext_a WHERE ext_a.id = ` + alias + `.attempt_id AND ext_a.runner_id = $18) OR NOT (` + nativeReleaseFreeSQL + `))`
	}
	query := `
		SELECT 
			a.id, a.task_id, a.runner_id, a.agent_name, a.status, a.exit_code, a.peak_rss_bytes,
			a.lease_expires_at, COALESCE(a.cancel_requested, false), a.canceled_at, a.interrupted_at,
			COALESCE(a.attempt_number, 1), a.started_at, a.finished_at, COALESCE(a.error_message, ''), a.created_at, a.queued_revision,
			t.id, t.project_id, t.title, t.instructions, t.status, t.priority, COALESCE(t.assigned_agent, 'agy'),
			COALESCE(t.branch_name, ''), COALESCE(t.pr_url, ''), COALESCE(t.pr_number, 0),
			COALESCE(t.commit_sha, ''), COALESCE(t.diff_summary, ''), COALESCE(t.test_summary, ''),
			t.created_at, t.updated_at, COALESCE(t.execution_category, 'code')
		FROM task_attempts a
		JOIN tasks t ON a.task_id = t.id
		WHERE a.status = 'queued'
 AND (NOT $14 OR (
     ($16 = '' OR t.project_id = $16)
     AND (
         (COALESCE(t.execution_category, 'code') = 'code' AND NOT ` + task.ReadOnlyAttemptSQL("a") + `)
         OR ($15 AND t.project_id = $16 AND EXISTS (
             SELECT 1 FROM task_launches transfer_l WHERE transfer_l.attempt_id = a.id AND ` + task.TransferableVerificationLaunchSQL("transfer_l") + `))
     )
 ))
 AND NOT (` + task.WorkflowHandoffBlocksSQL("t") + `)
 AND ($4 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan verification-only intent v1:%' AND l.revision LIKE '%"finalize_attempt_id":%'))
 AND ($5 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan live-result inspection v1:%'))
 AND ($6 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan live-result inspection v1:%' AND l.revision LIKE '%"previous_attempt_id":%'))
 AND ($7 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan live-result inspection v1:%' AND l.revision LIKE '%"purpose":"current_outcome"%'))
 AND ($8 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan live-result inspection v1:%' AND l.revision LIKE '%"revalidation_kind":"evidence"%'))
 AND ($10 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan verification-only intent v1:%' AND l.revision LIKE '%"recovery_cause":"php_preparation"%'))
 AND ($17 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan verification-only intent v1:%' AND l.revision LIKE '%"recovery_cause":"php_runtime"%'))
 AND ($9 OR NOT EXISTS(SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan native-release intent%'))
 -- Lane affinity below holds this project's lane for the preferred task only
 -- while that task has imminent runnable work. A preferred task whose next
 -- launch is future-dated (quota or stall backoff) and which has no queued
 -- attempt ready cannot use the lane, so holding it only idles the runner
 -- beside ready queued work (production: a quota-failed task held the lane
 -- for the full 15 minutes while another task waited claimable).
 AND ($11 = '' OR a.task_id = $11 OR NOT EXISTS (SELECT 1 FROM tasks pref_t WHERE pref_t.id = $11 AND COALESCE(pref_t.project_id, '') = COALESCE(t.project_id, '') AND COALESCE(pref_t.execution_category, 'code') = COALESCE(t.execution_category, 'code') AND pref_t.status NOT IN ('done', 'cancelled', 'canceled', 'failed', 'blocked') AND pref_t.updated_at > NOW() - INTERVAL '15 minutes' AND NOT EXISTS (SELECT 1 FROM task_launches pref_l WHERE pref_l.task_id = pref_t.id AND pref_l.state = 'queued' AND pref_l.available_at > NOW()) AND NOT EXISTS (SELECT 1 FROM task_attempts pref_a WHERE pref_a.task_id = pref_t.id AND pref_a.status = 'queued')))
		  AND (
		      ($1 = true AND COALESCE(t.execution_category, 'code') = 'code' AND NOT ` + task.ReadOnlyAttemptSQL("a") + `
                  AND ($12 = '' OR t.project_id IS DISTINCT FROM $12 OR COALESCE(a.attempt_number, 1) > 1
                       OR a.created_at <= $13
                       OR EXISTS (SELECT 1 FROM task_launches l WHERE l.attempt_id=a.id AND l.revision LIKE '%Cuan native-release intent%')))
		      OR ($2 = true AND COALESCE(t.execution_category, 'code') = 'ops')
		      OR ($3 = true AND (COALESCE(t.execution_category, 'code') = 'readonly' OR (COALESCE(t.execution_category, 'code') = 'code' AND ` + task.ReadOnlyAttemptSQL("a") + `)))
		  )
		  AND (
		      COALESCE(t.project_id, '') = ''
		      OR (
		          -- Schema migration exclusivity barrier: no active schema migration task in project
		          NOT EXISTS (
		              SELECT 1 FROM task_attempts active_att
		              JOIN tasks active_t ON active_att.task_id = active_t.id
		              WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                AND (active_att.status = 'running' AND (active_att.lease_expires_at IS NULL OR active_att.lease_expires_at > NOW()))
		                AND COALESCE(active_t.execution_category, 'code') = 'code'
		                AND active_t.title NOT LIKE 'Terminal · %'
		                AND (
		                    active_t.instructions ILIKE '%migration%' OR active_t.instructions ILIKE '%migrate%' OR active_t.title ILIKE '%migration%' OR active_t.title ILIKE '%migrate%'
		                )
		          )
		          -- If candidate task is a schema migration, no active task of any kind in project
		          AND (
		              COALESCE(t.execution_category, 'code') != 'code'
		              OR NOT (t.instructions ILIKE '%migration%' OR t.instructions ILIKE '%migrate%' OR t.title ILIKE '%migration%' OR t.title ILIKE '%migrate%')
		              OR (
		                  NOT EXISTS (
		                      SELECT 1 FROM task_attempts active_att
		                      JOIN tasks active_t ON active_att.task_id = active_t.id
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND (active_att.status = 'running' AND (active_att.lease_expires_at IS NULL OR active_att.lease_expires_at > NOW()))
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                  )
		                  AND NOT EXISTS (
		                      SELECT 1 FROM tasks active_t
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND active_t.id != t.id
		                        AND active_t.status IN ('doing', 'working')
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                        AND (
		                            EXISTS (SELECT 1 FROM task_attempts live_a WHERE live_a.task_id = active_t.id AND (live_a.status = 'running' AND (live_a.lease_expires_at IS NULL OR live_a.lease_expires_at > NOW())))
		                            OR EXISTS (SELECT 1 FROM task_launches live_l WHERE live_l.task_id = active_t.id AND live_l.state IN ('claimed', 'started') AND (live_l.lease_until IS NULL OR live_l.lease_until > NOW()))
		                        )
		                  )
		              )
		          )
		          -- Git deployment lock: a writable code execution waits for other
		          -- writable code executions. A read-only observation writes nothing,
		          -- so it never waits behind an implementation lock — it works from an
		          -- isolated snapshot and cannot corrupt another task's working tree.
		          AND (
		              COALESCE(t.execution_category, 'code') != 'code'
		              OR ` + task.ReadOnlyAttemptSQL("a") + `
		              -- External runners (e.g. InstaBox) execute in isolated remote workspaces
		              -- on their own task branch, so they may code in parallel with the local
		              -- runner as long as no schema migration or native release publish is active.
		              OR (
		                  ($14 = true OR ` + fmt.Sprintf("%t", task.MaxCodeSlots() > 1) + `)
		                  AND ` + nativeReleaseFreeSQL + `
		              )
		              OR (
		                  NOT EXISTS (
		                      SELECT 1 FROM task_attempts active_att
		                      JOIN tasks active_t ON active_att.task_id = active_t.id
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND (active_att.status = 'running' AND (active_att.lease_expires_at IS NULL OR active_att.lease_expires_at > NOW()))
		                        AND ` + task.HoldsCodeLaneSQL("active_t") + `
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                        AND ` + excludeExtAttemptSQL("active_att") + `
		                  )
		                  AND NOT EXISTS (
		                      SELECT 1 FROM tasks active_t
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND active_t.id != t.id
		                        AND active_t.status IN ('doing', 'working')
		                        AND ` + task.HoldsCodeLaneSQL("active_t") + `
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                        AND (
		                            EXISTS (SELECT 1 FROM task_attempts live_a WHERE live_a.task_id = active_t.id AND (live_a.status = 'running' AND (live_a.lease_expires_at IS NULL OR live_a.lease_expires_at > NOW())) AND ` + excludeExtAttemptSQL("live_a") + `)
		                            OR EXISTS (SELECT 1 FROM task_launches live_l WHERE live_l.task_id = active_t.id AND live_l.state IN ('claimed', 'started') AND (live_l.lease_until IS NULL OR live_l.lease_until > NOW()) AND ` + excludeExtLaunchSQL("live_l") + `)
		                        )
		                  )
		                  AND NOT EXISTS (
		                      SELECT 1 FROM task_launches active_tl
		                      JOIN tasks active_t ON active_tl.task_id = active_t.id
		                      WHERE active_tl.project_id = t.project_id
		                        AND active_tl.task_id != t.id
		                        AND active_t.status NOT IN ('done', 'cancelled', 'failed', 'blocked', 'review')
		                        AND ` + task.HoldsCodeLaneSQL("active_t") + `
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                        AND ` + excludeExtLaunchSQL("active_tl") + `
		                        AND (
		                            (active_tl.state = 'started' AND NOT EXISTS (
		                                SELECT 1 FROM task_attempts pending_att
		                                WHERE pending_att.id = active_tl.attempt_id
		                                  AND pending_att.task_id = active_tl.task_id
		                                  AND pending_att.status = 'queued'
		                            ))
		                            OR (active_tl.state = 'claimed' AND active_tl.lease_until > NOW())
		                        )
		                  )
		                  -- Full task affinity: a code task that is actually executing keeps
		                  -- the project's code lane until it reaches a terminal status. A
		                  -- task merely parked in review/doing with no live execution must
		                  -- NOT hold the lane: its updated_at is bumped by bookkeeping
		                  -- activities (phase-handoff retries, review sweeps), which
		                  -- perpetually re-armed the 15-minute window and starved every
		                  -- queued task in the project (observed: one review task blocked
		                  -- the whole queue for 30+ minutes at idle).
		                  AND NOT EXISTS (
		                      SELECT 1 FROM (
		                          SELECT active_t.id FROM tasks active_t
		                          WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                            AND ` + task.HoldsCodeLaneSQL("active_t") + `
		                            AND active_t.title NOT LIKE 'Terminal · %'
		                            AND active_t.status NOT IN ('backlog', 'todo', 'queued', 'done', 'cancelled', 'canceled', 'failed', 'blocked')
		                            AND (
		                                EXISTS (SELECT 1 FROM task_attempts affinity_att WHERE affinity_att.task_id = active_t.id AND (affinity_att.status = 'running' AND (affinity_att.lease_expires_at IS NULL OR affinity_att.lease_expires_at > NOW())) AND ` + excludeExtAttemptSQL("affinity_att") + `)
		                                OR EXISTS (SELECT 1 FROM task_launches affinity_l WHERE affinity_l.task_id = active_t.id AND affinity_l.state IN ('claimed', 'started') AND (affinity_l.lease_until IS NULL OR affinity_l.lease_until > NOW()) AND ` + excludeExtLaunchSQL("affinity_l") + `)
		                            )
		                          ORDER BY 
		                            CASE WHEN EXISTS (SELECT 1 FROM task_attempts WHERE task_id = active_t.id AND status = 'running') THEN 0 ELSE 1 END ASC,
		                            active_t.updated_at DESC
		                          LIMIT 1
		                      ) current_active_bundle
		                      WHERE current_active_bundle.id != t.id
		                  )
		              )
		          )
		          -- Operational lock: if candidate is ops, no other ops task active in project
		          AND (
		              COALESCE(t.execution_category, 'code') != 'ops'
		              OR (
		                  NOT EXISTS (
		                      SELECT 1 FROM task_attempts active_att
		                      JOIN tasks active_t ON active_att.task_id = active_t.id
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND (active_att.status = 'running' AND (active_att.lease_expires_at IS NULL OR active_att.lease_expires_at > NOW()))
		                        AND COALESCE(active_t.execution_category, 'code') = 'ops'
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                  )
		                  AND NOT EXISTS (
		                      SELECT 1 FROM tasks active_t
		                      WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                        AND active_t.id != t.id
		                        AND active_t.status IN ('doing', 'working')
		                        AND COALESCE(active_t.execution_category, 'code') = 'ops'
		                        AND active_t.title NOT LIKE 'Terminal · %'
		                  )
		                  -- Full task affinity for ops:
		                  AND NOT EXISTS (
		                      SELECT 1 FROM (
		                          SELECT active_t.id FROM tasks active_t
		                          WHERE (active_t.project_id = t.project_id OR EXISTS (SELECT 1 FROM task_projects tp WHERE tp.task_id = active_t.id AND tp.project_id = t.project_id))
		                            AND COALESCE(active_t.execution_category, 'code') = 'ops'
		                            AND active_t.title NOT LIKE 'Terminal · %'
		                            AND active_t.status NOT IN ('backlog', 'todo', 'queued', 'done', 'cancelled', 'canceled', 'failed', 'blocked')
		                            AND active_t.updated_at > NOW() - INTERVAL '15 minutes'
		                          ORDER BY 
		                            CASE WHEN EXISTS (SELECT 1 FROM task_attempts WHERE task_id = active_t.id AND status = 'running') THEN 0 ELSE 1 END ASC,
		                            active_t.updated_at DESC
		                          LIMIT 1
		                      ) current_active_bundle
		                      WHERE current_active_bundle.id != t.id
		                  )
		              )
		          )
		      )
		  )
		ORDER BY
			CASE WHEN $11 != '' AND a.task_id = $11 THEN 0 ELSE 1 END ASC,
			(CASE WHEN COALESCE(a.attempt_number, 1) > 1
				THEN a.created_at - INTERVAL '` + continuationPriorityIntervalSQL() + `'
				ELSE a.created_at END) ASC,
			a.created_at ASC
		LIMIT 1
		FOR UPDATE OF a SKIP LOCKED
	`

	preferredTaskID, _ := ctx.Value(preferredTaskClaimKey{}).(string)
	grace, _ := ctx.Value(codeClaimGraceKey{}).(codeClaimGrace)
	transport, external := ctx.Value(verificationTransportClaimKey{}).(externalVerification)
	preferredExternalRunner, _ := ctx.Value(preferredExternalRunnerKey{}).(string)
	var att task.TaskAttempt
	var t task.Task
	err = tx.QueryRowContext(ctx, query, canClaimCode, canClaimOps, canClaimRead, ctx.Value(verificationFinalizationClaimKey{}) == true, ctx.Value(liveInspectionClaimKey{}) == true, ctx.Value(liveInspectionRecoveryClaimKey{}) == true, ctx.Value(currentOutcomeClaimKey{}) == true, ctx.Value(evidenceRevalidationClaimKey{}) == true, ctx.Value(nativeReleaseClaimKey{}) == true, ctx.Value(dependencyPreparationClaimKey{}) == true, preferredTaskID, grace.project, grace.cutoff, external, transport.supported, transport.projectID, ctx.Value(managedPHPClaimKey{}) == true, preferredExternalRunner).Scan(
		&att.ID,
		&att.TaskID,
		&att.RunnerID,
		&att.AgentName,
		&att.Status,
		&att.ExitCode,
		&att.PeakRSSBytes,
		&att.LeaseExpiresAt,
		&att.CancelRequested,
		&att.CanceledAt,
		&att.InterruptedAt,
		&att.AttemptNumber,
		&att.StartedAt,
		&att.FinishedAt,
		&att.ErrorMessage,
		&att.CreatedAt,
		&att.QueuedRevision,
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
		&t.UpdatedAt,
		&t.ExecutionCategory,
	)
	if err == sql.ErrNoRows {
		// No queued attempt available
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("query queued attempt: %w", err)
	}
	if t.ProjectID != "" {
		// A queued launch is not a project lock. Serialize the transition to
		// running, then recheck eligibility with a fresh READ COMMITTED snapshot.
		var locked bool
		if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, "cuan-project-claim:"+t.ProjectID).Scan(&locked); err != nil {
			return nil, nil, fmt.Errorf("lock project claim: %w", err)
		}
		if !locked {
			return nil, nil, nil
		}
		check := strings.Replace(query, "ORDER BY", "AND a.id=$19 ORDER BY", 1)
		check = "SELECT EXISTS(SELECT 1 FROM (" + check + ") eligible)"
		var eligible bool
		if err := tx.QueryRowContext(ctx, check, canClaimCode, canClaimOps, canClaimRead, ctx.Value(verificationFinalizationClaimKey{}) == true, ctx.Value(liveInspectionClaimKey{}) == true, ctx.Value(liveInspectionRecoveryClaimKey{}) == true, ctx.Value(currentOutcomeClaimKey{}) == true, ctx.Value(evidenceRevalidationClaimKey{}) == true, ctx.Value(nativeReleaseClaimKey{}) == true, ctx.Value(dependencyPreparationClaimKey{}) == true, preferredTaskID, grace.project, grace.cutoff, external, transport.supported, transport.projectID, ctx.Value(managedPHPClaimKey{}) == true, preferredExternalRunner, att.ID).Scan(&eligible); err != nil {
			return nil, nil, fmt.Errorf("recheck project claim: %w", err)
		}
		if !eligible {
			return nil, nil, nil
		}
	}

	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)
	var revision string
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM task_launches WHERE attempt_id=$1`, att.ID).Scan(&revision); err != nil && err != sql.ErrNoRows {
		return nil, nil, fmt.Errorf("read claimed execution policy: %w", err)
	}
	deadline := claimExecutionDeadline(&t, &att, now, revision)

	// Update task_attempts
	updateAttemptQuery := `
		UPDATE task_attempts SET
			status = 'running',
			runner_id = $2,
			started_at = $3,
			lease_expires_at = $4, execution_deadline = $5
		WHERE id = $1
	`
	if _, err := tx.ExecContext(ctx, updateAttemptQuery, att.ID, runnerID, now, leaseExpires, deadline); err != nil {
		return nil, nil, fmt.Errorf("update attempt to running: %w", err)
	}
	att.Status = task.AttemptStatusRunning
	att.RunnerID = runnerID
	att.StartedAt = &now
	att.LeaseExpiresAt = &leaseExpires
	att.ExecutionDeadline = &deadline

	// Update task status to doing
	updateTaskQuery := `UPDATE tasks SET status = 'doing', updated_at = $2 WHERE id = $1`
	if _, err := tx.ExecContext(ctx, updateTaskQuery, t.ID, now); err != nil {
		return nil, nil, fmt.Errorf("update task status: %w", err)
	}
	t.Status = task.TaskStatusDoing
	t.UpdatedAt = now

	// Update runner status to busy
	updateRunnerQuery := `
		UPDATE runners SET
			status = 'busy',
			current_task_id = $2,
			current_attempt_id = $3,
			last_heartbeat_at = $4,
			updated_at = $4
		WHERE id = $1
	`
	_, _ = tx.ExecContext(ctx, updateRunnerQuery, runnerID, t.ID, att.ID, now)

	// Log task activity
	actID := generateRandomID("act")
	actQuery := `
		INSERT INTO task_activities (
			id, task_id, attempt_id, activity_type, author, old_status, new_status, message, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9
		)
	`
	_, _ = tx.ExecContext(ctx, actQuery,
		actID,
		t.ID,
		att.ID,
		task.ActivityTypeAttempt,
		runnerID,
		task.AttemptStatusQueued,
		task.AttemptStatusRunning,
		fmt.Sprintf("Attempt %s diklaim secara eksklusif oleh %s.", att.ID, runnerID),
		now,
	)

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit claim tx: %w", err)
	}

	return &att, &t, nil
}

func (s *DBStore) RenewLease(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration) (bool, error) {
	var cancel bool
	err := s.db.QueryRowContext(ctx,
		`UPDATE task_attempts SET lease_expires_at=CASE WHEN cancel_requested THEN lease_expires_at ELSE NOW()+($3 * INTERVAL '1 second') END WHERE id=$1 AND runner_id=$2 AND status='running' AND lease_expires_at>NOW() RETURNING COALESCE(cancel_requested,false)`,
		attemptID, runnerID, leaseDuration.Seconds()).Scan(&cancel)
	if err == sql.ErrNoRows {
		return false, task.ErrAttemptFinal
	}
	if err != nil {
		return false, err
	}
	return cancel, nil
}

func (s *DBStore) RenewLeaseWithActivity(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration, activeProgress bool, deadlineExtension, maxCeiling time.Duration) (bool, *time.Time, error) {
	if !activeProgress || deadlineExtension <= 0 {
		cancel, err := s.RenewLease(ctx, attemptID, runnerID, leaseDuration)
		return cancel, nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()

	var (
		cancel            bool
		executionDeadline *time.Time
		startedAt         *time.Time
		createdAt         time.Time
	)
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(cancel_requested,false), execution_deadline, started_at, created_at
		 FROM task_attempts
		 WHERE id=$1 AND runner_id=$2 AND status='running' AND lease_expires_at>NOW()
		 FOR UPDATE`,
		attemptID, runnerID).Scan(&cancel, &executionDeadline, &startedAt, &createdAt)
	if err == sql.ErrNoRows {
		return false, nil, task.ErrAttemptFinal
	}
	if err != nil {
		return false, nil, err
	}
	if cancel {
		return true, nil, nil
	}

	now := time.Now().UTC()
	leaseExpires := now.Add(leaseDuration)
	anchor := createdAt
	if startedAt != nil && !startedAt.IsZero() {
		anchor = *startedAt
	}
	if anchor.IsZero() {
		anchor = now
	}
	candidate := now.Add(deadlineExtension)
	if maxCeiling > 0 {
		hardCap := anchor.Add(maxCeiling)
		if executionDeadline != nil && executionDeadline.After(hardCap) {
			hardCap = *executionDeadline
		}
		if candidate.After(hardCap) {
			candidate = hardCap
		}
	}

	var extended *time.Time
	newDeadline := executionDeadline
	if executionDeadline == nil || candidate.After(*executionDeadline) {
		newDeadline = &candidate
		cp := candidate
		extended = &cp
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE task_attempts SET lease_expires_at=$2, execution_deadline=$3 WHERE id=$1`,
		attemptID, leaseExpires, newDeadline); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return false, extended, nil
}

func (s *DBStore) MarkInterruptedLeases(ctx context.Context) ([]*task.TaskAttempt, error) {
	now := time.Now().UTC()
	query := `
		SELECT 
			id, task_id, runner_id, agent_name, status, exit_code, peak_rss_bytes,
			lease_expires_at, cancel_requested, canceled_at, interrupted_at,
			attempt_number, started_at, finished_at, error_message, created_at
		FROM task_attempts
		WHERE status = 'running' AND lease_expires_at < $1
	`
	rows, err := s.db.QueryContext(ctx, query, now)
	if err != nil {
		return nil, fmt.Errorf("query expired attempts: %w", err)
	}
	defer rows.Close()

	var expired []*task.TaskAttempt
	for rows.Next() {
		var a task.TaskAttempt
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
			&a.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan expired attempt: %w", err)
		}
		expired = append(expired, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired attempts: %w", err)
	}

	rows.Close()
	exitCode := 137
	errMsg := "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun."

	for _, a := range expired {
		tasks := task.NewDBStore(s.db)
		if saved, err := tasks.GetTask(ctx, a.TaskID); err == nil && saved.Status == task.TaskStatusDone {
			retired, err := tasks.RetireExpiredAcceptedAttempt(ctx, a.ID, a.RunnerID)
			if err != nil {
				return nil, err
			}
			if retired {
				a.Status = task.AttemptStatusInterrupted
				a.ErrorMessage = task.AcceptedTaskLeaseCleanup
				a.FinishedAt = &now
				a.InterruptedAt = &now
			}
			continue
		}
		a.Status = task.AttemptStatusInterrupted
		a.FinishedAt = &now
		a.InterruptedAt = &now
		a.ExitCode = &exitCode
		a.ErrorMessage = errMsg

		t, err := tasks.GetTask(ctx, a.TaskID)
		if err != nil {
			continue
		}
		expected := t.UpdatedAt
		nextStatus := task.TaskStatusBlocked
		if latestLaunch, lErr := tasks.LatestLaunch(ctx, a.TaskID); lErr == nil && latestLaunch != nil && latestLaunch.State == "queued" && latestLaunch.InstructionsHash == task.LaunchInstructionsHash(t.Instructions) {
			nextStatus = task.TaskStatusQueued
		}
		t.Status = nextStatus
		t.UpdatedAt = now
		if err = tasks.CompleteExecution(ctx, a, t, nil, expected, a.RunnerID, false); err != nil {
			continue
		}

		// Clean up only active launch leases; preserve newer queued launches (e.g. owner revisions).
		_ = tasks.StopActiveLaunches(ctx, a.TaskID, "stopped")

		// Set runner to offline
		_, _ = s.db.ExecContext(ctx, "UPDATE runners SET status = 'offline', current_attempt_id = NULL, current_task_id = NULL, updated_at = $2 WHERE id = $1 AND current_attempt_id=$3", a.RunnerID, now, a.ID)

		// Record activity
		actID := generateRandomID("act")
		_, _ = s.db.ExecContext(ctx, `
			INSERT INTO task_activities (
				id, task_id, attempt_id, activity_type, author, old_status, new_status, message, created_at
			) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9
			)
		`, actID, a.TaskID, a.ID, task.ActivityTypeInterrupted, "system", task.AttemptStatusRunning, task.AttemptStatusInterrupted,
			fmt.Sprintf("Attempt %s interrupted (lease expired). Task is in status '%s'.", a.ID, t.Status), now)
	}

	return expired, nil
}

func generateRandomID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

// ReleaseAssignment cannot clear a newer claim made while completion was saved.
func (s *DBStore) ReleaseAssignment(ctx context.Context, runnerID, attemptID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runners SET status='idle',current_task_id=NULL,current_attempt_id=NULL,updated_at=NOW() WHERE id=$1 AND current_attempt_id=$2`, runnerID, attemptID)
	return err
}
