package server

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestPublishTaskArtifactsDeduplicatesIdenticalRoomFiles(t *testing.T) {
	t.Setenv("CUAN_ATTACHMENTS_DIR", t.TempDir())
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	store := task.NewMemoryStore()
	srv := &Server{projectStudioRepo: repo, taskSvc: task.NewService(store, nil)}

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
	if len(msgs) != 0 {
		t.Fatalf("expected 0 ghost chat messages after artifact delivery, got %d", len(msgs))
	}
	activities, err := store.ListActivities(ctx, "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(activities) != 2 {
		t.Fatalf("expected 2 work_files activities (initial + reused), got %d", len(activities))
	}
	if _, _, err := loadAttachment(owner, file2); !os.IsNotExist(err) && err == nil {
		t.Fatal("duplicate artifact file-2 must not be persisted")
	}

	// Third attempt with same filename but updated bytes IS delivered as a new work_files activity.
	if err := srv.publishTaskArtifacts(ctx, makeDetail("att_3"), owner, []preparedTaskArtifact{
		makeArtifact(file3, "verify-390.png", imgV2),
	}); err != nil {
		t.Fatal(err)
	}
	msgs, err = repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected 0 ghost chat messages after changed bytes delivery, got %d", len(msgs))
	}
	activities, err = store.ListActivities(ctx, "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(activities) != 3 {
		t.Fatalf("expected 3 work_files activities after changed bytes delivery, got %d", len(activities))
	}
}

func TestPublishTaskArtifactsCoalescesUpdatedPlainTextLogsInPlace(t *testing.T) {
	t.Setenv("CUAN_ATTACHMENTS_DIR", t.TempDir())
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	store := task.NewMemoryStore()
	srv := &Server{projectStudioRepo: repo, taskSvc: task.NewService(store, nil)}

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
	if len(msgs) != 0 {
		t.Fatalf("expected 0 ghost chat messages for log artifacts, got %d", len(msgs))
	}
	activities, err := store.ListActivities(ctx, "task-log")
	if err != nil {
		t.Fatal(err)
	}
	if len(activities) != 2 {
		t.Fatalf("expected 2 attempt-scoped work_files activities, got %d", len(activities))
	}
	_, attIDs := decodeAttachmentMessage(activities[1].Message)
	if len(attIDs) != 1 || attIDs[0] != log2 {
		t.Fatalf("expected newest work_files activity to reference log %s, got %v", log2, attIDs)
	}
}

