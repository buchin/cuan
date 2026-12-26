package deploycheckout

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockProjectContextSerializesSameProject(t *testing.T) {
	projectID := "test-serialize-" + t.Name()
	var active atomic.Int32
	var maxActive atomic.Int32

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := LockProjectContext(context.Background(), projectID)
			if err != nil {
				t.Errorf("LockProjectContext unexpected error: %v", err)
				return
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			active.Add(-1)
			unlock()
			unlock() // idempotent
		}()
	}
	wg.Wait()

	if got := maxActive.Load(); got != 1 {
		t.Fatalf("expected max concurrency 1 for same project, got %d", got)
	}
}

func TestLockProjectContextAllowsDifferentProjectsAndCancels(t *testing.T) {
	projA := "test-a-" + t.Name()
	projB := "test-b-" + t.Name()

	unlockA, err := LockProjectContext(context.Background(), projA)
	if err != nil {
		t.Fatalf("LockProjectContext(projA): %v", err)
	}
	defer unlockA()

	unlockB, err := LockProjectContext(context.Background(), projB)
	if err != nil {
		t.Fatalf("LockProjectContext(projB) should not block on projA: %v", err)
	}
	unlockB()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = LockProjectContext(ctx, projA)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded waiting on projA, got %v", err)
	}
}
