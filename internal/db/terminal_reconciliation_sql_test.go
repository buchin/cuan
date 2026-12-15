package db_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestTerminalReconciliationPreservesConcurrentActivityPostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_LIFECYCLE_SQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL DSN")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || !strings.HasPrefix(parsed.Path, "/cuan_lifecycle_test_") {
		t.Skip("requires disposable cuan_lifecycle_test_* database")
	}
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if err := db.Run(ctx, database, "up"); err != nil {
		t.Fatal(err)
	}

	store := task.NewDBStore(database)
	now := time.Now().UTC()
	stale := now.Add(-time.Hour)
	liveID, deadID, resumedID := db.GenerateUUID(), db.GenerateUUID(), db.GenerateUUID()
	for _, id := range []string{liveID, deadID, resumedID} {
		err := store.CreateTask(ctx, &task.Task{
			ID: id, Title: "Terminal · regression", Instructions: "Interactive terminal",
			Status: task.TaskStatusDoing, Priority: task.PriorityNormal, CreatedAt: stale, UpdatedAt: stale,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanup, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Error(err)
				return
			}
			defer cleanup.Close()
			if _, err := cleanup.ExecContext(ctx, "DELETE FROM tasks WHERE id=$1", id); err != nil {
				t.Error(err)
			}
		})
	}

	// An attach or a new attempt can win after candidate selection, while
	// the reaper is outside PostgreSQL probing the host.
	checkedResume := false
	if err := store.ReconcileOrphanLaunches(ctx, now, func(id string) bool {
		if id == resumedID {
			checkedResume = true
			if _, err := database.ExecContext(ctx, "UPDATE tasks SET updated_at=$2 WHERE id=$1", id, now); err != nil {
				t.Fatal(err)
			}
		}
		return id == liveID
	}); err != nil {
		t.Fatal(err)
	}
	if !checkedResume {
		t.Fatal("the resumed task was not included in the original stale snapshot")
	}
	for id, want := range map[string]string{
		liveID: task.TaskStatusDoing, deadID: task.TaskStatusCancelled, resumedID: task.TaskStatusDoing,
	} {
		got, err := store.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != want {
			t.Errorf("task %s status %q, want %q", id, got.Status, want)
		}
	}
}
