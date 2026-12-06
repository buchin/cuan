package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

// A conversation the owner marked done must come back to the Discussion tab as
// soon as the customer or owner writes again. Staying in Done hides a message
// that still needs a reply.
func TestContactsReopenResolvedRoomOnNewReply(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	repo := srv.projectStudioRepo

	roomID := db.GenerateUUID()
	now := time.Now().UTC().Add(-time.Hour)
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Resolved conversation", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	answer := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorName: "Cuan", Content: "Pekerjaan selesai.", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateMessage(ctx, answer); err != nil {
		t.Fatal(err)
	}
	resolvedAt := now.Add(time.Minute)
	if err := repo.SetRoomResolved(ctx, roomID, &resolvedAt); err != nil {
		t.Fatal(err)
	}

	readContacts := func() (ChatContact, bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/chat/contacts?view=list", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("contacts request failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		for _, contact := range resp.Contacts {
			if contact.ConversationID == roomID || contact.ID == roomID {
				return contact, true
			}
		}
		return ChatContact{}, false
	}

	if contact, ok := readContacts(); !ok || !contact.Resolved {
		t.Fatalf("expected the room to be done after resolving, got %+v (found=%v)", contact, ok)
	}

	// The customer replies after the conversation was resolved.
	reply := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "user", AuthorName: "Customer", Content: "Masih ada pertanyaan lanjutan.", CreatedAt: resolvedAt.Add(time.Minute), UpdatedAt: resolvedAt.Add(time.Minute)}
	if err := repo.CreateMessage(ctx, reply); err != nil {
		t.Fatal(err)
	}

	contact, ok := readContacts()
	if !ok {
		t.Fatal("conversation disappeared from contacts")
	}
	if contact.Resolved {
		t.Fatal("a new customer reply must reopen the conversation instead of staying in Done")
	}
}
