package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
)

type stubAuditRow struct {
	eventID   string
	projectID string
	rawJSON   string
}

type stubAuditState struct {
	mu      sync.Mutex
	failErr error
	rows    []stubAuditRow
}

type stubAuditConnector struct{ state *stubAuditState }

func (c stubAuditConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubAuditConn{state: c.state}, nil
}
func (c stubAuditConnector) Driver() driver.Driver { return stubAuditDriver{} }

type stubAuditDriver struct{}

func (stubAuditDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unused") }

type stubAuditConn struct{ state *stubAuditState }

func (c *stubAuditConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubAuditConn) Close() error                        { return nil }
func (c *stubAuditConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *stubAuditConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.state.failErr != nil {
		return nil, c.state.failErr
	}
	upper := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(upper, "UPDATE ") || strings.HasPrefix(upper, "DELETE ") {
		return nil, errors.New("resource_audit_events is append-only")
	}
	if strings.HasPrefix(upper, "INSERT INTO RESOURCE_AUDIT_EVENTS") && len(args) >= 5 {
		eventID, _ := args[0].Value.(string)
		projectID, _ := args[1].Value.(string)
		rawJSON, _ := args[4].Value.(string)
		c.state.rows = append(c.state.rows, stubAuditRow{eventID: eventID, projectID: projectID, rawJSON: rawJSON})
		return driver.RowsAffected(1), nil
	}
	return driver.RowsAffected(0), nil
}

func (c *stubAuditConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if c.state.failErr != nil {
		return nil, c.state.failErr
	}
	projectFilter := ""
	if len(args) > 0 {
		projectFilter, _ = args[0].Value.(string)
	}
	var out [][]driver.Value
	for i := len(c.state.rows) - 1; i >= 0; i-- {
		row := c.state.rows[i]
		if projectFilter != "" && row.projectID != projectFilter {
			continue
		}
		out = append(out, []driver.Value{[]byte(row.rawJSON)})
	}
	return &stubAuditRows{data: out}, nil
}

type stubAuditRows struct {
	data [][]driver.Value
	idx  int
}

func (r *stubAuditRows) Columns() []string { return []string{"event_json"} }
func (r *stubAuditRows) Close() error      { return nil }
func (r *stubAuditRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestRecordResourceAuditErrFailsClosedAndPersists(t *testing.T) {
	state := &stubAuditState{}
	sqlDB := sql.OpenDB(stubAuditConnector{state: state})
	defer sqlDB.Close()

	prev := defaultResourceAuditStore.db
	configureResourceAuditStore(sqlDB)
	defer configureResourceAuditStore(prev)

	ev := ResourceAuditEvent{
		EventID:      "ra_test_1",
		ProjectID:    "proj_audit",
		ResourceID:   "secret:CF_API_TOKEN",
		Category:     "secret",
		ResourceName: "CF_API_TOKEN",
		Operation:    "lease",
		Decision:     "allow",
		RequestedAt:  time.Now().UTC(),
	}
	if err := recordResourceAuditErr(ev); err != nil {
		t.Fatalf("expected persist success, got %v", err)
	}
	got := listResourceAuditEvents("proj_audit", "secret:CF_API_TOKEN", 10)
	if len(got) != 1 || got[0].EventID != "ra_test_1" || got[0].Decision != "allow" {
		t.Fatalf("expected persisted audit event, got %+v", got)
	}

	// Verify UPDATE/DELETE rejection contract.
	if _, err := sqlDB.Exec(`UPDATE resource_audit_events SET project_id='x' WHERE event_id='ra_test_1'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only rejection on UPDATE, got %v", err)
	}
	if _, err := sqlDB.Exec(`DELETE FROM resource_audit_events WHERE event_id='ra_test_1'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only rejection on DELETE, got %v", err)
	}

	// Verify fail-closed behavior when DB persistence fails.
	state.mu.Lock()
	state.failErr = errors.New("disk full")
	state.mu.Unlock()
	if err := recordResourceAuditErr(ev); err == nil {
		t.Fatal("expected recordResourceAuditErr to fail closed when DB insert fails")
	}
}

func TestResourceAuditEventsPostgresAppendOnly(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CUAN_RESOURCE_AUDIT_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("CUAN_RESOURCE_AUDIT_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer database.Close()
	if err := cuanDB.Run(ctx, database, "up"); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	prev := defaultResourceAuditStore.db
	configureResourceAuditStore(database)
	defer configureResourceAuditStore(prev)

	id := "ra_pg_" + newAuditEventID()
	if err := recordResourceAuditErr(ResourceAuditEvent{
		EventID:      id,
		ProjectID:    "proj_pg_audit",
		ResourceID:   "secret:TEST_KEY",
		Category:     "secret",
		ResourceName: "TEST_KEY",
		Operation:    "lease",
		Decision:     "allow",
	}); err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	got := listResourceAuditEvents("proj_pg_audit", "secret:TEST_KEY", 5)
	if len(got) == 0 || got[0].EventID != id {
		t.Fatalf("expected queried postgres audit event %s, got %+v", id, got)
	}
	if _, err := database.ExecContext(ctx, `UPDATE resource_audit_events SET project_id='tampered' WHERE event_id=$1`, id); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected postgres trigger to reject UPDATE, got %v", err)
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM resource_audit_events WHERE event_id=$1`, id); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected postgres trigger to reject DELETE, got %v", err)
	}
}
