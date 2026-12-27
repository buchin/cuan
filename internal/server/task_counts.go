package server

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// taskCounts is a lightweight read model. Total includes canceled work for existing
// counters; completion progress uses Total-Canceled, and only accepted done work.
type taskCounts struct {
	Total, Active, Queued, Done, Failed, Review, Canceled int
	LatestUpdatedAt                                       time.Time
	ActiveSubstage                                        string
}
type scopedTaskCounts struct{ Rooms, Projects map[string]taskCounts }

func (s *Server) invalidateTaskCounts() {
	s.taskCountsMu.Lock()
	s.taskCountsExpires = time.Time{}
	s.taskCountsCached = scopedTaskCounts{}
	s.taskCountsMu.Unlock()
}

func (s *Server) readTaskCounts(ctx context.Context) (scopedTaskCounts, error) {
	if s.taskCountsTTL > 0 {
		now := time.Now()
		s.taskCountsMu.RLock()
		if now.Before(s.taskCountsExpires) {
			cached := s.taskCountsCached
			s.taskCountsMu.RUnlock()
			return cached, nil
		}
		s.taskCountsMu.RUnlock()
	}

	result, err := s.queryTaskCounts(ctx)
	if err != nil {
		return result, err
	}

	if s.taskCountsTTL > 0 {
		s.taskCountsMu.Lock()
		s.taskCountsCached = result
		s.taskCountsExpires = time.Now().Add(s.taskCountsTTL)
		s.taskCountsMu.Unlock()
	}
	return result, nil
}

// readProjectTaskProgress returns the task progress for a specific project.
// If valid cached task counts are present, it avoids any DB queries.
// Otherwise, it performs a targeted single-project aggregate query rather than a full DB scan.
func (s *Server) readProjectTaskProgress(ctx context.Context, projectID string) (*project.TaskProgress, error) {
	if projectID == "" {
		return &project.TaskProgress{}, nil
	}
	s.taskCountsMu.RLock()
	if time.Now().Before(s.taskCountsExpires) {
		if c, ok := s.taskCountsCached.Projects[projectID]; ok {
			s.taskCountsMu.RUnlock()
			return &project.TaskProgress{
				Total:    c.Total - c.Canceled,
				Done:     c.Done,
				Active:   c.Active,
				Queued:   c.Queued,
				Review:   c.Review,
				Blocked:  c.Failed,
				Canceled: c.Canceled,
			}, nil
		}
	}
	s.taskCountsMu.RUnlock()

	if s.db != nil {
		var total, active, queued, done, failed, review, canceled int
		err := s.db.QueryRowContext(ctx, singleProjectTaskCountsSQL, projectID).Scan(
			&total, &active, &queued, &done, &failed, &review, &canceled,
		)
		if err != nil {
			return nil, err
		}
		c := taskCounts{
			Total:    total,
			Active:   active,
			Queued:   queued,
			Done:     done,
			Failed:   failed,
			Review:   review,
			Canceled: canceled,
		}
		if s.taskCountsTTL > 0 {
			s.taskCountsMu.Lock()
			// Only augment an already-valid full snapshot. Writing a lone project
			// entry into an expired/empty cache would make readTaskCounts serve a
			// partial map (missing every other project and room), which the inbox
			// then classifies as "no tasks" and floods the discussion tab.
			if time.Now().Before(s.taskCountsExpires) {
				if s.taskCountsCached.Projects == nil {
					s.taskCountsCached.Projects = make(map[string]taskCounts)
				}
				s.taskCountsCached.Projects[projectID] = c
			}
			s.taskCountsMu.Unlock()
		}
		return &project.TaskProgress{
			Total:    total - canceled,
			Done:     done,
			Active:   active,
			Queued:   queued,
			Review:   review,
			Blocked:  failed,
			Canceled: canceled,
		}, nil
	}

	counts, err := s.readTaskCounts(ctx)
	if err != nil {
		return nil, err
	}
	c := counts.Projects[projectID]
	return &project.TaskProgress{
		Total:    c.Total - c.Canceled,
		Done:     c.Done,
		Active:   c.Active,
		Queued:   c.Queued,
		Review:   c.Review,
		Blocked:  c.Failed,
		Canceled: c.Canceled,
	}, nil
}

