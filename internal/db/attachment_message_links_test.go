package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedQuery struct {
	query string
	args  []driver.NamedValue
}

type stubSQLState struct {
	mu      sync.Mutex
	queries []recordedQuery
	rows    func(query string) ([]string, [][]driver.Value)
}

func (st *stubSQLState) record(query string, args []driver.NamedValue) {
	st.mu.Lock()
	defer st.mu.Unlock()
	copied := make([]driver.NamedValue, len(args))
	copy(copied, args)
	st.queries = append(st.queries, recordedQuery{query: query, args: copied})
}

func (st *stubSQLState) snapshot() []recordedQuery {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]recordedQuery, len(st.queries))
	copy(out, st.queries)
	return out
}

type stubConnector struct{ state *stubSQLState }

func (c stubConnector) Connect(context.Context) (driver.Conn, error) { return stubConn{state: c.state}, nil }
func (c stubConnector) Driver() driver.Driver                        { return nil }

type stubConn struct{ state *stubSQLState }

func (c stubConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c stubConn) Close() error                        { return nil }
func (c stubConn) Begin() (driver.Tx, error)           { return stubTx{}, nil }
func (c stubConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.record(query, args)
	return driver.RowsAffected(1), nil
}
func (c stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.record(query, args)
	if c.state.rows != nil {
		cols, vals := c.state.rows(query)
		return &stubRows{cols: cols, vals: vals}, nil
	}
	return &stubRows{}, nil
}

type stubTx struct{}

func (stubTx) Commit() error   { return nil }
func (stubTx) Rollback() error { return nil }

type stubRows struct {
	cols []string
	vals [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.vals) {
		return io.EOF
	}
	copy(dest, r.vals[r.idx])
	r.idx++
	return nil
}

func openStubSQL(state *stubSQLState) *sql.DB {
	return sql.OpenDB(stubConnector{state: state})
}

func TestExtractMessageAttachmentIDs(t *testing.T) {
	if got := ExtractMessageAttachmentIDs("plain message"); got != nil {
		t.Fatalf("plain message should return nil, got %v", got)
	}
	if got := ExtractMessageAttachmentIDs(messageAttachmentEnvelopePrefix + "{not-json"); got != nil {
		t.Fatalf("malformed envelope should return nil, got %v", got)
	}
	id1 := "11111111-1111-4111-8111-111111111111"
	id2 := "22222222-2222-4222-8222-222222222222"
	env := messageAttachmentEnvelopePrefix + `{"text":"hi","ids":["` + strings.ToUpper(id1) + `","` + id1 + `","` + id2 + `",""]}`
	got := ExtractMessageAttachmentIDs(env)
	if len(got) != 2 || got[0] != id1 || got[1] != id2 {
		t.Fatalf("unexpected extracted IDs: %v", got)
	}
}

func TestLookupAttachmentMessageContexts_UsesIndexedTableNotContentLike(t *testing.T) {
	id1 := "11111111-1111-4111-8111-111111111111"
	id2 := "22222222-2222-4222-8222-222222222222"
	msgID := "33333333-3333-4333-8333-333333333333"
	roomID := "44444444-4444-4444-8444-444444444444"
	state := &stubSQLState{
		rows: func(string) ([]string, [][]driver.Value) {
			return []string{"attachment_id", "id", "room_id", "author_id", "author_name", "title", "project_id"},
				[][]driver.Value{{id1, msgID, roomID, "owner-1", "Owner", "Room A", "proj-1"}}
		},
	}
	handle := openStubSQL(state)
	defer handle.Close()

	got, err := LookupAttachmentMessageContexts(context.Background(), handle, []string{strings.ToUpper(id1), id1, id2})
	if err != nil {
		t.Fatalf("LookupAttachmentMessageContexts: %v", err)
	}
	if len(got) != 1 || got[id1].MessageID != msgID || got[id1].RoomTitle != "Room A" {
		t.Fatalf("unexpected lookup result: %+v", got)
	}
	queries := state.snapshot()
	if len(queries) != 1 {
		t.Fatalf("expected exactly 1 SQL query, got %d", len(queries))
	}
	q := strings.ToLower(queries[0].query)
	if !strings.Contains(q, "from attachment_message_links") || !strings.Contains(q, "distinct on (l.attachment_id)") {
		t.Fatalf("query must use indexed attachment_message_links table with DISTINCT ON: %s", queries[0].query)
	}
	if strings.Contains(q, "like") || strings.Contains(q, "m.content") {
		t.Fatalf("query must not scan project_messages.content with LIKE: %s", queries[0].query)
	}
	if len(queries[0].args) != 2 {
		t.Fatalf("expected deduplicated 2 lookup args, got %d (%v)", len(queries[0].args), queries[0].args)
	}
}

