package deploycheckout

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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

func TestLockProjectContextRespectsExternalFlock(t *testing.T) {
	projectID := "test-flock-" + t.Name()
	digest := sha256.Sum256([]byte("cuan-deploy-checkout\x00" + projectID))
	lockPath := filepath.Join(os.TempDir(), fmt.Sprintf("cuan-deploy-lock-%x.lock", digest[:16]))
	t.Cleanup(func() { _ = os.Remove(lockPath) })

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := LockProjectContext(ctx, projectID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while external flock is held, got %v", err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatalf("unlock flock: %v", err)
	}
	unlock, err := LockProjectContext(context.Background(), projectID)
	if err != nil {
		t.Fatalf("expected LockProjectContext to succeed after flock released, got %v", err)
	}
	unlock()
}

func TestPackageCacheEnvRespectsExistingAndCreatesDirs(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "repo")
	if err := os.MkdirAll(source, 0755); err != nil {
		t.Fatalf("mkdir source: %v", err)
	}

	got := PackageCacheEnv(source, nil)
	if len(got) != 2 {
		t.Fatalf("expected 2 cache env vars, got %v", got)
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "npm_config_cache=") || !strings.Contains(joined, "COMPOSER_CACHE_DIR=") {
		t.Fatalf("missing expected cache vars: %v", got)
	}

	gotPreserved := PackageCacheEnv(source, []string{"npm_config_cache=/custom/npm"})
	if len(gotPreserved) != 1 || !strings.HasPrefix(gotPreserved[0], "COMPOSER_CACHE_DIR=") {
		t.Fatalf("expected existing npm_config_cache to be preserved, got %v", gotPreserved)
	}
}
