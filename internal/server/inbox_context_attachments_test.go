package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestInboxContextPreservesAttachmentIDsOutsideRecentHistoryWindow(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Task with earlier files"}); err != nil {
		t.Fatal(err)
	}

	writeAttachment := func(name, body string) conversationAttachment {
		t.Helper()
		attachment := conversationAttachment{ID: db.GenerateUUID(), Name: name, Type: "image/png", Size: int64(len(body))}
		dir, err := attachmentDirectory("owner", attachment.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		metadata, err := json.Marshal(attachment)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "metadata.json"), metadata, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "content"+filepath.Ext(name)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return attachment
	}

	oldFile := writeAttachment("daily-ship-log-preview.png", "PRIVATE_FILE_CONTENT_SENTINEL")
	currentFile := writeAttachment("current-reference.png", "CURRENT_FILE_CONTENT_SENTINEL")
	futureFile := writeAttachment("future-private-reference.png", "FUTURE_FILE_CONTENT_SENTINEL")
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "agent_cuan",
		Content: encodeAttachmentMessage("Files from an earlier work session", []string{oldFile.ID}), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 22; i++ {
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
			Content: "Follow-up " + strings.Repeat("detail ", 4), CreatedAt: now.Add(time.Duration(i+1) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}

	requestAt := now.Add(30 * time.Minute)
	request := db.InboxRequest{
		RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		OwnerID: "owner", AgentID: "agent_cuan", State: "queued", CreatedAt: requestAt, Deadline: requestAt.Add(time.Hour),
	}
	store := s.projectStudioRepo.(db.InboxLifecycleRepository)
	if _, _, err := store.AcceptInboxRequest(ctx, request, &db.ProjectMessage{
		ID: request.MessageID, RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
		Content:   encodeAttachmentMessage("Use the current reference if it helps", []string{currentFile.ID}),
		CreatedAt: requestAt, UpdatedAt: requestAt,
	}); err != nil {
		t.Fatal(err)
	}
	futureRequest := db.InboxRequest{
		RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		OwnerID: "owner", AgentID: "agent_cuan", State: "queued", CreatedAt: requestAt.Add(time.Minute), Deadline: requestAt.Add(2 * time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, futureRequest, &db.ProjectMessage{
		ID: futureRequest.MessageID, RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
		Content:   encodeAttachmentMessage("A later file must not leak into the earlier turn", []string{futureFile.ID}),
		CreatedAt: futureRequest.CreatedAt, UpdatedAt: futureRequest.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}

	prompt, err := s.inboxContext(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, oldFile.ID) || !strings.Contains(prompt, oldFile.Name) {
		t.Fatalf("historical attachment is not discoverable for an approval handoff:\n%s", prompt)
	}
	if !strings.Contains(prompt, currentFile.ID) {
		t.Fatalf("attachment IDs from recent turns were discarded:\n%s", prompt)
	}
	if strings.Contains(prompt, futureFile.ID) || strings.Contains(prompt, futureFile.Name) {
		t.Fatalf("a later attachment leaked into an earlier coordinator turn:\n%s", prompt)
	}
	if strings.Contains(prompt, "Files from an earlier work session") {
		t.Fatalf("old message text escaped the bounded history window:\n%s", prompt)
	}
	if strings.Contains(prompt, "PRIVATE_FILE_CONTENT_SENTINEL") || strings.Contains(prompt, "CURRENT_FILE_CONTENT_SENTINEL") || strings.Contains(prompt, "FUTURE_FILE_CONTENT_SENTINEL") {
		t.Fatalf("attachment contents leaked into coordinator context:\n%s", prompt)
	}
}
