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

// TestSQLMediaAttachmentRepositoryLivePostgres exercises the SQL inventory
// path (migration 000057 up/down, ON CONFLICT insert, filtered list)
// against a disposable PostgreSQL database. It follows the same
// env-gated pattern as withPhasePostgres: CUAN_MEDIA_SQL_DSN must name a
// disposable database (…/cuan_media_test_<suffix>); when unset the test
// skips instead of touching any shared database. The memory repository
// behavior is unchanged and covered by the server package tests.
func TestSQLMediaAttachmentRepositoryLivePostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_MEDIA_SQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL DSN via CUAN_MEDIA_SQL_DSN")
	}
	if !strings.Contains(dsn, "cuan_media_test_") {
		t.Fatal("CUAN_MEDIA_SQL_DSN must name a disposable cuan_media_test_* database")
	}
	ctx := context.Background()
	handle, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := handle.PingContext(ctx); err != nil {
		t.Fatalf("ping disposable postgres: %v", err)
	}

	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var up, down string
	for _, m := range migrations {
		if m.Version == "000057" {
			up, down = m.UpSQL, m.DownSQL
		}
	}
	if up == "" {
		t.Fatal("migration 000057 not found in embedded migrations")
	}
	// The migration references owners(id) for its FK, so the minimal parent
	// table must exist first on a bare disposable database.
	if _, err := handle.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS owners (id VARCHAR(64) PRIMARY KEY)`); err != nil {
		t.Fatalf("owners parent table: %v", err)
	}
	if _, err := handle.ExecContext(ctx, `DROP TABLE IF EXISTS attachments`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.ExecContext(ctx, up); err != nil {
		t.Fatalf("apply 000057 up: %v", err)
	}
	// Migration is idempotent (CREATE TABLE/INDEX IF NOT EXISTS).
	if _, err := handle.ExecContext(ctx, up); err != nil {
		t.Fatalf("re-apply 000057 up: %v", err)
	}
	defer func() {
		if _, err := handle.ExecContext(ctx, down); err != nil {
			t.Errorf("apply 000057 down: %v", err)
		}
		var count int
		if err := handle.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_name='attachments'`).Scan(&count); err != nil || count != 0 {
			t.Errorf("down migration must drop attachments (count=%d err=%v)", count, err)
		}
	}()
	for _, owner := range []string{"media-owner-a", "media-owner-b"} {
		if _, err := handle.ExecContext(ctx, `INSERT INTO owners (id) VALUES ($1) ON CONFLICT (id) DO NOTHING`, owner); err != nil {
			t.Fatalf("seed owner %s: %v", owner, err)
		}
	}

	repo := NewSQLMediaAttachmentRepository(handle)
	now := time.Now().UTC().Truncate(time.Second)
	rows := []*MediaAttachment{
		{ID: "11111111-1111-4111-8111-111111111111", OwnerID: "media-owner-a", Name: "brief.pdf", MimeType: "application/pdf", Size: 100, StoragePath: "11111111-1111-4111-8111-111111111111/content.pdf", Source: AttachmentSourceChat, CreatedAt: now},
		{ID: "22222222-2222-4222-8222-222222222222", OwnerID: "media-owner-a", Name: "screen.png", MimeType: "image/png", Size: 900, StoragePath: "22222222-2222-4222-8222-222222222222/content.png", Source: AttachmentSourceChat, CreatedAt: now.Add(time.Minute)},
		{ID: "33333333-3333-4333-8333-333333333333", OwnerID: "media-owner-a", Name: "notes.txt", MimeType: "text/plain", Size: 10, StoragePath: "33333333-3333-4333-8333-333333333333/content.txt", Source: AttachmentSourceVisitor, CreatedAt: now.Add(2 * time.Minute)},
		{ID: "44444444-4444-4444-8444-444444444444", OwnerID: "media-owner-b", Name: "brief-lain.pdf", MimeType: "application/pdf", Size: 50, StoragePath: "44444444-4444-4444-8444-444444444444/content.pdf", Source: AttachmentSourceChat, CreatedAt: now.Add(3 * time.Minute)},
	}
	for _, row := range rows {
		if err := repo.InsertMediaAttachment(ctx, row); err != nil {
			t.Fatalf("insert %s: %v", row.ID, err)
		}
	}
	// ON CONFLICT (id) DO NOTHING: re-inserting the same id is a no-op.
	if err := repo.InsertMediaAttachment(ctx, rows[0]); err != nil {
		t.Fatalf("idempotent re-insert: %v", err)
	}

	list := func(f MediaAttachmentFilter) ([]MediaAttachment, int) {
		t.Helper()
		got, total, err := repo.ListMediaAttachments(ctx, f)
		if err != nil {
			t.Fatalf("list %+v: %v", f, err)
		}
		return got, total
	}
	// Owner isolation.
	got, total := list(MediaAttachmentFilter{OwnerID: "media-owner-a", Limit: 100})
	if total != 3 || len(got) != 3 {
		t.Fatalf("owner-a total=%d len=%d", total, len(got))
	}
	gotB, totalB := list(MediaAttachmentFilter{OwnerID: "media-owner-b", Limit: 100})
	if totalB != 1 || len(gotB) != 1 || gotB[0].ID != rows[3].ID {
		t.Fatalf("owner-b isolation: total=%d got=%+v", totalB, gotB)
	}
	// Name search: the filter contract is a lower-cased substring matched
	// against lower(name) (the handler lower-cases q). Mixed-case user input
	// is covered end-to-end by TestMediaList_OwnerIsolationAndFilters.
	got, total = list(MediaAttachmentFilter{OwnerID: "media-owner-a", Query: "brief", Limit: 100})
	if total != 1 || got[0].ID != rows[0].ID {
		t.Fatalf("search brief: total=%d got=%+v", total, got)
	}
	// Type buckets.
	for bucket, wantID := range map[string]string{"document": rows[0].ID, "image": rows[1].ID, "text": rows[2].ID} {
		got, total = list(MediaAttachmentFilter{OwnerID: "media-owner-a", Type: bucket, Limit: 100})
		if total != 1 || got[0].ID != wantID {
			t.Fatalf("type=%s: total=%d got=%+v", bucket, total, got)
		}
	}
	// Source filter.
	_, total = list(MediaAttachmentFilter{OwnerID: "media-owner-a", Source: "visitor", Limit: 100})
	if total != 1 {
		t.Fatalf("source=visitor total=%d", total)
	}
	// RoomIDs restriction uses the id text array.
	got, total = list(MediaAttachmentFilter{OwnerID: "media-owner-a", RoomIDs: []string{rows[1].ID}, Limit: 100})
	if total != 1 || got[0].ID != rows[1].ID {
		t.Fatalf("room ids: total=%d got=%+v", total, got)
	}
	// Pagination + newest order (notes.txt is newest for owner-a).
	page, total := list(MediaAttachmentFilter{OwnerID: "media-owner-a", Limit: 2, Offset: 0})
	if total != 3 || len(page) != 2 || page[0].ID != rows[2].ID {
		t.Fatalf("page1: total=%d page=%+v", total, page)
	}
	page2, _ := list(MediaAttachmentFilter{OwnerID: "media-owner-a", Limit: 2, Offset: 2})
	if len(page2) != 1 || page2[0].ID != rows[0].ID {
		t.Fatalf("page2: %+v", page2)
	}
	// Sorts.
	byName, _ := list(MediaAttachmentFilter{OwnerID: "media-owner-a", Sort: "name", Limit: 100})
	if len(byName) != 3 || byName[0].Name != "brief.pdf" || byName[2].Name != "screen.png" {
		t.Fatalf("sort=name: %+v", byName)
	}
	bySize, _ := list(MediaAttachmentFilter{OwnerID: "media-owner-a", Sort: "size", Limit: 100})
	if len(bySize) != 3 || bySize[0].ID != rows[1].ID {
		t.Fatalf("sort=size: %+v", bySize)
	}
}
