package server

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func TestInboxRequestFailedAccountsIdempotent(t *testing.T) {
	ctx1 := withInboxRequestFailedAccounts(context.Background())
	state1, ok := ctx1.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts)
	if !ok || state1 == nil {
		t.Fatal("expected failed-accounts state to be attached to context")
	}

	markInboxRequestFailedAccount(ctx1, "acct-1")

	ctx2 := withInboxRequestFailedAccounts(ctx1)
	state2, ok := ctx2.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts)
	if !ok || state2 != state1 {
		t.Fatal("expected withInboxRequestFailedAccounts to be idempotent and retain the same state pointer")
	}
	if !isInboxRequestFailedAccount(ctx2, "acct-1") {
		t.Fatal("expected acct-1 to remain marked failed after calling withInboxRequestFailedAccounts again")
	}

	// Marking through the derived context updates the shared request state.
	markInboxRequestFailedAccount(ctx2, "acct-2")
	if !isInboxRequestFailedAccount(ctx1, "acct-2") {
		t.Fatal("expected acct-2 marked on derived context to be visible on original context")
	}
}

func TestInboxRequestFailedAccountsTable(t *testing.T) {
	tests := []struct {
		name      string
		withState bool
		markIDs   []string
		checkID   string
		want      bool
	}{
		{
			name:      "no state on context returns false",
			withState: false,
			markIDs:   []string{"acct-1"},
			checkID:   "acct-1",
			want:      false,
		},
		{
			name:      "no state with empty accountID returns false",
			withState: false,
			markIDs:   []string{""},
			checkID:   "",
			want:      false,
		},
		{
			name:      "empty accountID is ignored when state exists",
			withState: true,
			markIDs:   []string{""},
			checkID:   "",
			want:      false,
		},
		{
			name:      "marked account returns true",
			withState: true,
			markIDs:   []string{"acct-1"},
			checkID:   "acct-1",
			want:      true,
		},
		{
			name:      "unmarked other account returns false",
			withState: true,
			markIDs:   []string{"acct-1"},
			checkID:   "acct-2",
			want:      false,
		},
		{
			name:      "multiple marked accounts preserve each entry",
			withState: true,
			markIDs:   []string{"acct-1", "", "acct-3"},
			checkID:   "acct-3",
			want:      true,
		},
		{
			name:      "empty check with marked accounts returns false",
			withState: true,
			markIDs:   []string{"acct-1"},
			checkID:   "",
			want:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.withState {
				ctx = withInboxRequestFailedAccounts(ctx)
			}
			for _, id := range tc.markIDs {
				markInboxRequestFailedAccount(ctx, id)
			}
			if got := isInboxRequestFailedAccount(ctx, tc.checkID); got != tc.want {
				t.Fatalf("isInboxRequestFailedAccount(%q) = %v, want %v", tc.checkID, got, tc.want)
			}
		})
	}
}

func TestInboxFailoverStateConcurrentReadWrite(t *testing.T) {
	ctx := withInboxRequestFailedAccounts(context.Background())
	const workers = 32
	const perWorker = 50

	var wg sync.WaitGroup
	wg.Add(workers * 2)

	for w := range workers {
		go func(worker int) {
			defer wg.Done()
			for i := range perWorker {
				id := fmt.Sprintf("acct-%d-%d", worker, i)
				markInboxRequestFailedAccount(ctx, id)
				if !isInboxRequestFailedAccount(ctx, id) {
					t.Errorf("expected %q to be marked failed immediately after mark", id)
				}
			}
		}(w)
		go func(worker int) {
			defer wg.Done()
			for i := range perWorker {
				_ = isInboxRequestFailedAccount(ctx, fmt.Sprintf("acct-%d-%d", worker, i))
				_ = isInboxRequestFailedAccount(ctx, "")
			}
		}(w)
	}

	wg.Wait()

	for w := range workers {
		for i := range perWorker {
			id := fmt.Sprintf("acct-%d-%d", w, i)
			if !isInboxRequestFailedAccount(ctx, id) {
				t.Fatalf("expected %q to remain marked failed after concurrent writes", id)
			}
		}
	}
}
