package auth

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPersonalAccessTokenLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store)

	setupResp, err := svc.Setup(ctx, "owner@example.com", "strong-password-123")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	ownerID := setupResp.Owner.ID

	// Create a non-expiring token
	item, rawToken, err := svc.CreatePersonalAccessToken(ctx, ownerID, "Fural Agent", 0)
	if err != nil {
		t.Fatalf("create PAT: %v", err)
	}
	if !strings.HasPrefix(rawToken, PersonalAccessTokenPrefix) {
		t.Fatalf("expected prefix %q, got %q", PersonalAccessTokenPrefix, rawToken)
	}
	if item.TokenHash == rawToken || item.TokenPrefix == rawToken {
		t.Fatalf("token hash or prefix leaked raw token")
	}

	// Validate authenticates the owner
	owner, err := svc.ValidateToken(ctx, rawToken)
	if err != nil || owner.ID != ownerID {
		t.Fatalf("expected valid owner %s, got owner=%v err=%v", ownerID, owner, err)
	}

	// List hides token hash and shows prefix
	list, err := svc.ListPersonalAccessTokens(ctx, ownerID)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 listed token, got %d (err=%v)", len(list), err)
	}
	if list[0].TokenHash != "" {
		t.Fatalf("list leaked token hash")
	}

	// Another owner cannot revoke this token
	if err := svc.RevokePersonalAccessToken(ctx, "other-owner", item.ID); err == nil {
		t.Fatal("expected cross-owner revoke to fail")
	}

	// Expired token is rejected
	expItem, expRaw, err := svc.CreatePersonalAccessToken(ctx, ownerID, "Expired", 1)
	if err != nil {
		t.Fatalf("create expiring PAT: %v", err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	store.personalAccessTokens[expItem.TokenHash].ExpiresAt = &past
	if _, err := svc.ValidateToken(ctx, expRaw); err == nil {
		t.Fatal("expected expired PAT to fail validation")
	}

	// Revoking immediately invalidates the token
	if err := svc.RevokePersonalAccessToken(ctx, ownerID, item.ID); err != nil {
		t.Fatalf("revoke PAT: %v", err)
	}
	if _, err := svc.ValidateToken(ctx, rawToken); err == nil {
		t.Fatal("expected revoked PAT to fail validation")
	}
	listAfter, err := svc.ListPersonalAccessTokens(ctx, ownerID)
	if err != nil {
		t.Fatalf("list after revoke: %v", err)
	}
	if len(listAfter) != 1 || listAfter[0].ID != expItem.ID {
		t.Fatalf("expected revoked token excluded from list, got %+v", listAfter)
	}
}