// readRoomTaskCounts returns the task progress counts for a specific conversation room.
// If valid cached task counts are present, it avoids any DB queries.
// Otherwise, it performs a targeted single-room aggregate query rather than a full DB scan.
func (s *Server) readRoomTaskCounts(ctx context.Context, roomID string) (taskCounts, error) {
	if roomID == "" {
		return taskCounts{}, nil
	}
	s.taskCountsMu.RLock()
	if time.Now().Before(s.taskCountsExpires) {
		if c, ok := s.taskCountsCached.Rooms[roomID]; ok {
			s.taskCountsMu.RUnlock()
			return c, nil
		}
	}
	s.taskCountsMu.RUnlock()

	if s.db != nil {
		var c taskCounts
		var latestUpdatedAt sql.NullTime
		err := s.db.QueryRowContext(ctx, singleRoomTaskCountsSQL, roomID).Scan(
			&c.Total, &c.Active, &c.Queued, &c.Done, &c.Failed, &c.Review, &c.Canceled, &latestUpdatedAt,
		)
		if err != nil {
			return taskCounts{}, err
		}
		if latestUpdatedAt.Valid {
			c.LatestUpdatedAt = latestUpdatedAt.Time
		}
		if s.taskCountsTTL > 0 {
			s.taskCountsMu.Lock()
			// Only augment an already-valid full snapshot; a lone room entry must
			// never turn an expired cache into a "valid" partial one.
			if time.Now().Before(s.taskCountsExpires) {
				if s.taskCountsCached.Rooms == nil {
					s.taskCountsCached.Rooms = make(map[string]taskCounts)
				}
				s.taskCountsCached.Rooms[roomID] = c
			}
			s.taskCountsMu.Unlock()
		}
		return c, nil
	}

	counts, err := s.readTaskCounts(ctx)
	if err != nil {
		return taskCounts{}, err
	}
	return counts.Rooms[roomID], nil
}

const singleRoomTaskCountsSQL = `
WITH room_task_ids AS (
 SELECT id FROM tasks WHERE source_room_id::text = $1
 UNION
 SELECT id::text AS id FROM project_tasks WHERE room_id::text = $1
),
latest_attempts AS (
 SELECT DISTINCT ON (a.task_id) a.id, a.task_id, a.status
 FROM task_attempts a
 JOIN room_task_ids rti ON rti.id = a.task_id
 ORDER BY a.task_id, a.created_at DESC, a.id DESC
),
latest_launches AS (
 SELECT DISTINCT ON (l.task_id) l.task_id, l.state
 FROM task_launches l
 JOIN room_task_ids rti ON rti.id = l.task_id
 LEFT JOIN latest_attempts a ON a.task_id = l.task_id AND a.id = l.attempt_id AND a.status IN ('queued','running')
 ORDER BY l.task_id, (a.id IS NOT NULL) DESC, l.created_at DESC, l.id DESC
),
canonical AS (
 SELECT t.id,
 ` + task.EffectiveStatusSQL + ` AS status,
 t.updated_at
 FROM tasks t
 JOIN room_task_ids rti ON rti.id = t.id
 LEFT JOIN latest_attempts a ON a.task_id = t.id
 LEFT JOIN latest_launches l ON l.task_id = t.id
 UNION ALL
 SELECT p.id::text, lower(btrim(p.status)), p.updated_at FROM project_tasks p
 WHERE p.room_id::text = $1 AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.id = p.id::text)
)
SELECT COUNT(*),
 COUNT(*) FILTER (WHERE status IN ('doing','in_progress','running','working')),
 COUNT(*) FILTER (WHERE status IN ('queued','pending')),
 COUNT(*) FILTER (WHERE status = 'done'),
 COUNT(*) FILTER (WHERE status IN ('blocked','failed')),
 COUNT(*) FILTER (WHERE status = 'review'),
 COUNT(*) FILTER (WHERE status IN ('canceled','cancelled')),
 MAX(updated_at)
FROM canonical`

