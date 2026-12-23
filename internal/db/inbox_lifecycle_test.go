package db

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestInboxLifecycleFIFOAndCancellation(t *testing.T) {
	ctx := context.Background()
	r := NewMemoryProjectStudioRepository()
	room := GenerateUUID()
	now := time.Now().UTC()
	accept := func(offset time.Duration) InboxRequest {
		q := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "same", State: "queued", CreatedAt: now.Add(offset), Deadline: now.Add(time.Hour)}
		m := &ProjectMessage{ID: q.MessageID, RoomID: room, Content: "fixture", CreatedAt: q.CreatedAt}
		if _, fresh, e := r.AcceptInboxRequest(ctx, q, m); e != nil || !fresh {
			t.Fatal(e)
		}
		return q
	}
	first := accept(0)
	second := accept(time.Millisecond)
	if _, ok, e := r.ClaimInboxRequest(ctx, room, second.RequestID); e != nil || ok {
		t.Fatal("overtook FIFO head", e)
	}
	winners := 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, e := r.ClaimInboxRequest(ctx, room, first.RequestID); e != nil {
				t.Error(e)
			} else if ok {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if winners != 1 {
		t.Fatal("claim winners", winners)
	}
	if err := r.AppendInboxStep(ctx, room, first.RequestID, "provider", "Waiting for fixture"); err != nil {
		t.Fatal(err)
	}
	if _, e := r.CancelInboxRequest(ctx, room, first.RequestID); e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := r.ClaimInboxRequest(ctx, room, second.RequestID); ok {
		t.Fatal("started while cancellation pending")
	}
	first.State = "completed"
	if e := r.FinishInboxRequest(ctx, first, &ProjectMessage{ID: first.ReplyID, RoomID: room, Content: "late output"}); e != nil {
		t.Fatal(e)
	}
	all, _ := r.ListInboxRequests(ctx, room)
	if all[0].State != "cancelled" || len(all[0].Steps) != 2 || all[0].Steps[1].Kind != "finished" {
		t.Fatalf("lost cancellation/steps: %+v", all[0])
	}
	messages, _ := r.ListMessagesByRoomID(ctx, room)
	if len(messages) != 2 {
		t.Fatal("persisted late cancelled reply", len(messages))
	}
	if _, ok, e := r.ClaimInboxRequest(ctx, room, second.RequestID); e != nil || !ok {
		t.Fatal("FIFO did not continue", e)
	}
	first.State = "running"
	if e := r.FinishInboxRequest(ctx, first, nil); e != nil {
		t.Fatal(e)
	}
	all, _ = r.ListInboxRequests(ctx, room)
	if all[0].State != "cancelled" {
		t.Fatal("revived terminal state")
	}
	// Snapshot mutation must not change stored history.
	all[0].Steps[0].Text = "modified"
	all, _ = r.ListInboxRequests(ctx, room)
	if all[0].Steps[0].Text == "modified" {
		t.Fatal("shared mutable snapshot")
	}
}
func TestInboxLifecycleQueueCapacityAndIdempotency(t *testing.T) {
	ctx := context.Background()
	r := NewMemoryProjectStudioRepository()
	room := GenerateUUID()
	var original InboxRequest
	for i := 0; i < 20; i++ {
		q := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), State: "queued", PayloadHash: "same", CreatedAt: time.Now()}
		if i == 0 {
			original = q
		}
		if _, _, e := r.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: room}); e != nil {
			t.Fatal(e)
		}
	}
	if _, fresh, e := r.AcceptInboxRequest(ctx, original, &ProjectMessage{}); e != nil || fresh {
		t.Fatal("retry blocked at capacity", e)
	}
	original.PayloadHash = "different"
	if _, _, e := r.AcceptInboxRequest(ctx, original, &ProjectMessage{}); !errors.Is(e, ErrInboxRequestConflict) {
		t.Fatal("conflict not rejected", e)
	}
	original.RequestID = GenerateUUID()
	if _, _, e := r.AcceptInboxRequest(ctx, original, &ProjectMessage{}); !errors.Is(e, ErrInboxQueueFull) {
		t.Fatal("capacity not enforced", e)
	}
}

