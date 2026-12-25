package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestPublishTaskArtifactsDeduplicatesIdenticalRoomFiles(t *testing.T) {
	t.Setenv("CUAN_ATTACHMENTS_DIR", t.TempDir())
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	roomID := db.GenerateUUID()
	srcMsgID := db.GenerateUUID()
	owner := "owner-1"
	file1 := db.GenerateUUID()
	file2 := db.GenerateUUID()
	file3 := db.GenerateUUID()
	now := time.Now().UTC()
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj-1", Title: "Dedup Test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	makeDetail := func(attID string) *task.TaskDetailResponse {
		return &task.TaskDetailResponse{
			Task: task.Task{
				ID:              "task-1",
				ProjectID:       "proj-1",
				SourceRoomID:    roomID,
				SourceMessageID: srcMsgID,
				AssignedAgent:   db.AgentIDCuan,
			},
			LatestAttempt: &task.TaskAttempt{ID: attID},
		}
	}
	makeArtifact := func(id, name string, data []byte) preparedTaskArtifact {
		return preparedTaskArtifact{
			attachment: conversationAttachment{
				ID:   id,
				Name: name,
				Type: "image/png",
				Size: int64(len(data)),
			},
			data: data,
		}
	}

	imgV1 := []byte("png-bytes-v1")
	imgV2 := []byte("png-bytes-v2")

	// First delivery posts screenshot v1.
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_1"), owner, []preparedTaskArtifact{
		makeArtifact(file1, "verify-390.png", imgV1),
	}); err != nil {
		t.Fatal(err)
	}

	// Second attempt with identical filename & bytes is skipped (no duplicate message or file).
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_2"), owner, []preparedTaskArtifact{
		makeArtifact(file2, "verify-390.png", imgV1),
	}); err != nil {
		t.Fatal(err)
	}
	msgs, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message after duplicate delivery, got %d", len(msgs))
	}
	if _, _, err := loadAttachment(owner, file2); !os.IsNotExist(err) && err == nil {
		t.Fatal("duplicate artifact file-2 must not be persisted")
	}

	// Third attempt with same filename but updated bytes IS delivered.
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_3"), owner, []preparedTaskArtifact{
		makeArtifact(file3, "verify-390.png", imgV2),
	}); err != nil {
		t.Fatal(err)
	}
	msgs, err = repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages after changed bytes delivery, got %d", len(msgs))
	}
}

func TestPublishTaskArtifactsCoalescesUpdatedPlainTextLogsInPlace(t *testing.T) {
	t.Setenv("CUAN_ATTACHMENTS_DIR", t.TempDir())
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	srv := &Server{projectStudioRepo: repo}

	roomID := db.GenerateUUID()
	srcMsgID := db.GenerateUUID()
	owner := "owner-1"
	log1 := db.GenerateUUID()
	log2 := db.GenerateUUID()
	now := time.Now().UTC()
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj-1", Title: "Log Coalesce Test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	makeDetail := func(attID string) *task.TaskDetailResponse {
		return &task.TaskDetailResponse{
			Task: task.Task{
				ID:              "task-log",
				ProjectID:       "proj-1",
				SourceRoomID:    roomID,
				SourceMessageID: srcMsgID,
				AssignedAgent:   db.AgentIDCuan,
			},
			LatestAttempt: &task.TaskAttempt{ID: attID},
		}
	}
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_1"), owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: log1, Name: "test-output.txt", Type: "text/plain", Size: 10}, data: []byte("run 0.021s")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_2"), owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: log2, Name: "test-output.txt", Type: "text/plain", Size: 10}, data: []byte("run 0.028s")},
	}); err != nil {
		t.Fatal(err)
	}
	msgs, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 coalesced log message, got %d", len(msgs))
	}
	_, attIDs := decodeAttachmentMessage(msgs[0].Content)
	if len(attIDs) != 1 || attIDs[0] != log2 {
		t.Fatalf("expected coalesced message to reference newest log %s, got %v", log2, attIDs)
	}
}
