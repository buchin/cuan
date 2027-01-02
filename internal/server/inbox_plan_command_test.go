package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestParseSlashCommand(t *testing.T) {
	cases := []struct {
		in        string
		wantCmd   string
		wantFocus string
		wantOK    bool
	}{
		{"/plan", "plan", "", true},
		{"  /plan  ", "plan", "", true},
		{"/PLAN", "plan", "", true},
		{"/plan mobile UX", "plan", "mobile UX", true},
		{"/plan\nperbaiki onboarding", "plan", "perbaiki onboarding", true},
		{"/status", "status", "", true},
		{"/STATUS room ini", "status", "room ini", true},
		{"/review", "review", "", true},
		{"/review halaman settings", "review", "halaman settings", true},
		{"/retro", "retro", "", true},
		{"/retro sprint ini", "retro", "sprint ini", true},
		{"/planning", "", "", false},
		{"/plan/foo", "", "", false},
		{"/status/foo", "", "", false},
		{"/unknown", "", "", false},
		{"check /plan later", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range cases {
		cmd, focus, ok := parseSlashCommand(tc.in)
		if ok != tc.wantOK || cmd != tc.wantCmd || focus != tc.wantFocus {
			t.Fatalf("parseSlashCommand(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.in, cmd, focus, ok, tc.wantCmd, tc.wantFocus, tc.wantOK)
		}
	}
}

func TestInboxSlashCommandContext(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	roomID := "91000000-0000-4000-8000-000000000777"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Slash command test",
		Topic:     "agent:agent_cuan",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id      string
		content string
		wantCmd string
		wantLbl string
		wantFoc string
	}{
		{"91000000-0000-4000-8000-000000000778", "/plan prioritas onboarding", "plan", "SPRINT PLANNING MODE (/plan)", "prioritas onboarding"},
		{"91000000-0000-4000-8000-000000000779", "/status", "status", "SPRINT STATUS MODE (/status)", ""},
		{"91000000-0000-4000-8000-000000000780", "/review halaman inbox", "review", "WORK REVIEW MODE (/review)", "halaman inbox"},
		{"91000000-0000-4000-8000-000000000781", "/retro sprint ini", "retro", "SPRINT RETROSPECTIVE MODE (/retro)", "sprint ini"},
	}
	for _, tc := range cases {
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID:         tc.id,
			RoomID:     roomID,
			AuthorType: "user",
			AuthorID:   "operator_user",
			AuthorName: "Owner",
			Content:    tc.content,
			CreatedAt:  now,
			UpdatedAt:  now,
		}); err != nil {
			t.Fatal(err)
		}
		cmd, got := s.inboxSlashCommandContext(ctx, db.InboxRequest{
			RoomID:    roomID,
			MessageID: tc.id,
			OwnerID:   "operator_user",
			AgentID:   "agent_cuan",
		})
		if cmd != tc.wantCmd || !strings.Contains(got, tc.wantLbl) || (tc.wantFoc != "" && !strings.Contains(got, tc.wantFoc)) {
			t.Fatalf("inboxSlashCommandContext(%q) = (%q, %q), want cmd=%q label=%q focus=%q", tc.content, cmd, got, tc.wantCmd, tc.wantLbl, tc.wantFoc)
		}
	}
}
