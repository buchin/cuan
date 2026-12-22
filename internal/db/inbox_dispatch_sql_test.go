package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestInboxDispatchPostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_LIFECYCLE_SQL_DSN")
	if dsn == "" {
		t.Skip("dedicated disposable PostgreSQL required")
	}
	if !strings.Contains(dsn, "/cuan_launch_queue_") {
		t.Fatal("dedicated cuan_launch_queue database required")
	}
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if err = Run(ctx, database, "up"); err != nil {
		t.Fatal(err)
	}
	if _, err = database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('dispatch-fixture','Dispatch','')`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLProjectStudioRepository(database)
	now := time.Now().UTC()
	room := GenerateUUID()
	if err = repo.CreateRoom(ctx, &ProjectRoom{ID: room, ProjectID: "dispatch-fixture", Title: "Queued", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err = repo.CreateRoom(ctx, &ProjectRoom{ID: GenerateUUID(), ProjectID: "dispatch-fixture", Title: "Idle", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	q := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "fixture", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err = repo.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: room, AuthorType: "user", Content: "Fixture", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	check := func(count int) {
		t.Helper()
		ids, e := repo.ListInboxDispatchRooms(ctx, time.Now())
		if e != nil || len(ids) != count {
			t.Fatal(ids, e)
		}
		if count == 1 && ids[0] != room {
			t.Fatal(ids)
		}
	}
	check(1)
	q, _, err = repo.ClaimInboxRequest(ctx, room, q.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.AppendInboxStep(ctx, room, q.RequestID, "finished", "Fixture"); err != nil {
		t.Fatal(err)
	}
	q.State = "failed"
	if err = repo.FinishInboxRequest(ctx, q, nil); err != nil {
		t.Fatal(err)
	}
	check(1) // Recent failure remains discoverable for bounded safe-retry evaluation.
	ids, err := repo.ListInboxDispatchRooms(ctx, time.Now().Add(3*time.Minute))
	if err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	t.Run("finish and queue follow-up atomically", func(t *testing.T) {
		testInboxFinishWithFollowup(t, repo, room)
	})
}

func testInboxFinishWithFollowup(t *testing.T, repo *SQLProjectStudioRepository, room string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	makeRequest := func(state string) InboxRequest {
		return InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(),
			ReplyID: GenerateUUID(), PayloadHash: "fixture", State: state, CreatedAt: now, Deadline: now.Add(time.Hour)}
	}
	accept := func(q InboxRequest) {
		t.Helper()
		_, fresh, err := repo.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: room, AuthorType: "user", Content: "Fixture", CreatedAt: now})
		if err != nil || !fresh {
			t.Fatalf("accept request: fresh=%t, err=%v", fresh, err)
		}
	}
	submission := makeRequest("running")
	accept(submission)
	conflict := makeRequest("queued")
	accept(conflict)
	for i := 0; i < 18; i++ {
		accept(makeRequest("queued"))
	}

	submission.State = "completed"
	result := &ProjectMessage{ID: submission.ReplyID, RoomID: room, AuthorType: "system", AuthorID: "cuan_mcp", Content: "Provider receipt", CreatedAt: now}
	conflict.PayloadHash = "different payload"
	followMessage := &ProjectMessage{ID: conflict.MessageID, RoomID: room, AuthorType: "user", Content: "Review receipt", ReplyToID: &result.ID, CreatedAt: now}
	if err := repo.FinishInboxRequestWithFollowup(ctx, submission, result, conflict, followMessage); !errors.Is(err, ErrInboxRequestConflict) {
		t.Fatalf("expected conflict while queuing follow-up: %v", err)
	}
	if state, err := repo.GetInboxRequestState(ctx, room, submission.RequestID); err != nil || state != "running" {
		t.Fatalf("failed transaction changed submission state: %q %v", state, err)
	}
	if stored, err := repo.GetMessageByID(ctx, result.ID); !errors.Is(err, ErrMessageNotFound) || stored != nil {
		t.Fatalf("failed transaction persisted the result: %v %v", stored, err)
	}

	follow := makeRequest("queued")
	followMessage.ID = follow.MessageID
	if err := repo.FinishInboxRequestWithFollowup(ctx, submission, result, follow, followMessage); err != nil {
		t.Fatalf("full queue could not reuse the completed request's slot: %v", err)
	}
	if stored, err := repo.GetMessageByID(ctx, result.ID); err != nil || stored == nil || stored.Content != result.Content {
		t.Fatalf("missing saved result: %v %v", stored, err)
	}
	if target, err := repo.GetMessageByID(ctx, follow.MessageID); err != nil || target == nil || target.ReplyToID == nil || *target.ReplyToID != result.ID {
		t.Fatalf("queued follow-up did not reference the saved result: %v %v", target, err)
	}
	if state, err := repo.GetInboxRequestState(ctx, room, follow.RequestID); err != nil || state != "queued" {
		t.Fatalf("follow-up is not queued: %q %v", state, err)
	}
}
