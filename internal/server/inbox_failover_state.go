package server

import (
	"context"
	"sync"
)

type inboxRequestFailedAccountsKey struct{}

type inboxRequestFailedAccounts struct {
	mu       sync.Mutex
	accounts map[string]bool
}

func withInboxRequestFailedAccounts(ctx context.Context) context.Context {
	if _, ok := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); ok {
		return ctx
	}
	return context.WithValue(ctx, inboxRequestFailedAccountsKey{}, &inboxRequestFailedAccounts{accounts: map[string]bool{}})
}

func markInboxRequestFailedAccount(ctx context.Context, accountID string) {
	if accountID == "" {
		return
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		state.accounts[accountID] = true
		state.mu.Unlock()
	}
}

func isInboxRequestFailedAccount(ctx context.Context, accountID string) bool {
	if accountID == "" {
		return false
	}
	if state, _ := ctx.Value(inboxRequestFailedAccountsKey{}).(*inboxRequestFailedAccounts); state != nil {
		state.mu.Lock()
		failed := state.accounts[accountID]
		state.mu.Unlock()
		return failed
	}
	return false
}