func TestPublishTaskArtifactsPreservesImmutableManifestForVerificationAndInspection(t *testing.T) {
	t.Setenv("CUAN_ATTACHMENTS_DIR", t.TempDir())
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	store := task.NewMemoryStore()
	srv := &Server{
		projectStudioRepo: repo,
		taskSvc:           task.NewService(store, nil),
	}

	roomID := db.GenerateUUID()
	srcMsgID := db.GenerateUUID()
	owner := "owner-1"
	now := time.Now().UTC()
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj-1", Title: "Immutable Manifest Test", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	item := &task.Task{
		ID:              "task-verify-manifest",
		ProjectID:       "proj-1",
		SourceRoomID:    roomID,
		SourceMessageID: srcMsgID,
		AssignedAgent:   db.AgentIDCuan,
		Instructions:    "Verify application output.",
		CommitSHA:       strings.Repeat("a", 40),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}

	// Prior attempt delivers mobile.png and verify.log.
	priorAttempt := &task.TaskAttempt{
		ID:        "att-prior",
		TaskID:    item.ID,
		RunnerID:  "runner-1",
		AgentName: db.AgentIDCuan,
		Status:    task.AttemptStatusSucceeded,
		CreatedAt: now,
	}
	if err := store.CreateAttempt(ctx, priorAttempt); err != nil {
		t.Fatal(err)
	}
	priorDetail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	imgBytes := []byte("identical-png-bytes")
	if err := srv.publishTaskArtifacts(ctx, priorDetail, owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: db.GenerateUUID(), Name: "mobile.png", Type: "image/png", Size: int64(len(imgBytes))}, data: imgBytes},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.publishTaskArtifactsWithKey(ctx, priorDetail, owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: db.GenerateUUID(), Name: "verify.log", Type: "text/plain", Size: 6}, data: []byte("pass 1")},
	}, "task-delivery:"+priorAttempt.ID+"-log"); err != nil {
		t.Fatal(err)
	}

	// Verification attempt delivers identical mobile.png and updated verify.log;
	// neither room deduplication nor log coalescing may omit or relocate its message.
	proof := task.VerificationIntent{
		SourceAttemptID:        priorAttempt.ID,
		SourceCommit:           item.CommitSHA,
		InstructionsHash:       task.LaunchInstructionsHash(item.Instructions),
		OwnerID:                owner,
		RoomID:                 roomID,
		SourceRequestID:        "req-source",
		AssessmentRequestID:    "req-assess",
		SourceVerificationHash: strings.Repeat("b", 64),
	}
	rawProof, _ := json.Marshal(proof)
	verifReqID := task.VerificationRequestID(item.ID, proof.SourceCommit, proof.SourceAttemptID)
	verifLaunch, err := store.SaveLaunch(ctx, task.TaskLaunch{
		ID:               task.LaunchID(item.ID, verifReqID),
		TaskID:           item.ID,
		ProjectID:        item.ProjectID,
		RequestID:        verifReqID,
		OwnerID:          owner,
		RoomID:           roomID,
		SourceRequestID:  proof.SourceRequestID,
		AgentID:          db.AgentIDCuan,
		InstructionsHash: proof.InstructionsHash,
		Revision:         task.VerificationIntentMarker + string(rawProof),
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
		CreatedAt:        now,
		UpdatedAt:        now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimLaunch(ctx, now, "verifier-launch", verifLaunch.ID); err != nil {
		t.Fatal(err)
	}
	verifAttempt, err := srv.taskSvc.CreateAttempt(ctx, item.ID, owner, task.CreateAttemptRequest{
		RunnerID:        "runner-1",
		AgentName:       db.AgentIDCuan,
		RequestID:       verifReqID,
		OwnerAuthorized: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	verifDetail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	verifImgID := db.GenerateUUID()
	if err := srv.publishTaskArtifacts(ctx, verifDetail, owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: verifImgID, Name: "mobile.png", Type: "image/png", Size: int64(len(imgBytes))}, data: imgBytes},
	}); err != nil {
		t.Fatal(err)
	}
	verifDetail, err = srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ids := taskActivityDeliveryAttachmentIDs(verifDetail, verifAttempt.ID, "task-delivery:"); len(ids) != 1 || ids[0] != verifImgID {
		t.Fatalf("expected verification work_files activity [%s], got %v", verifImgID, ids)
	}
	if msg, _ := repo.GetMessageByID(ctx, delegationMessageID("task-delivery:"+verifAttempt.ID)); msg != nil {
		t.Fatalf("expected no ghost chat message for verification attempt, got %+v", msg)
	}
	zero := 0
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, verifAttempt.ID, "runner-1", task.UpdateAttemptRequest{
		Status:   task.AttemptStatusSucceeded,
		ExitCode: &zero,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.taskSvc.FinishTaskLaunches(ctx, item.ID, "stopped"); err != nil {
		t.Fatal(err)
	}

	// Live-inspection attempt delivering a single plain-text log must also keep
	// its own attempt-bound delivery message instead of coalescing into prior logs.
	liveIntent := task.LiveInspectionIntent{
		Purpose:          task.CurrentOutcomeInspection,
		SourceAttemptID:  priorAttempt.ID,
		SourceCommit:     item.CommitSHA,
		TargetCommit:     strings.Repeat("c", 40),
		Repository:       "buchin/cuan",
		OwnerID:          owner,
		RoomID:           roomID,
		SourceRequestID:  "req-source",
		InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		ObservedAt:       now,
	}
	rawLive, _ := json.Marshal(liveIntent)
	liveReqID := liveIntent.RequestID(item.ID)
	liveLaunch, err := store.SaveLaunch(ctx, task.TaskLaunch{
		ID:               task.LaunchID(item.ID, liveReqID),
		TaskID:           item.ID,
		ProjectID:        item.ProjectID,
		RequestID:        liveReqID,
		OwnerID:          owner,
		RoomID:           roomID,
		SourceRequestID:  liveIntent.SourceRequestID,
		AgentID:          db.AgentIDCuan,
		InstructionsHash: liveIntent.InstructionsHash,
		Revision:         task.LiveInspectionMarker + string(rawLive),
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
		CreatedAt:        now,
		UpdatedAt:        now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimLaunch(ctx, now, "live-launch", liveLaunch.ID); err != nil {
		t.Fatal(err)
	}
	liveAttempt, err := srv.taskSvc.CreateAttempt(ctx, item.ID, owner, task.CreateAttemptRequest{
		RunnerID:        "runner-1",
		AgentName:       db.AgentIDCuan,
		RequestID:       liveReqID,
		OwnerAuthorized: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	liveDetail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	liveLogID := db.GenerateUUID()
	if err := srv.publishTaskArtifacts(ctx, liveDetail, owner, []preparedTaskArtifact{
		{attachment: conversationAttachment{ID: liveLogID, Name: "verify.log", Type: "text/plain", Size: 6}, data: []byte("pass 2")},
	}); err != nil {
		t.Fatal(err)
	}
	liveDetail, err = srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ids := taskActivityDeliveryAttachmentIDs(liveDetail, liveAttempt.ID, "task-delivery:"); len(ids) != 1 || ids[0] != liveLogID {
		t.Fatalf("expected live inspection work_files activity [%s], got %v", liveLogID, ids)
	}
	if liveMsg, _ := repo.GetMessageByID(ctx, delegationMessageID("task-delivery:"+liveAttempt.ID)); liveMsg != nil {
		t.Fatalf("expected no ghost chat message for live inspection attempt, got %+v", liveMsg)
	}
}
