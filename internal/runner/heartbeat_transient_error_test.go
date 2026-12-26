package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

type stubTransientLeaseStore struct {
	*MemoryStore
	err error
}

func (s *stubTransientLeaseStore) RenewLeaseWithActivity(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration, activeProgress bool, deadlineExtension, maxCeiling time.Duration) (bool, *time.Time, error) {
	return false, nil, s.err
}

func (s *stubTransientLeaseStore) RenewLease(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration) (bool, error) {
	return false, s.err
}

func TestHeartbeatDoesNotCancelOnTransientRenewError(t *testing.T) {
	ctx := context.Background()
	store := &stubTransientLeaseStore{
		MemoryStore: NewMemoryStore(nil),
		err:         errors.New("driver: bad connection"),
	}
	svc := &RunnerService{store: store}

	resp, err := svc.Heartbeat(ctx, HeartbeatRequest{
		RunnerID:         "runner-01",
		CurrentAttemptID: "att_healthy",
		ActiveAttemptIDs: []string{"att_healthy"},
	}, 2*time.Minute)
	if err != nil {
		t.Fatalf("Heartbeat returned error: %v", err)
	}
	if resp.ShouldCancel || len(resp.CanceledAttemptIDs) != 0 {
		t.Fatalf("transient renew error must not cancel healthy attempt: %+v", resp)
	}

	store.err = task.ErrAttemptFinal
	resp, err = svc.Heartbeat(ctx, HeartbeatRequest{
		RunnerID:         "runner-01",
		CurrentAttemptID: "att_final",
		ActiveAttemptIDs: []string{"att_final"},
	}, 2*time.Minute)
	if err != nil {
		t.Fatalf("Heartbeat returned error: %v", err)
	}
	if !resp.ShouldCancel || len(resp.CanceledAttemptIDs) != 1 || resp.CanceledAttemptIDs[0] != "att_final" {
		t.Fatalf("ErrAttemptFinal should still cancel attempt: %+v", resp)
	}
}
