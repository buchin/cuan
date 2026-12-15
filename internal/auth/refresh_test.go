package auth

import (
	"context"
	"testing"
)

func TestLoginRememberRefreshRotation(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore())
	if _, err := svc.Setup(ctx, "owner@example.com", "securePassword123"); err != nil {
		t.Fatal(err)
	}

	plain, err := svc.Login(ctx, "owner@example.com", "securePassword123")
	if err != nil {
		t.Fatal(err)
	}
	if plain.RefreshToken != "" {
		t.Fatal("plain login must not issue a refresh token")
	}

	resp, err := svc.LoginRemember(ctx, "owner@example.com", "securePassword123", true)
	if err != nil {
		t.Fatal(err)
	}
	if resp.RefreshToken == "" {
		t.Fatal("remembered login issued no refresh token")
	}
	// A refresh token is not an access token.
	if _, err := svc.ValidateToken(ctx, resp.RefreshToken); err == nil {
		t.Fatal("refresh token accepted as access token")
	}
	if _, err := svc.ValidateToken(ctx, resp.Token); err != nil {
		t.Fatalf("access token rejected: %v", err)
	}

	refreshed, err := svc.Refresh(ctx, resp.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.RefreshToken == "" || refreshed.RefreshToken == resp.RefreshToken {
		t.Fatal("refresh did not rotate the refresh token")
	}
	if _, err := svc.ValidateToken(ctx, refreshed.Token); err != nil {
		t.Fatalf("refreshed access token rejected: %v", err)
	}
	// Single-use: replaying the consumed token fails.
	if _, err := svc.Refresh(ctx, resp.RefreshToken); err == nil {
		t.Fatal("consumed refresh token accepted again")
	}
	// The rotated token works.
	if _, err := svc.Refresh(ctx, refreshed.RefreshToken); err != nil {
		t.Fatalf("rotated refresh token rejected: %v", err)
	}
	if _, err := svc.Refresh(ctx, "not-a-real-token"); err == nil {
		t.Fatal("bogus refresh token accepted")
	}
}
