package db

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// The PostgreSQL search must exclude hidden messages (internal review inputs
// and transient system notices) before the per-room ROW_NUMBER bound, or six
// newer hidden matches in one room crowd out its older visible match.
func TestProjectStudioContentSearchPostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_CONTENT_SEARCH_SQL_DSN")
	if dsn == "" {
		t.Skip("dedicated disposable PostgreSQL required")
	}
	if !strings.Contains(dsn, "/cuan_content_search_") {
		t.Fatal("dedicated cuan_content_search database required")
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
	if _, err = database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('content-search-fixture','Content Search','') ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLProjectStudioRepository(database)
	now := time.Now().UTC()
	const term = "sqlvisiblebehindhidden"
	const internalOnlyTerm = "sqlhanyadiinternalxyz"
	room := GenerateUUID()
	if err = repo.CreateRoom(ctx, &ProjectRoom{ID: room, ProjectID: "content-search-fixture", Title: "Fixture", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	visibleID := GenerateUUID()
	seed := []ProjectMessage{
		{ID: visibleID, RoomID: room, AuthorType: "user", AuthorID: "owner_1", Content: "Selesaikan " + term + " sekarang.", CreatedAt: now, UpdatedAt: now},
	}
	at := now
	for i := 0; i < 6; i++ {
		at = at.Add(time.Second)
		seed = append(seed, ProjectMessage{
			ID: GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "cuan_work_review",
			Content: "Internal review about " + term + " and " + internalOnlyTerm + ".", CreatedAt: at, UpdatedAt: at,
		})
	}
	for i := 0; i < 6; i++ {
		at = at.Add(time.Second)
		seed = append(seed, ProjectMessage{
			ID: GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "system_status",
			Content: "Sistem baru saja diperbarui. Catatan " + term + ".", CreatedAt: at, UpdatedAt: at,
		})
	}
	for i := 0; i < 3; i++ {
		at = at.Add(time.Second)
		seed = append(seed, ProjectMessage{
			ID: GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle",
			Content: PublicationGapUncontained + " Jalur " + term + ".", CreatedAt: at, UpdatedAt: at,
		})
		at = at.Add(time.Second)
		seed = append(seed, ProjectMessage{
			ID: GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle",
			Content: "Pembuka.\n{\"text\":\"Files from this work session\",\"note\":\"" + term + "\"}", CreatedAt: at, UpdatedAt: at,
		})
	}
	for i := range seed {
		msg := seed[i]
		if err = repo.CreateMessage(ctx, &msg); err != nil {
			t.Fatal(err)
		}
	}

	roomResults := func(results []ProjectMessage) []ProjectMessage {
		own := make([]ProjectMessage, 0, len(results))
		for _, result := range results {
			if result.RoomID == room {
				own = append(own, result)
			}
		}
		return own
	}
	results, err := repo.SearchMessagesByContent(ctx, term, 5)
	if err != nil {
		t.Fatal(err)
	}
	if own := roomResults(results); len(own) != 1 || own[0].ID != visibleID {
		t.Fatalf("visible match must survive hidden matches before the per-room bound, got %+v", own)
	}
	results, err = repo.SearchMessagesByContent(ctx, internalOnlyTerm, 5)
	if err != nil {
		t.Fatal(err)
	}
	if own := roomResults(results); len(own) != 0 {
		t.Fatalf("internal-only term must return no visible matches for this room, got %+v", own)
	}
}
