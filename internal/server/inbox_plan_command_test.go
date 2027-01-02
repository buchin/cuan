package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestParsePlanCommand(t *testing.T) {
	cases := []struct {
		in        string
		wantFocus string
		wantOK    bool
	}{
		{"/plan", "", true},
		{"  /plan  ", "", true},
		{"/PLAN", "", true},
		{"/plan mobile UX", "mobile UX", true},
		{"/plan\nperbaiki onboarding", "perbaiki onboarding", true},
		{"/planning", "", false},
		{"/plan/foo", "", false},
		{"check /plan later", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		focus, ok := parsePlanCommand(tc.in)
		if ok != tc.wantOK || focus != tc.wantFocus {
			t.Fatalf("parsePlanCommand(%q) = (%q, %v), want (%q, %v)", tc.in, focus, ok, tc.wantFocus, tc.wantOK)
		}
	}
}

func TestInboxPlanCommandContext(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	roomID := "91000000-0000-4000-8000-000000000777"
	msgID := "91000000-0000-4000-8000-000000000778"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Sprint planning test",
		Topic:     "agent:agent_cuan",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         msgID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "/plan prioritas onboarding",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	got := s.inboxPlanCommandContext(ctx, db.InboxRequest{
		RoomID:    roomID,
		MessageID: msgID,
		OwnerID:   "operator_user",
		AgentID:   "agent_cuan",
	})
	if !strings.Contains(got, "Sprint Planning mode (/plan)") || !strings.Contains(got, "prioritas onboarding") {
		t.Fatalf("unexpected plan command context: %q", got)
	}
}