const singleProjectTaskCountsSQL = `
WITH project_task_ids AS (
 SELECT id FROM tasks WHERE project_id = $1
 UNION
 SELECT task_id AS id FROM task_projects WHERE project_id = $1
 UNION
 SELECT id::text AS id FROM project_tasks WHERE project_id = $1
),
latest_attempts AS (
 SELECT DISTINCT ON (a.task_id) a.id, a.task_id, a.status
 FROM task_attempts a
 JOIN project_task_ids pti ON pti.id = a.task_id
 ORDER BY a.task_id, a.created_at DESC, a.id DESC
),
latest_launches AS (
 SELECT DISTINCT ON (l.task_id) l.task_id, l.state
 FROM task_launches l
 JOIN project_task_ids pti ON pti.id = l.task_id
 LEFT JOIN latest_attempts a ON a.task_id = l.task_id AND a.id = l.attempt_id AND a.status IN ('queued','running')
 ORDER BY l.task_id, (a.id IS NOT NULL) DESC, l.created_at DESC, l.id DESC
),
canonical AS (
 SELECT t.id,
 ` + task.EffectiveStatusSQL + ` AS status
 FROM tasks t
 JOIN project_task_ids pti ON pti.id = t.id
 LEFT JOIN latest_attempts a ON a.task_id = t.id
 LEFT JOIN latest_launches l ON l.task_id = t.id
 UNION ALL
 SELECT p.id::text, lower(btrim(p.status)) FROM project_tasks p
 WHERE p.project_id = $1 AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.id = p.id::text)
)
SELECT COUNT(*),
 COUNT(*) FILTER (WHERE status IN ('doing','in_progress','running','working')),
 COUNT(*) FILTER (WHERE status IN ('queued','pending')),
 COUNT(*) FILTER (WHERE status = 'done'),
 COUNT(*) FILTER (WHERE status IN ('blocked','failed')),
 COUNT(*) FILTER (WHERE status = 'review'),
 COUNT(*) FILTER (WHERE status IN ('canceled','cancelled'))
FROM canonical`

// One grouped query, independent of task-list pagination. Never reads instructions,
// outputs or logs. Only the latest attempt/launch status is read; modern records
// supersede mirrored old rows, including canceled work saved in review.
// Computed via set-based aggregation CTEs instead of N+1 lateral loops per task.
const taskCountsSQL = `
WITH latest_attempts AS (
 SELECT DISTINCT ON (task_id) id, task_id, status
 FROM task_attempts
 ORDER BY task_id, created_at DESC, id DESC
),
active_verification_attempts AS (
 SELECT DISTINCT ON (a.id) a.id AS attempt_id,
  (g.line LIKE '%"stage":"` + task.ExecutionStageProjectVerification + `"%' AND g.line LIKE '%"state":"` + task.ExecutionStageStarted + `"%') AS in_project_verification
 FROM latest_attempts a
 JOIN agent_logs g
   ON g.attempt_id = a.id
  AND g.stream = 'system'
  AND g.line LIKE '{"event":"` + task.ExecutionStageEvent + `"%'
 WHERE a.status = 'running'
 ORDER BY a.id, g.id DESC
),
latest_launches AS (
 SELECT DISTINCT ON (l.task_id) l.task_id, l.state, COALESCE(l.revision, '') AS revision
 FROM task_launches l
 LEFT JOIN latest_attempts a ON a.task_id = l.task_id AND a.id = l.attempt_id AND a.status IN ('queued','running')
 ORDER BY l.task_id, (a.id IS NOT NULL) DESC, l.created_at DESC, l.id DESC
),
canonical AS (
 SELECT t.id, t.project_id, t.source_room_id::text AS room_id,
 ` + task.EffectiveStatusSQL + ` AS status,
 t.updated_at,
 CASE
  WHEN ` + task.EffectiveStatusSQL + ` IN ('doing','in_progress','running','working') AND POSITION('` + task.NativeReleaseIntentMarker + `' IN COALESCE(l.revision,'')) > 0 THEN 'Deploying'
  WHEN ` + task.EffectiveStatusSQL + ` IN ('doing','in_progress','running','working') AND (POSITION('` + task.VerificationIntentMarker + `' IN COALESCE(l.revision,'')) > 0 OR POSITION('` + task.LiveInspectionMarker + `' IN COALESCE(l.revision,'')) > 0 OR COALESCE(v.in_project_verification, false)) THEN 'Checking result'
  WHEN ` + task.EffectiveStatusSQL + ` IN ('queued','pending') AND POSITION('` + task.NativeReleaseIntentMarker + `' IN COALESCE(l.revision,'')) > 0 THEN 'Waiting to deploy'
  WHEN ` + task.EffectiveStatusSQL + ` IN ('queued','pending') AND (POSITION('` + task.VerificationIntentMarker + `' IN COALESCE(l.revision,'')) > 0 OR POSITION('` + task.LiveInspectionMarker + `' IN COALESCE(l.revision,'')) > 0) THEN 'Waiting for checks'
  ELSE ''
 END AS active_substage
 FROM tasks t
 LEFT JOIN latest_attempts a ON a.task_id = t.id
 LEFT JOIN active_verification_attempts v ON v.attempt_id = a.id
 LEFT JOIN latest_launches l ON l.task_id = t.id
 UNION ALL
 SELECT p.id::text, p.project_id, p.room_id::text, lower(btrim(p.status)), p.updated_at, '' FROM project_tasks p
 WHERE NOT EXISTS (SELECT 1 FROM tasks t WHERE t.id = p.id::text)
), scopes AS (
 SELECT 'room' AS scope, room_id AS scope_id, id, status, updated_at, active_substage FROM canonical WHERE COALESCE(room_id,'') <> ''
 UNION
 SELECT 'project', project_id, id, status, updated_at, active_substage FROM canonical WHERE COALESCE(project_id,'') <> ''
 UNION
 SELECT 'project', p.project_id, c.id, c.status, c.updated_at, c.active_substage FROM canonical c JOIN task_projects p ON p.task_id = c.id
)
SELECT scope, scope_id, COUNT(*),
 COUNT(*) FILTER (WHERE status IN ('doing','in_progress','running','working')),
 COUNT(*) FILTER (WHERE status IN ('queued','pending')),
 COUNT(*) FILTER (WHERE status = 'done'),
 COUNT(*) FILTER (WHERE status IN ('blocked','failed')),
 COUNT(*) FILTER (WHERE status = 'review'),
 COUNT(*) FILTER (WHERE status IN ('canceled','cancelled')),
 MAX(updated_at),
 COALESCE(CASE
  WHEN BOOL_OR(active_substage = 'Deploying') THEN 'Deploying'
  WHEN BOOL_OR(active_substage = 'Checking result') THEN 'Checking result'
  WHEN BOOL_OR(active_substage = 'Waiting to deploy') THEN 'Waiting to deploy'
  WHEN BOOL_OR(active_substage = 'Waiting for checks') THEN 'Waiting for checks'
  ELSE ''
 END, '')
FROM scopes GROUP BY scope, scope_id`

