package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestCustomerCredentialContextPreservesOwnerEvidenceAndProtectsAutomation(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := t.Context()
	room := &db.ProjectRoom{Title: "Customer support", ProjectID: "default", Topic: "fixture-product"}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	password := "fixture-password-4367"
	diagnosis := "Deploy fails on step three after following the installation guide."
	now := time.Now().UTC()
	msgs := []db.ProjectMessage{
		{AuthorType: "user", AuthorID: "fixture-visitor", Content: "password :"},
		{AuthorType: "user", AuthorID: "fixture-visitor", Content: password},
		{AuthorType: "user", AuthorID: "fixture-visitor", Content: diagnosis},
		{AuthorType: "user", AuthorID: "operator_user", Content: "@cuan investigate and fix"},
	}
	for i := range msgs {
		msg := &msgs[i]
		msg.ID, msg.RoomID = db.GenerateUUID(), room.ID
		msg.CreatedAt = now.Add(time.Duration(i) * time.Second)
		if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v1/chat/conversations/" + room.ID + "/messages"
	raw := call(http.MethodGet, path, "")
	if raw.Code != http.StatusOK || !strings.Contains(raw.Body.String(), password) {
		t.Fatal("the owner lost access to the original message")
	}
	safe := call(http.MethodGet, path+"?redact_customer_credentials=1&limit=3", "")
	if safe.Code != http.StatusOK || strings.Contains(safe.Body.String(), password) ||
		!strings.Contains(safe.Body.String(), customerCredentialRedacted) || !strings.Contains(safe.Body.String(), diagnosis) {
		t.Fatal("projected history did not protect the password across pagination and retain diagnosis")
	}
	q := db.InboxRequest{RoomID: room.ID, MessageID: msgs[3].ID, CreatedAt: msgs[3].CreatedAt}
	prompt, err := s.inboxContext(ctx, q)
	if err != nil || strings.Contains(prompt, password) || !strings.Contains(prompt, diagnosis) || !strings.Contains(prompt, "@cuan investigate and fix") {
		t.Fatalf("the coordinator did not receive the safe investigation context: %v", err)
	}
	stored, err := s.projectStudioRepo.GetMessageByID(ctx, msgs[1].ID)
	if err != nil || stored == nil || stored.Content != password {
		t.Fatal("credential projection changed original supporting evidence")
	}
}
