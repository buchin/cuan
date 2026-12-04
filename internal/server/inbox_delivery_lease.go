package server

import (
	"context"
	"sync"
	"time"
)

// inboxDeliveryClusterLockKey names the single delivery scan permitted across
// every server process sharing the database. Deploys roll a new chat worker in
// before the old generation finishes draining, so two or more worker processes
// can be live at once; without a cross-process guard each runs the full
// expensive scan and the host saturates. This key collapses them to one.
const inboxDeliveryClusterLockKey = "cuan:inbox-delivery-scan"

// inboxDeliveryFallbackMu bounds delivery scans inside one process when there is
// no Postgres connection (memory/SQLite stores, tests).
var inboxDeliveryFallbackMu sync.Mutex

// acquireInboxDeliveryLease returns a release func and whether the caller won
// the right to run a delivery scan now. With Postgres it takes a session-level
// advisory lock via a dedicated connection so a stale worker generation cannot
// run a competing scan; without one it falls back to a process-local mutex.
func (s *Server) acquireInboxDeliveryLease(ctx context.Context) (func(), bool) {
	if s.db != nil {
		conn, err := s.db.Conn(ctx)
		if err == nil {
			var locked bool
			if queryErr := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,0))`, inboxDeliveryClusterLockKey).Scan(&locked); queryErr == nil {
				if !locked {
					_ = conn.Close()
					return nil, false
				}
				return func() {
					unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, inboxDeliveryClusterLockKey)
					_ = conn.Close()
				}, true
			}
			// Advisory locking is unavailable (non-Postgres driver, or the
			// helper is missing). Fall through to the process-local guard.
			_ = conn.Close()
		}
	}
	if !inboxDeliveryFallbackMu.TryLock() {
		return nil, false
	}
	return inboxDeliveryFallbackMu.Unlock, true
}