func (s *Server) queryTaskCounts(ctx context.Context) (scopedTaskCounts, error) {
	result := scopedTaskCounts{Rooms: map[string]taskCounts{}, Projects: map[string]taskCounts{}}
	if s.db != nil {
		rows, err := s.db.QueryContext(ctx, taskCountsSQL)
		if err != nil {
			return result, err
		}
		defer rows.Close()
		for rows.Next() {
			var scope, id string
			var count taskCounts
			var latestUpdatedAt sql.NullTime
			if err := rows.Scan(&scope, &id, &count.Total, &count.Active, &count.Queued, &count.Done, &count.Failed, &count.Review, &count.Canceled, &latestUpdatedAt, &count.ActiveSubstage); err != nil {
				return result, err
			}
			if latestUpdatedAt.Valid {
				count.LatestUpdatedAt = latestUpdatedAt.Time
			}
			if scope == "room" {
				result.Rooms[id] = count
			} else {
				result.Projects[id] = count
			}
		}
		return result, rows.Err()
	}
	// In-memory mode follows the same precedence, including old room/project tasks.
	type item struct {
		room, status, substage string
		projects               []string
		updatedAt              time.Time
	}
	items := map[string]item{}
	if s.projectStudioRepo != nil {
		old, err := s.projectStudioRepo.ListTasks(ctx, db.ProjectTaskFilter{})
		if err != nil {
			return result, err
		}
		for _, t := range old {
			room := ""
			if t.RoomID != nil {
				room = *t.RoomID
			}
			items[t.ID] = item{room, t.Status, "", append(append([]string{}, t.ProjectIDs...), t.ProjectID), t.UpdatedAt}
		}
	}
	if s.taskSvc != nil {
		tasks, err := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{})
		if err != nil {
			return result, err
		}
		launches := map[string]*task.LaunchInfo{}
		reader, batched := s.taskSvc.Store().(interface {
			LatestLaunchInfos(context.Context, []string) (map[string]*task.LaunchInfo, error)
		})
		if batched {
			ids := make([]string, 0, len(tasks))
			for _, t := range tasks {
				ids = append(ids, t.ID)
			}
			launches, err = reader.LatestLaunchInfos(ctx, ids)
			if err != nil {
				return result, err
			}
		}
		for _, t := range tasks {
			attempt, _ := s.taskSvc.Store().GetLatestAttempt(ctx, t.ID)
			launch := launches[t.ID]
			launchKind := ""
			if !batched {
				if raw, _ := s.taskSvc.LatestLaunch(ctx, t.ID); raw != nil {
					launch = &task.LaunchInfo{State: raw.State}
					launchKind = task.LaunchPresentationKind(raw.Revision)
				}
			} else if launch != nil {
				launchKind = launch.Kind
			}
			attemptStatus, attemptKind, launchState := "", "", ""
			if attempt != nil {
				attemptStatus = attempt.Status
				attemptKind = attempt.Kind
			}
			if launch != nil {
				launchState = launch.State
			}
			if attemptKind == "" {
				attemptKind = launchKind
			}
			eff := taskCountStatus(t.Status, attemptStatus, launchState)
			if attempt != nil && attempt.Status == task.AttemptStatusRunning && attemptKind != "native_release" && attemptKind != "verification" && attemptKind != "inspection" {
				if reader, ok := s.taskSvc.Store().(task.ActiveProjectVerificationReader); ok {
					if active, err := reader.ActiveProjectVerificationAttempts(ctx, []string{attempt.ID}); err == nil && active[attempt.ID] {
						attemptKind = "verification"
					}
				}
			}
			items[t.ID] = item{t.SourceRoomID, eff, taskActiveSubstage(eff, attemptKind, launchKind), append(append([]string{}, t.ProjectIDs...), t.ProjectID), t.UpdatedAt}
		}
	}
	for _, t := range items {
		if t.room != "" {
			c := addTaskCount(result.Rooms[t.room], t.status, t.updatedAt)
			c.ActiveSubstage = higherPrioritySubstage(c.ActiveSubstage, t.substage)
			result.Rooms[t.room] = c
		}
		seen := map[string]bool{}
		for _, id := range t.projects {
			if id != "" && !seen[id] {
				c := addTaskCount(result.Projects[id], t.status, t.updatedAt)
				c.ActiveSubstage = higherPrioritySubstage(c.ActiveSubstage, t.substage)
				result.Projects[id] = c
				seen[id] = true
			}
		}
	}
	return result, nil
}

