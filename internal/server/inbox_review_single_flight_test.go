package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Several independent triggers (runner completion, proactive watchdog, release
// sweep, verification admission) call queueInboxTaskReview for the same attempt
// from separate goroutines. Without a single-flight guard each read the request
// list before the others inserted, so the evaluation ladder advanced concurrently
// and minted three separate reviews for one attempt and one evidence digest
// (production: requests at 18.7s/20.2s/21.6s, all completed, both dead ends).
//
// The guard must admit at most one concurrent caller per attempt key and must
// release the key afterwards so the next attempt can be reviewed.
func TestInboxSingleFlightAdmitsOneCallerPerKey(t *testing.T) {
	s, _ := setupTestChatServer(t)
	key := "review-queue:att-single-flight"

	const callers = 16
	var admitted int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if s.inboxSingleFlight(key) {
				atomic.AddInt32(&admitted, 1)
				time.Sleep(15 * time.Millisecond) // hold the key like real work does
				s.inboxSingleFlightRelease(key)
			}
		}()
	}
	close(start)
	wg.Wait()

	if admitted != 1 {
		t.Fatalf("single-flight admitted %d concurrent callers for one key; want exactly 1", admitted)
	}

	// The key must be free again so a later, legitimate review can proceed.
	if !s.inboxSingleFlight(key) {
		t.Fatal("single-flight key leaked after release; a later review would be blocked forever")
	}
	s.inboxSingleFlightRelease(key)

	// Distinct attempts are independent.
	if !s.inboxSingleFlight("review-queue:att-a") || !s.inboxSingleFlight("review-queue:att-b") {
		t.Fatal("single-flight keys for different attempts must not block each other")
	}
	s.inboxSingleFlightRelease("review-queue:att-a")
	s.inboxSingleFlightRelease("review-queue:att-b")
}
