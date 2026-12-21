package server

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestWorkspaceRetentionCandidatesAreFilteredAndPaged(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) {
		ctx := context.Background()
		if _, err := database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('retention-project','Retention','')`); err != nil {
			t.Fatal(err)
		}
		studio := db.NewSQLProjectStudioRepository(database)
		resolvedRoom := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "retention-project", Title: "Resolved room", Topic: "agent:cuan"}
		openRoom := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "retention-project", Title: "Open room", Topic: "agent:cuan"}
		for _, room := range []*db.ProjectRoom{resolvedRoom, openRoom} {
			if err := studio.CreateRoom(ctx, room); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := database.ExecContext(ctx, `UPDATE project_rooms SET resolved_at=now() WHERE id=$1`, resolvedRoom.ID); err != nil {
			t.Fatal(err)
		}
		cutoff := time.Now().UTC().Add(-48 * time.Hour)
		for _, row := range []struct {
			id, status, room string
			project          bool
			updated          time.Time
		}{
			{"ret-done", "done", "", true, cutoff},
			{"ret-cancelled", "cancelled", "", true, cutoff},
			{"ret-canceled", "canceled", "", true, cutoff},
			{"ret-no-project", "done", "", false, cutoff},
			{"ret-recent", "done", "", true, time.Now().UTC()},
			{"ret-resolved-room", "review", resolvedRoom.ID, true, cutoff},
			{"ret-open-room", "review", openRoom.ID, true, cutoff},
			{"ret-active", "doing", "", true, cutoff},
		} {
			projectID := ""
			if row.project {
				projectID = "retention-project"
			}
			var roomID any
			if row.room != "" {
				roomID = row.room
			}
			if _, err := database.ExecContext(ctx, `INSERT INTO tasks(id,project_id,source_room_id,title,instructions,status,priority,created_at,updated_at) VALUES($1,NULLIF($2,''),$3,$1,'approved instructions',$4,'normal',$5,$5)`, row.id, projectID, roomID, row.status, row.updated); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO tasks(id,title,instructions,status,priority) SELECT 'ret-active-'||n,'Active task','Large active task context','doing','normal' FROM generate_series(1,1000) n`); err != nil {
			t.Fatal(err)
		}

		reader := task.NewDBStore(database)
		pageOne, total, err := reader.WorkspaceRetentionCandidates(ctx, 0, 2)
		if err != nil || total != 6 || len(pageOne) != 2 {
			t.Fatalf("first candidate page: total=%d rows=%d err=%v", total, len(pageOne), err)
		}
		pageTwo, total, err := reader.WorkspaceRetentionCandidates(ctx, 2, 10)
		if err != nil || total != 6 || len(pageTwo) != 4 {
			t.Fatalf("second candidate page: total=%d rows=%d err=%v", total, len(pageTwo), err)
		}
		ids := map[string]bool{}
		for _, row := range append(pageOne, pageTwo...) {
			ids[row.ID] = true
		}
		for _, id := range []string{"ret-done", "ret-cancelled", "ret-canceled", "ret-no-project", "ret-recent", "ret-resolved-room"} {
			if !ids[id] {
				t.Fatalf("eligible candidate %s missing from pages %v", id, ids)
			}
		}
		if ids["ret-open-room"] || ids["ret-active"] {
			t.Fatalf("unresolved work entered retention pages: %v", ids)
		}

		idleOne, idleTotal, err := reader.IdleWorkspaceTasks(ctx, time.Now().UTC().Add(-24*time.Hour), 0, 2)
		if err != nil || idleTotal != 3 || len(idleOne) != 2 {
			t.Fatalf("first idle terminal page: total=%d rows=%d err=%v", idleTotal, len(idleOne), err)
		}
		idleTwo, idleTotal, err := reader.IdleWorkspaceTasks(ctx, time.Now().UTC().Add(-24*time.Hour), 2, 10)
		if err != nil || idleTotal != 3 || len(idleTwo) != 1 {
			t.Fatalf("second idle terminal page: total=%d rows=%d err=%v", idleTotal, len(idleTwo), err)
		}
		idle := append(idleOne, idleTwo...)
		idleIDs := map[string]bool{}
		for _, row := range idle {
			idleIDs[row.ID] = true
		}
		for _, id := range []string{"ret-done", "ret-cancelled", "ret-canceled"} {
			if !idleIDs[id] {
				t.Fatalf("old terminal task %s missing from idle workspace candidates: %v", id, idleIDs)
			}
		}
		if idleIDs["ret-no-project"] || idleIDs["ret-recent"] || idleIDs["ret-resolved-room"] {
			t.Fatalf("ineligible task entered idle dependency cleanup: %s", fmt.Sprint(idleIDs))
		}
	})
}