func TestInboxRequestReadsProjectExpiredStateWithoutMutatingIt(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectStudioRepository()
	room := GenerateUUID()
	now := time.Now().UTC()
	running := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "running", State: "running", SafeError: "original", CreatedAt: now.Add(-time.Minute), Deadline: now.Add(time.Hour)}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, running, &ProjectMessage{ID: running.MessageID, RoomID: room, CreatedAt: running.CreatedAt}); err != nil || !fresh {
		t.Fatal("accept expired-running fixture", fresh, err)
	}
	queued := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "queued", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, queued, &ProjectMessage{ID: queued.MessageID, RoomID: room, CreatedAt: now}); err != nil || !fresh {
		t.Fatal("accept queued fixture", fresh, err)
	}
	repo.mu.Lock()
	storedRunning := repo.requests[room+running.RequestID]
	storedRunning.Deadline = now.Add(-time.Second)
	repo.requests[room+running.RequestID] = storedRunning
	repo.mu.Unlock()

	rows, err := repo.ListInboxRequests(ctx, room)
	if err != nil || len(rows) != 2 || rows[0].State != "interrupted" || rows[0].SafeError != interruptedInbox {
		t.Fatal("list did not project expired request", rows, err)
	}
	state, err := repo.GetInboxRequestState(ctx, room, running.RequestID)
	if err != nil || state != "interrupted" {
		t.Fatal("state read did not project timeout", state, err)
	}
	repo.mu.RLock()
	stored := repo.requests[room+running.RequestID]
	repo.mu.RUnlock()
	if stored.State != "running" || stored.SafeError != "original" {
		t.Fatal("read-only history read mutated the stored request", stored)
	}

	if _, claimed, err := repo.ClaimInboxRequest(ctx, room, queued.RequestID); err != nil || !claimed {
		t.Fatal("claim did not expire stale request and continue FIFO", claimed, err)
	}
	repo.mu.RLock()
	stored = repo.requests[room+running.RequestID]
	repo.mu.RUnlock()
	if stored.State != "interrupted" || stored.SafeError != interruptedInbox {
		t.Fatal("claim did not materialize timeout before admission", stored)
	}
	repo.mu.Lock()
	storedQueued := repo.requests[room+queued.RequestID]
	storedQueued.Deadline = now.Add(-time.Second)
	repo.requests[room+queued.RequestID] = storedQueued
	repo.mu.Unlock()
	next := InboxRequest{RoomID: room, RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "next", State: "queued", CreatedAt: now.Add(time.Second), Deadline: now.Add(time.Hour)}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, next, &ProjectMessage{ID: next.MessageID, RoomID: room, CreatedAt: next.CreatedAt}); err != nil || !fresh {
		t.Fatal("accept did not reconcile expired request", fresh, err)
	}
	repo.mu.RLock()
	storedQueued = repo.requests[room+queued.RequestID]
	repo.mu.RUnlock()
	if storedQueued.State != "interrupted" {
		t.Fatal("accept did not materialize timeout before queue admission", storedQueued)
	}
}

func TestInboxFinishAfterDeadlineKeepsOutcomeUnconfirmed(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectStudioRepository()
	now := time.Now().UTC()
	q := InboxRequest{RoomID: GenerateUUID(), RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), PayloadHash: "late", State: "running", CreatedAt: now.Add(-time.Minute), Deadline: now.Add(-time.Second)}
	if _, fresh, err := repo.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, CreatedAt: q.CreatedAt}); err != nil || !fresh {
		t.Fatal("accept expired-running fixture", fresh, err)
	}
	q.State = "completed"
	if err := repo.FinishInboxRequest(ctx, q, &ProjectMessage{ID: q.ReplyID, RoomID: q.RoomID, AuthorType: "agent", Content: "late result", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ListInboxRequests(ctx, q.RoomID)
	if err != nil || len(rows) != 1 || rows[0].State != "interrupted" || !inboxHasExecutionReturn(rows[0].Steps) {
		t.Fatal("late executor result was assumed complete", rows, err)
	}
	messages, err := repo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil || len(messages) != 1 || messages[0].ID != q.MessageID {
		t.Fatal("late result was delivered after deadline", messages, err)
	}
}

func TestInboxFinalTimestampSurvivesFullTimeline(t *testing.T) {
	r := NewMemoryProjectStudioRepository()
	ctx := context.Background()
	now := time.Now().UTC()
	q := InboxRequest{RoomID: GenerateUUID(), RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	r.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, CreatedAt: now})
	q, _, _ = r.ClaimInboxRequest(ctx, q.RoomID, q.RequestID)
	for i := 0; i < 120; i++ {
		r.AppendInboxStep(ctx, q.RoomID, q.RequestID, "runtime_tool_started", "Fixture")
	}
	q.State = "interrupted"
	r.FinishInboxRequest(ctx, q, nil)
	all, _ := r.ListInboxRequests(ctx, q.RoomID)
	if len(all[0].Steps) != 100 || all[0].Steps[99].Kind != "finished" || all[0].Steps[99].Seq != 121 {
		t.Fatal("final timestamp lost at activity limit")
	}
	r.FinishInboxRequest(ctx, q, nil)
	all, _ = r.ListInboxRequests(ctx, q.RoomID)
	if len(all[0].Steps) != 100 {
		t.Fatal("duplicate final timestamp")
	}
}

func TestInboxClaimClearsPreviousCapacityReason(t *testing.T) {
	ctx := context.Background()
	r := NewMemoryProjectStudioRepository()
	now := time.Now()
	q := InboxRequest{RoomID: GenerateUUID(), RequestID: GenerateUUID(), MessageID: GenerateUUID(), ReplyID: GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour), SafeError: "Waiting for available AI capacity."}
	_, _, err := r.AcceptInboxRequest(ctx, q, &ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := r.ClaimInboxRequest(ctx, q.RoomID, q.RequestID)
	if err != nil || !ok || claimed.SafeError != "" {
		t.Fatal("running request retains stale wait reason", claimed, err)
	}
}