func taskActiveSubstage(effectiveStatus, attemptKind, launchKind string) string {
	switch strings.ToLower(strings.TrimSpace(effectiveStatus)) {
	case "doing", "in_progress", "running", "working":
		switch attemptKind {
		case "native_release":
			return "Deploying"
		case "verification", "inspection":
			return "Checking result"
		}
	case "queued", "pending":
		switch launchKind {
		case "native_release":
			return "Waiting to deploy"
		case "verification", "inspection":
			return "Waiting for checks"
		}
	}
	return ""
}

func higherPrioritySubstage(a, b string) string {
	rank := func(s string) int {
		switch s {
		case "Deploying":
			return 4
		case "Checking result":
			return 3
		case "Waiting to deploy":
			return 2
		case "Waiting for checks":
			return 1
		default:
			return 0
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func addTaskCount(c taskCounts, status string, updatedAt time.Time) taskCounts {
	c.Total++
	if updatedAt.After(c.LatestUpdatedAt) {
		c.LatestUpdatedAt = updatedAt
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done":
		c.Done++
	case "doing", "in_progress", "running", "working":
		c.Active++
	case "queued", "pending":
		c.Queued++
	case "blocked", "failed":
		c.Failed++
	case "review":
		c.Review++
	case "canceled", "cancelled":
		c.Canceled++
	}
	return c
}

// Presentation only: stopping a run does not overwrite its saved review/history.
func taskCountStatus(status, attempt, launch string) string {
	return task.EffectiveStatus(status, attempt, launch)
}