func TestMessageAttachmentLinks_WriteOnIngestAndReplaceOnEdit(t *testing.T) {
	state := &stubSQLState{
		rows: func(query string) ([]string, [][]driver.Value) {
			if strings.Contains(strings.ToLower(query), "returning room_id") {
				return []string{"room_id", "created_at"},
					[][]driver.Value{{"44444444-4444-4444-8444-444444444444", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
			}
			return nil, nil
		},
	}
	handle := openStubSQL(state)
	defer handle.Close()
	repo := &SQLProjectStudioRepository{db: handle}

	roomID := "44444444-4444-4444-8444-444444444444"
	attID := "11111111-1111-4111-8111-111111111111"
	plainMsg := &ProjectMessage{
		ID:         "55555555-5555-4555-8555-555555555555",
		RoomID:     roomID,
		AuthorType: "user",
		Content:    "plain text only",
	}
	if err := repo.CreateMessage(context.Background(), plainMsg); err != nil {
		t.Fatalf("CreateMessage plain: %v", err)
	}
	for _, q := range state.snapshot() {
		if strings.Contains(strings.ToLower(q.query), "attachment_message_links") {
			t.Fatalf("plain message must not write attachment_message_links: %s", q.query)
		}
	}

	envMsg := &ProjectMessage{
		ID:         "66666666-6666-4666-8666-666666666666",
		RoomID:     roomID,
		AuthorType: "user",
		Content:    messageAttachmentEnvelopePrefix + `{"text":"see file","ids":["` + attID + `"]}`,
	}
	if err := repo.CreateMessage(context.Background(), envMsg); err != nil {
		t.Fatalf("CreateMessage envelope: %v", err)
	}
	sawInsert := false
	for _, q := range state.snapshot() {
		if strings.Contains(strings.ToLower(q.query), "insert into attachment_message_links") {
			sawInsert = true
		}
	}
	if !sawInsert {
		t.Fatal("envelope CreateMessage must insert into attachment_message_links")
	}

	if err := repo.UpdateMessage(context.Background(), envMsg); err != nil {
		t.Fatalf("UpdateMessage envelope: %v", err)
	}
	sawDelete := false
	for _, q := range state.snapshot() {
		if strings.Contains(strings.ToLower(q.query), "delete from attachment_message_links") {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatal("envelope UpdateMessage must replace attachment_message_links")
	}
}

func TestBackfillAttachmentMessageLinks_CursorBatches(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m1 := "55555555-5555-4555-8555-555555555551"
	m2 := "55555555-5555-4555-8555-555555555552"
	roomID := "44444444-4444-4444-8444-444444444444"
	attID := "11111111-1111-4111-8111-111111111111"
	call := 0
	state := &stubSQLState{
		rows: func(query string) ([]string, [][]driver.Value) {
			if !strings.Contains(strings.ToLower(query), "from project_messages") {
				return nil, nil
			}
			call++
			if call == 1 {
				return []string{"id", "room_id", "content", "created_at"}, [][]driver.Value{
					{m1, roomID, "plain", t0},
					{m2, roomID, messageAttachmentEnvelopePrefix + `{"text":"doc","ids":["` + attID + `"]}`, t0.Add(time.Second)},
				}
			}
			return []string{"id", "room_id", "content", "created_at"}, nil
		},
	}
	handle := openStubSQL(state)
	defer handle.Close()

	if err := BackfillAttachmentMessageLinks(context.Background(), handle, 2); err != nil {
		t.Fatalf("BackfillAttachmentMessageLinks: %v", err)
	}
	queries := state.snapshot()
	sawCursor := false
	insertCount := 0
	for _, q := range queries {
		low := strings.ToLower(q.query)
		if strings.Contains(low, "(created_at, id) >") && strings.Contains(low, "limit $3") {
			sawCursor = true
		}
		if strings.Contains(low, "insert into attachment_message_links") {
			insertCount++
		}
	}
	if !sawCursor {
		t.Fatal("backfill must paginate project_messages using (created_at, id) cursor and LIMIT")
	}
	if insertCount != 1 {
		t.Fatalf("expected 1 link insert for the single envelope message, got %d", insertCount)
	}
}

func TestMigration000074AttachmentMessageLinks(t *testing.T) {
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var found *Migration
	for i := range migs {
		if migs[i].Version == "000074" {
			found = &migs[i]
			break
		}
	}
	if found == nil || found.Name != "attachment_message_links" {
		t.Fatalf("expected 000074 attachment_message_links migration, got %+v", found)
	}
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS attachment_message_links", "CREATE INDEX IF NOT EXISTS idx_attachment_message_links_lookup"} {
		if !strings.Contains(found.UpSQL, want) {
			t.Errorf("000074 UpSQL missing %q", want)
		}
	}
	if !strings.Contains(found.DownSQL, "DROP TABLE IF EXISTS attachment_message_links") {
		t.Errorf("000074 DownSQL missing DROP TABLE: %s", found.DownSQL)
	}
}
