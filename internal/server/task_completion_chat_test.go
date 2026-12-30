package server

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskCompletionChatHook_PostsClosingMessageOnTransitionToDone(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	userMsgID := db.GenerateUUID()
	now := time.Now().UTC()

	if err := studioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_test",
		Title:     "Room Test",
	}); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	// Initial chat message from user
	if err := studioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         userMsgID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Tolong perbaiki notifikasi",
		CreatedAt:  now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("failed to create user message: %v", err)
	}

	// Create task in backlog status
	created, err := tSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title:           "Perbaikan Notifikasi Selesai",
		Instructions:    "Cuan managed delegation v1.\nFix silent finish",
		Status:          task.TaskStatusBacklog,
		SourceRoomID:    roomID,
		SourceMessageID: userMsgID,
		AssignedAgent:   "agent_cuan",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Move task to review
	reviewStatus := task.TaskStatusReview
	summary := "Akar masalah silent finish diperbaiki dengan event hook penutup chat."
	completeNote := "Lolos verifikasi unit test backend dan UI visual Playwright."
	reviewed, err := tSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		Status:       &reviewStatus,
		Summary:      &summary,
		CompleteNote: &completeNote,
	})
	if err != nil {
		t.Fatalf("failed to update task to review: %v", err)
	}

	// Verify no completion message posted yet in room
	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message in room before done, got %d", len(msgs))
	}

	// Transition task to done
	doneStatus := task.TaskStatusDone
	_, err = tSvc.UpdateTask(ctx, reviewed.ID, "coordinator", task.UpdateTaskRequest{
		Status: &doneStatus,
	})
	if err != nil {
		t.Fatalf("failed to update task to done: %v", err)
	}

	// Verify closing message is posted to room
	msgs, err = studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to list messages after done: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages in room after done, got %d", len(msgs))
	}

	closingMsg := msgs[1]
	if closingMsg.AuthorType != "agent" {
		t.Errorf("expected AuthorType 'agent', got %q", closingMsg.AuthorType)
	}
	if closingMsg.AuthorName != "@cuan" {
		t.Errorf("expected AuthorName '@cuan', got %q", closingMsg.AuthorName)
	}
	if !strings.Contains(closingMsg.Content, "Perbaikan Notifikasi Selesai") {
		t.Errorf("expected content to mention task title, got %q", closingMsg.Content)
	}
	if !strings.Contains(closingMsg.Content, summary) {
		t.Errorf("expected content to include summary, got %q", closingMsg.Content)
	}
	if !strings.Contains(closingMsg.Content, completeNote) {
		t.Errorf("expected content to include complete note, got %q", closingMsg.Content)
	}
	if !strings.Contains(closingMsg.Content, "/tasks/"+created.ID) {
		t.Errorf("expected content to include task link, got %q", closingMsg.Content)
	}

	// Room must remain active / unresolved immediately upon task completion
	checkRoom, err := studioRepo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to get room: %v", err)
	}
	if checkRoom.ResolvedAt != nil {
		t.Fatalf("expected room to remain active/unresolved immediately upon task completion, got resolved_at=%v", checkRoom.ResolvedAt)
	}
}

func TestTaskCompletionChatHook_IdempotencyNoDuplicates(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	taskItem := &task.Task{
		ID:           "test-task-idem",
		Title:        "Tugas Idempoten",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      "Ringkasan idempoten",
		CompleteNote: "Bukti idempoten",
	}

	// Trigger multiple times
	for i := 0; i < 3; i++ {
		if err := s.PostTaskCompletionMessage(ctx, taskItem); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}

	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected exactly 1 message due to idempotency, got %d", len(msgs))
	}
}

func TestTaskCompletionChatHook_NoSourceRoomNoChat(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	taskItem := &task.Task{
		ID:           "test-task-noroom",
		Title:        "Tugas Tanpa Room",
		Status:       task.TaskStatusDone,
		SourceRoomID: "",
		Summary:      "Ringkasan",
		CompleteNote: "Bukti",
	}

	if err := s.PostTaskCompletionMessage(ctx, taskItem); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTaskCompletionChat_PostVerifyReviewSingleBubbleDeduplication(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "queued")
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	// Post-verify review: this fixture represents a finished native read-only audit.
	d.ExecutionCategory = task.ExecutionCategoryReadOnly
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	d.LatestAttempt.FinishedAt = &finished
	if err := s.taskSvc.Store().UpdateAttempt(ctx, d.LatestAttempt); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*task.TaskActivity{
		{ID: "reconciled-current-report", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: "agent_report", Author: d.AssignedAgent, NewStatus: task.TaskStatusReview, Message: d.Summary + "\n" + d.CompleteNote, CreatedAt: finished},
		{ID: "reconciled-unchanged-receipt", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: "repository_scope_verified", Author: d.LatestAttempt.RunnerID, NewStatus: "read_only", Message: "Native fixture verified unchanged audit scope", CreatedAt: finished},
	} {
		if err := s.taskSvc.Store().CreateActivity(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	// Set up mock provider binary returning a passing review evaluation
	review := `{"decision":"pass","explanation":"Hasil verifikasi sudah lengkap dan sesuai instruksi.","revision":""}`
	response, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": review}})
	binary := filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy")
	originalBinary, _ := os.ReadFile(binary)
	t.Cleanup(func() {
		if len(originalBinary) > 0 {
			_ = os.WriteFile(binary, originalBinary, 0700)
		}
	})
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' '"+string(response)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}

	repo := s.projectStudioRepo.(db.InboxLifecycleRepository)
	claimed, ok, err := repo.ClaimInboxRequest(ctx, q.RoomID, q.RequestID)
	if err != nil || !ok {
		t.Fatal("could not claim review", err)
	}

	// Run inbox request (snapshotReview)
	s.runInboxRequest(repo, claimed)

	// Check task status has transitioned to done
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone {
		t.Fatalf("expected task status to be done, got %s", after.Status)
	}

	// Check messages in room after review completion
	msgsAfter, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		t.Fatal(err)
	}

	// Exactly 1 completion confirmation message should exist in the room
	closingMessages := 0
	for _, m := range msgsAfter {
		if strings.Contains(m.Content, "/tasks/"+d.ID) && (strings.Contains(m.Content, "telah selesai") || strings.Contains(m.Content, "Ringkasan Hasil") || strings.Contains(m.Content, "Hasil verifikasi")) {
			closingMessages++
		}
	}
	if closingMessages != 1 {
		t.Fatalf("expected exactly 1 task completion message in room, got %d. Messages: %+v", closingMessages, msgsAfter)
	}

	// The single message must contain the coordinator explanation and task link
	var completionMsg string
	found := false
	for _, m := range msgsAfter {
		if m.AuthorType == "agent" && strings.Contains(m.Content, "/tasks/"+d.ID) {
			completionMsg = m.Content
			found = true
			break
		}
	}
	if !found || !strings.Contains(completionMsg, "Hasil verifikasi sudah lengkap dan sesuai instruksi.") {
		t.Fatalf("expected completion message to contain coordinator explanation, got: %s", completionMsg)
	}
	if !strings.Contains(completionMsg, "Pekerjaan") || !strings.Contains(completionMsg, "telah selesai") {
		t.Fatalf("expected completion message to contain completion status header, got: %s", completionMsg)
	}
}

func TestTaskCompletionChatHook_IdempotencyWithTitleAndSummary(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	taskItem := &task.Task{
		ID:           "test-task-title-idem",
		Title:        "Agregasi dan Penggantian In-Place Push Notification per Room",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      "Notifikasi web push per percakapan kini hanya memunculkan satu kartu aktif.",
		CompleteNote: "Lolos verifikasi Playwright dan backend dispatch.",
	}

	// Trigger 5 times consecutively
	for i := 0; i < 5; i++ {
		if err := s.PostTaskCompletionMessage(ctx, taskItem); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}

	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected exactly 1 message due to idempotency with title/summary, got %d", len(msgs))
	}
}

func TestPostTaskCompletionMessage_DevNullWithImageAndApprovalCard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	if err := studioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent:agent_cuan",
		Title:     "DevNull Daily Ship Log",
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	// Seed an inbox request in the room so taskArtifactOwner can resolve owner even when SourceMessageID == ""
	seedReq := db.InboxRequest{
		OwnerID:   "owner_test",
		AgentID:   "agent_cuan",
		RoomID:    roomID,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
	}
	if _, _, err := studioRepo.AcceptInboxRequest(ctx, seedReq, &db.ProjectMessage{
		ID:         seedReq.MessageID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		Content:    "seed",
	}); err != nil {
		t.Fatalf("seed request: %v", err)
	}

	rawSummary := `Draft Daily Ship Log untuk dev-null.sh (47 commit dalam 24 jam terakhir) siap ditinjau sebagai Approval Proposal. Belum diposting ke dev-null.sh (menunggu persetujuan Anda).

--- DRAFT NARASI SIAP POSTING ---
Shipped Cuan (24h, 47 commits): Merapikan navigasi, mempercepat deploy, dan memperkuat pemulihan otomatis agen.

Deployments lebih cepat & jelas: short_sha & ikon status sejajar.
Ketahanan agen: chained auto-recovery untuk verifikasi terinterupsi.

Coba & ikuti perkembangannya:
https://cuan.work

--- REKOMENDASI GAMBAR ---
• Rekomendasi: screenshots/s70-desktop-inbox-mail.png (terlampir sebagai preview).
• Alternatif: posting text-only tanpa gambar.

Balas "Setuju (pakai gambar)", "Setuju (text-only)", atau sertakan revisi sebelum scripts/post-to-devnull.sh dijalankan.`

	created, err := tSvc.CreateTask(ctx, "scheduler", task.CreateTaskRequest{
		ProjectID:     "default",
		Title:         "📢 DevNull Daily Ship Log & Story Drafter",
		Instructions:  "Susun draft Daily Ship Log untuk dev-null.sh.",
		Status:        task.TaskStatusQueued,
		SourceRoomID:  roomID,
		AssignedAgent: "agent_cuan",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	exitZero := 0
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:         db.GenerateUUID(),
		TaskID:     created.ID,
		RunnerID:   "runner-01",
		AgentName:  "agent_cuan",
		Status:     task.AttemptStatusSucceeded,
		ExitCode:   &exitZero,
		CreatedAt:  now,
		StartedAt:  &now,
		FinishedAt: &now,
	}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatalf("create attempt: %v", err)
	}

	// Create a valid 1x1 PNG in a temp workspace root and publish it as a task artifact
	workDir := t.TempDir()
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41,
		0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d,
		0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
		0x44, 0xae, 0x42, 0x60, 0x82,
	}
	if err := os.WriteFile(workDir+"/preview.png", pngBytes, 0600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer root.Close()
	artifacts, err := readTaskArtifacts(root, created.ID, att.ID, []string{"preview.png"})
	if err != nil {
		t.Fatalf("readTaskArtifacts: %v", err)
	}

	detailBeforeDone, err := tSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatalf("get task detail: %v", err)
	}
	owner, err := s.taskArtifactOwner(ctx, detailBeforeDone)
	if err != nil || owner != "owner_test" {
		t.Fatalf("expected taskArtifactOwner=owner_test even without SourceMessageID, got %q err=%v", owner, err)
	}
	if err := s.publishTaskArtifacts(ctx, detailBeforeDone, owner, artifacts); err != nil {
		t.Fatalf("publishTaskArtifacts: %v", err)
	}

	reviewStatus := task.TaskStatusReview
	if _, err := tSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{Status: &reviewStatus}); err != nil {
		t.Fatalf("move task to review: %v", err)
	}
	doneStatus := task.TaskStatusDone
	completeNote := "Draft dan screenshot diverifikasi."
	updated, err := tSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{
		Status:       &doneStatus,
		Summary:      &rawSummary,
		CompleteNote: &completeNote,
	})
	if err != nil {
		t.Fatalf("update task: %v", err)
	}

	if err := s.PostTaskCompletionMessage(ctx, updated); err != nil {
		t.Fatalf("PostTaskCompletionMessage: %v", err)
	}

	dtos, err := s.getFormattedMessagesResult(ctx, roomID, "")
	if err != nil {
		t.Fatalf("getFormattedMessagesResult: %v", err)
	}
	var completionDTO *ChatMessageDTO
	for i := range dtos {
		if dtos[i].ApprovalPlan != nil && strings.Contains(dtos[i].ApprovalPlan.Description, "Shipped Cuan (24h, 47 commits)") {
			completionDTO = &dtos[i]
			break
		}
	}
	if completionDTO == nil {
		t.Fatalf("expected formatted DevNull completion DTO in room, got: %+v", dtos)
	}
	if len(completionDTO.Attachments) != 1 || !completionDTO.HasAttachment {
		t.Fatalf("expected 1 image attachment on completion message, got %+v", completionDTO.Attachments)
	}
	if completionDTO.ApprovalPlan == nil || completionDTO.ApprovalTitle != "Posting Daily Ship Log ke dev-null.sh" {
		t.Fatalf("expected interactive approval plan on completion message, got plan=%+v title=%q", completionDTO.ApprovalPlan, completionDTO.ApprovalTitle)
	}
	if completionDTO.ApprovalPlan.ExecutionCategory != task.ExecutionCategoryOps {
		t.Fatalf("expected ExecutionCategory=ops on DevNull approval plan, got %q", completionDTO.ApprovalPlan.ExecutionCategory)
	}
	if completionDTO.ApprovalPlan.ApproveLabel != devNullApproveLabel {
		t.Fatalf("expected ApproveLabel=%q, got %q", devNullApproveLabel, completionDTO.ApprovalPlan.ApproveLabel)
	}
	if !strings.Contains(completionDTO.ApprovalPlan.ActionNote, "dev-null.sh") {
		t.Fatalf("expected ActionNote mentioning dev-null.sh, got %q", completionDTO.ApprovalPlan.ActionNote)
	}
	if !strings.Contains(completionDTO.ApprovalPlan.Description, "open-source v1.0") || !strings.Contains(completionDTO.ApprovalPlan.Description, "https://cuan.work | https://github.com/buchin/cuan") {
		t.Fatalf("expected Sponsorware CTA in DevNull description, got: %s", completionDTO.ApprovalPlan.Description)
	}
	for _, forbidden := range []string{"--- DRAFT NARASI SIAP POSTING ---", "--- REKOMENDASI GAMBAR ---", "scripts/post-to-devnull.sh", "short_sha", "chained auto-recovery", "Ringkasan Hasil", "Bukti Verifikasi", `Balas "Setuju`} {
		if strings.Contains(completionDTO.Content, forbidden) || strings.Contains(completionDTO.ApprovalPlan.Description, forbidden) {
			t.Fatalf("completion content/plan should not contain %q, got content=%s desc=%s", forbidden, completionDTO.Content, completionDTO.ApprovalPlan.Description)
		}
	}
	if approved, err := s.persistedInboxPlan(ctx, roomID, "owner_test", "agent_cuan", completionDTO.UUID); err != nil || approved == nil {
		t.Fatalf("expected persistedInboxPlan to accept completion approval card, got err=%v", err)
	}
}

func TestReadTaskArtifacts_RejectsInvalidImageBytes(t *testing.T) {
	workDir := t.TempDir()
	if err := os.WriteFile(workDir+"/broken.png", []byte("not a png image"), 0600); err != nil {
		t.Fatalf("write broken png: %v", err)
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer root.Close()
	if _, err := readTaskArtifacts(root, "task-1", "att-1", []string{"broken.png"}); err == nil {
		t.Fatalf("expected readTaskArtifacts to reject corrupt png bytes")
	}
}

func TestPostInvestigationCompletion_EmitsApprovalProposalWhenGapsFound(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	userMsgID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := studioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "cuan",
		Title:     "Audit MCP Tebar",
	}); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}
	if err := studioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         userMsgID,
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Cek status dan saran perbaikan agar bisa memasang MCP tanpa kendala",
		CreatedAt:  now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("failed to create user message: %v", err)
	}

	created, err := tSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
		Title:             "Sesi Analisis Mandiri: Cek Status & Alur Pasang MCP Tebar di Cuan",
		Instructions:      "Investigasi read-only untuk mengecek status MCP tebar",
		Status:            task.TaskStatusBacklog,
		ProjectID:         "cuan",
		SourceRoomID:      roomID,
		SourceMessageID:   userMsgID,
		AssignedAgent:     "agent_cuan",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	reviewStatus := task.TaskStatusReview
	summary := "Audit read-only selesai: ditemukan 7 celah nyata (transport SSE belum diimplementasikan, error modal tertutup backdrop, dll) beserta daftar perbaikan konkret."
	completeNote := "Investigasi read-only selesai tanpa mengubah repository."
	att, err := tSvc.CreateAttempt(ctx, created.ID, "runner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	att.Status = task.AttemptStatusSucceeded
	if err := tSvc.Store().UpdateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to complete attempt: %v", err)
	}
	if _, err := tSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		Status:       &reviewStatus,
		Summary:      &summary,
		CompleteNote: &completeNote,
	}); err != nil {
		t.Fatalf("failed to update task to review: %v", err)
	}
	hasGaps := true
	detail, err := tSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatalf("failed to load task detail: %v", err)
	}
	assessmentBytes, err := json.Marshal(reviewAssessmentRecord{
		RequestID:        "req_review_gaps",
		InstructionsHash: task.LaunchInstructionsHash(detail.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(detail),
		Assessment: inboxReviewEvaluation{
			Decision:          "pass",
			SourceReview:      "pass",
			RequestedOutcome:  "completed",
			RemainingWork:     "none",
			Finding:           "7 celah nyata terverifikasi.",
			Explanation:       "Investigasi selesai dengan temuan celah yang perlu ditindaklanjuti.",
			HasActionableGaps: &hasGaps,
		},
	})
	if err != nil {
		t.Fatalf("failed to marshal review assessment: %v", err)
	}
	if err := tSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_review_gaps",
		TaskID:       created.ID,
		AttemptID:    &att.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(assessmentBytes),
	}); err != nil {
		t.Fatalf("failed to record review assessment: %v", err)
	}
	doneStatus := task.TaskStatusDone
	if _, err := tSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{
		Status: &doneStatus,
	}); err != nil {
		t.Fatalf("failed to update task to done: %v", err)
	}

	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages in room, got %d", len(msgs))
	}
	closing := msgs[1]
	if plan := parseInboxApprovalPlan(closing.Content); plan != nil {
		t.Fatalf("expected no blanket cuan-approval proposal in closing message, got: %s", closing.Content)
	}
	if !strings.Contains(closing.Content, "ditemukan 7 celah nyata") {
		t.Fatalf("expected concise audit summary in closing message, got: %s", closing.Content)
	}
}

func TestPostInvestigationCompletion_NoProposalWhenNoGapsOrAlreadyProposed(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	t.Run("no_gaps_found", func(t *testing.T) {
		roomID := db.GenerateUUID()
		_ = studioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "cuan", Title: "Clean Audit"})
		created, err := tSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
			Title:             "Sesi Analisis Mandiri: Cek Koneksi MCP",
			Instructions:      "Audit read-only",
			Status:            task.TaskStatusBacklog,
			ProjectID:         "cuan",
			SourceRoomID:      roomID,
			AssignedAgent:     "agent_cuan",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		reviewStatus := task.TaskStatusReview
		summary := "Audit selesai: tidak ditemukan celah, semua berfungsi normal tanpa kendala."
		completeNote := "Investigasi read-only selesai, seluruh endpoint berjalan normal."
		if _, err := tSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			Status:       &reviewStatus,
			Summary:      &summary,
			CompleteNote: &completeNote,
		}); err != nil {
			t.Fatalf("update task review: %v", err)
		}
		doneStatus := task.TaskStatusDone
		if _, err := tSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{
			Status: &doneStatus,
		}); err != nil {
			t.Fatalf("update task done: %v", err)
		}
		msgs, _ := studioRepo.ListMessagesByRoomID(ctx, roomID)
		if len(msgs) != 1 {
			t.Fatalf("expected 1 message, got %d", len(msgs))
		}
		if parseInboxApprovalPlan(msgs[0].Content) != nil {
			t.Fatalf("did not expect approval card when no gaps were found, got: %s", msgs[0].Content)
		}
	})

	t.Run("existing_followup_proposal_prevents_duplicate", func(t *testing.T) {
		roomID := db.GenerateUUID()
		_ = studioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "cuan", Title: "Duplicate Guard"})
		created, err := tSvc.CreateTask(ctx, "operator_user", task.CreateTaskRequest{
			Title:             "Sesi Analisis Mandiri: Audit MCP",
			Instructions:      "Audit read-only",
			Status:            task.TaskStatusBacklog,
			ProjectID:         "cuan",
			SourceRoomID:      roomID,
			AssignedAgent:     "agent_cuan",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		existingPlan, _ := json.Marshal(inboxApprovalPlan{
			Title:       "Eksekusi Perbaikan: Audit MCP",
			Description: "Perbaikan lanjutan sudah diajukan.",
			ProjectID:   "cuan",
		})
		_ = studioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     roomID,
			AuthorType: "agent",
			AuthorID:   "agent_cuan",
			AuthorName: "@cuan",
			Content:    "Berikut rencana perbaikannya:\n```cuan-approval\n" + string(existingPlan) + "\n```",
			CreatedAt:  time.Now().UTC(),
		})

		reviewStatus := task.TaskStatusReview
		summary := "Audit selesai: ditemukan 3 celah nyata dan rekomendasi perbaikan."
		completeNote := "Investigasi read-only selesai."
		if _, err := tSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			Status:       &reviewStatus,
			Summary:      &summary,
			CompleteNote: &completeNote,
		}); err != nil {
			t.Fatalf("update task review: %v", err)
		}
		doneStatus := task.TaskStatusDone
		if _, err := tSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{
			Status: &doneStatus,
		}); err != nil {
			t.Fatalf("update task done: %v", err)
		}
		msgs, _ := studioRepo.ListMessagesByRoomID(ctx, roomID)
		if len(msgs) != 2 {
			t.Fatalf("expected 2 messages, got %d", len(msgs))
		}
		approvalCount := 0
		var closingContent string
		for _, m := range msgs {
			if parseInboxApprovalPlan(m.Content) != nil {
				approvalCount++
			}
			if strings.Contains(m.Content, "/tasks/"+created.ID) {
				closingContent = m.Content
			}
		}
		if approvalCount != 1 {
			t.Fatalf("expected exactly 1 cuan-approval in room, got %d", approvalCount)
		}
		if closingContent == "" || parseInboxApprovalPlan(closingContent) != nil {
			t.Fatalf("expected closing message without duplicate cuan-approval, got: %s", closingContent)
		}
	})
}

func TestPostTaskCompletionMessage_PostsAfterHeldPublicationNotice(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	studioRepo := db.NewMemoryProjectStudioRepository()
	tSvc := task.NewService(taskStore, nil)

	s := &Server{
		taskSvc:           tSvc,
		projectStudioRepo: studioRepo,
	}
	s.wireTaskService(tSvc)

	roomID := db.GenerateUUID()
	taskID := "task-held-then-live"
	summary := "Perbaikan akses skema MCP cuan-inspect"

	// Simulate an earlier held-publication message containing both the task link,
	// summary, and "telah selesai" + "belum berjalan di produksi".
	heldMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "@cuan",
		Content:    summary + " telah selesai diuji, tetapi proses penayangannya masih tertahan sehingga belum berjalan di produksi.\n\n[View work](/tasks/" + taskID + ")",
		CreatedAt:  time.Now().UTC().Add(-2 * time.Minute),
		UpdatedAt:  time.Now().UTC().Add(-2 * time.Minute),
	}
	if err := studioRepo.CreateMessage(ctx, heldMsg); err != nil {
		t.Fatalf("create held message: %v", err)
	}

	taskItem := &task.Task{
		ID:           taskID,
		Title:        "Perbaiki Akses Skema MCP cuan-inspect",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      summary,
		CompleteNote: "🚀 Perubahan telah diverifikasi aktif pada rilis live (dd039961).",
	}
	if err := s.PostTaskCompletionMessage(ctx, taskItem); err != nil {
		t.Fatalf("PostTaskCompletionMessage: %v", err)
	}

	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (held notice + live completion update), got %d", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Content, "sudah aktif berjalan di produksi") {
		t.Fatalf("expected final message to confirm live production status, got: %s", last.Content)
	}
}

func TestFormatTaskCompletionForInbox_CollapsibleTechnicalDetails(t *testing.T) {
	commit := strings.Repeat("a", 40)
	d := &task.TaskDetailResponse{Task: task.Task{
		ID:           "task-details",
		Title:        "Audit Optimasi & Paginasi Tool cuan-inspect",
		Summary:      "Audit read-only selesai: temuan utama sudah tersusun rapi.",
		CompleteNote: "Verifikasi lengkap pada commit " + commit + ".",
		CommitSHA:    commit,
		TestSummary:  "go test ./internal/server/... (exit 0)\nnpm run typecheck (exit 0)",
		DiffSummary:  "internal/server/task_completion_chat.go | 20 +\nweb/src/features/inbox/ChatTechnicalDetails.tsx | 60 +",
	}}

	out := formatTaskCompletionForInbox(d, false)
	if strings.Contains(out, "### Bukti Verifikasi") {
		t.Fatalf("completion message must not dump the raw verification heading, got:\n%s", out)
	}
	summaryAt := strings.Index(out, "Audit read-only selesai: temuan utama sudah tersusun rapi.")
	fenceAt := strings.Index(out, "```cuan-details")
	if summaryAt < 0 || fenceAt < 0 || summaryAt > fenceAt {
		t.Fatalf("result summary must appear above the technical details fence, got:\n%s", out)
	}
	raw := out[fenceAt+len("```cuan-details\n"):]
	end := strings.Index(raw, "\n```")
	if end < 0 {
		t.Fatalf("technical details fence must be closed, got:\n%s", out)
	}
	var payload chatTechnicalDetailsPayload
	if err := json.Unmarshal([]byte(raw[:end]), &payload); err != nil {
		t.Fatalf("technical details payload must be structured JSON: %v\n%s", err, raw[:end])
	}
	if payload.Commit != commit {
		t.Fatalf("expected full commit in payload, got %q", payload.Commit)
	}
	if len(payload.Checks) != 2 || len(payload.Files) != 2 {
		t.Fatalf("expected two checks and two files, got checks=%v files=%v", payload.Checks, payload.Files)
	}
	if !strings.Contains(payload.Note, "Verifikasi lengkap") {
		t.Fatalf("expected verification note to stay available in the collapsed payload, got %q", payload.Note)
	}
}

// The chat bubble must stay concise: raw test logs and large diffstats belong
// in the task details view. Oversized evidence is bounded in the payload
// (line counts, line length, note length) with an explicit overflow marker.
func TestFormatTaskCompletionForInbox_BoundsTechnicalDetails(t *testing.T) {
	longLine := strings.Repeat("x", 500)
	checkLines := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		checkLines = append(checkLines, "go test ./... "+longLine)
	}
	fileLines := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		fileLines = append(fileLines, "web/src/features/inbox/file-"+strings.Repeat("y", 300)+" | 1 +")
	}
	d := &task.TaskDetailResponse{Task: task.Task{
		ID:           "task-bounded",
		Title:        "Audit besar",
		Summary:      "Hasil singkat.",
		CompleteNote: strings.Repeat("catatan verifikasi mentah ", 100),
		CommitSHA:    strings.Repeat("b", 40),
		TestSummary:  strings.Join(checkLines, "\n"),
		DiffSummary:  strings.Join(fileLines, "\n"),
	}}

	out := formatTaskCompletionForInbox(d, false)
	fenceAt := strings.Index(out, "```cuan-details")
	if fenceAt < 0 {
		t.Fatalf("expected technical details fence, got:\n%s", out)
	}
	raw := out[fenceAt+len("```cuan-details\n"):]
	end := strings.Index(raw, "\n```")
	var payload chatTechnicalDetailsPayload
	if err := json.Unmarshal([]byte(raw[:end]), &payload); err != nil {
		t.Fatalf("payload must parse: %v", err)
	}
	if len(payload.Checks) > maxChatDetailChecks+1 {
		t.Fatalf("checks must be bounded, got %d lines", len(payload.Checks))
	}
	if len(payload.Files) > maxChatDetailFiles+1 {
		t.Fatalf("files must be bounded, got %d lines", len(payload.Files))
	}
	for _, line := range append(append([]string{}, payload.Checks...), payload.Files...) {
		if len([]rune(line)) > maxChatDetailLine {
			t.Fatalf("detail line exceeds %d runes: %q", maxChatDetailLine, line)
		}
	}
	if len([]rune(payload.Note)) > maxChatDetailNote {
		t.Fatalf("note must be bounded to %d runes, got %d", maxChatDetailNote, len([]rune(payload.Note)))
	}
	if !strings.Contains(payload.Checks[len(payload.Checks)-1], "more in task details") {
		t.Fatalf("truncated checks must point at task details, got %q", payload.Checks[len(payload.Checks)-1])
	}
}

// Native visual-verification captures are evidence for the task details view,
// not chat attachments: the completion bubble must not inline them (that
// produced repeated screenshot mosaics). Genuine file deliveries published
// for the user (e.g. a DevNull preview image) still render inline.
func TestTaskDeliveredImageAttachmentIDs_ExcludesVisualCaptures(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	dir := t.TempDir()
	for _, name := range []string{"visual-a.png", "visual-b.png", "preview.png", "activity-visual.png", "activity-preview.png"} {
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 390, 844))); err != nil {
			t.Fatal(err)
		}
		file.Close()
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	visualFiles, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"visual-a.png", "visual-b.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishTaskArtifactsWithKey(ctx, d, "owner", visualFiles, "task-visual-delivery:"+d.LatestAttempt.ID); err != nil {
		t.Fatal(err)
	}
	previewFiles, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"preview.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishTaskArtifacts(ctx, d, "owner", previewFiles); err != nil {
		t.Fatal(err)
	}
	// Files saved before an Inbox room is linked live in the task timeline.
	// Once the task gets a room, retain ordinary deliverables while keeping
	// native verifier captures out of the user-facing completion bubble.
	roomless := *d
	roomless.SourceRoomID = ""
	activityVisualFiles, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"activity-visual.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishTaskArtifactsWithKey(ctx, &roomless, "owner", activityVisualFiles, "task-visual-delivery:"+d.LatestAttempt.ID); err != nil {
		t.Fatal(err)
	}
	activityPreviewFiles, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{"activity-preview.png"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishTaskArtifactsWithKey(ctx, &roomless, "owner", activityPreviewFiles, "task-delivery:"+d.LatestAttempt.ID); err != nil {
		t.Fatal(err)
	}

	linked, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := s.taskDeliveredImageAttachmentIDs(ctx, &linked.Task, linked)
	if len(ids) != 2 || ids[0] != previewFiles[0].attachment.ID || ids[1] != activityPreviewFiles[0].attachment.ID {
		t.Fatalf("expected only genuine deliverable images inline across Inbox and task timeline, got %v (previews %s, %s)", ids, previewFiles[0].attachment.ID, activityPreviewFiles[0].attachment.ID)
	}
	reviewImages := s.inboxReviewImages(ctx, linked)
	if len(reviewImages) != 5 {
		t.Fatalf("review lost files saved before room linking: got %d images, want 5", len(reviewImages))
	}
}

func TestProjectTaskPublicationStatus_AutoDeployHeldAndPending(t *testing.T) {
	ctx := context.Background()
	projects := project.NewMemoryStore()
	createdProj := &project.Project{
		ID:            "proj_autodeploy",
		Name:          "AutoDeploy App",
		RepoName:      "autodeploy-app",
		DefaultBranch: "main",
		Metadata:      []byte(`{"cuan_settings":{"auto_deploy":true}}`),
	}
	if err := projects.CreateProject(ctx, createdProj); err != nil {
		t.Fatalf("create project: %v", err)
	}
	projSvc := project.NewService(projects, nil, "", t.TempDir())

	depRepo := db.NewMemoryProjectDeploymentRepository()
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:        "dep_unrelated_building",
		ProjectID: createdProj.ID,
		CommitSHA: "9ddc889362ed916118b14d8893a56cc63cd0ff29",
		Branch:    "dev",
		Status:    db.DeploymentStatusBuilding,
	}); err != nil {
		t.Fatalf("create deployment: %v", err)
	}
	s := &Server{projectSvc: projSvc, projectDeploymentRepo: depRepo}
	items := []*task.TaskItemResponse{
		{
			Task:          task.Task{ID: "t-held", ProjectID: createdProj.ID, Status: task.TaskStatusReview},
			ReviewFinding: "Rilis hasil yang diperiksa belum tuntas.",
		},
		{
			Task: task.Task{ID: "t-pending", ProjectID: createdProj.ID, Status: task.TaskStatusReview, CompleteNote: "🚀 Perubahan telah berhasil diterapkan (Commit abc12345). Verifikasi deployment production belum dikonfirmasi."},
		},
		{
			Task: task.Task{ID: "t-live", ProjectID: createdProj.ID, Status: task.TaskStatusDone, CompleteNote: "🚀 Perubahan telah diverifikasi aktif pada rilis live (dd039961)."},
		},
		{
			Task: task.Task{ID: "t-new", ProjectID: createdProj.ID, Status: task.TaskStatusQueued},
		},
		{
			Task: task.Task{ID: "t-matching", ProjectID: createdProj.ID, Status: task.TaskStatusReview, CommitSHA: "9ddc889362ed916118b14d8893a56cc63cd0ff29"},
		},
	}
	s.projectTaskPublicationStatus(ctx, items)
	if items[0].PublicationStatus != "held" {
		t.Fatalf("expected held, got %q", items[0].PublicationStatus)
	}
	if items[1].PublicationStatus != "pending" {
		t.Fatalf("expected pending, got %q", items[1].PublicationStatus)
	}
	if items[2].PublicationStatus != "live" {
		t.Fatalf("expected live, got %q", items[2].PublicationStatus)
	}
	if items[3].PublicationStatus != "" {
		t.Fatalf("expected newly queued task not to inherit unrelated project deploy, got %q", items[3].PublicationStatus)
	}
	if items[4].PublicationStatus != "deploying" {
		t.Fatalf("expected matching review commit to show deploying, got %q", items[4].PublicationStatus)
	}
}

func TestHasActionableFindingsOrGaps_UsesStructuredAssessmentOnly(t *testing.T) {
	// Only explicit readonly execution category / policy marks an investigation task
	// (no fragile Indonesian/English title keyword matching).
	readonlyTask := &task.TaskDetailResponse{
		Task: task.Task{
			Title:             "Review checkout",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
		},
	}
	if !isInvestigationTask(readonlyTask) {
		t.Fatalf("expected readonly task to be recognized as investigation task")
	}

	codeWithAuditTitle := &task.TaskDetailResponse{
		Task: task.Task{
			Title:             "Evaluasi sikap proaktif Cuan",
			ExecutionCategory: task.ExecutionCategoryCode,
			Summary:           "Ditemukan celah dan perlu diperbaiki.",
		},
	}
	if isInvestigationTask(codeWithAuditTitle) {
		t.Fatalf("expected code task with 'Evaluasi' title not to be misclassified as investigation")
	}
	if isPostInvestigationTaskWithGaps(readonlyTask) {
		t.Fatalf("expected missing structured HasActionableGaps not to guess from prose wordlists")
	}

	// Non-investigation code task with "review" substring stays out of investigation lane.
	nonInv := &task.TaskDetailResponse{
		Task: task.Task{
			Title:             "Fix review card alignment",
			ExecutionCategory: task.ExecutionCategoryCode,
		},
	}
	if isInvestigationTask(nonInv) {
		t.Fatalf("expected 'Fix review card alignment' not to be classified as investigation task")
	}

	// Ops plan generation still preserves ExecutionCategoryOps.
	opsInv := &task.TaskDetailResponse{
		Task: task.Task{
			Title:             "Penelusuran konfigurasi webhook",
			ExecutionCategory: task.ExecutionCategoryOps,
			ProjectID:         "default",
			Summary:           "Ditemukan celah konfigurasi webhook.",
		},
	}
	plan := generatePostInvestigationApprovalPlan(opsInv)
	if plan.ExecutionCategory != task.ExecutionCategoryOps || len(plan.RequiredStages) != 0 {
		t.Fatalf("expected ops execution category without code stages, got category=%q stages=%v", plan.ExecutionCategory, plan.RequiredStages)
	}

	// Read-only audits on the Server Ops project must map to ops (never code)
	// and must not auto-emit a blanket follow-up approval card.
	opsAudit := &task.TaskDetailResponse{
		Task: task.Task{
			Title:             "Audit Read-Only Pemakaian Disk Terbesar",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
			ProjectID:         project.ProjectIDOps,
			Summary:           "Ditemukan akumulasi workspace 19G.",
		},
	}
	opsAuditPlan := generatePostInvestigationApprovalPlan(opsAudit)
	if opsAuditPlan.ExecutionCategory != task.ExecutionCategoryOps || len(opsAuditPlan.RequiredStages) != 0 {
		t.Fatalf("expected ops category for Server Ops audit follow-up, got category=%q stages=%v", opsAuditPlan.ExecutionCategory, opsAuditPlan.RequiredStages)
	}
	if isPostInvestigationTaskWithGaps(opsAudit) {
		t.Fatalf("expected Server Ops read-only audit not to auto-propose a blanket remediation card")
	}

	both := &task.TaskDetailResponse{
		ProjectName: "cuan",
		Task: task.Task{
			Title:             "Cek mekanisme trigger reply saat ini di Inbox",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
			ProjectID:         "proj_4978b0b914eaaf0d588df037977fb652",
			Summary:           "Ditemukan celah UX pada reply mobile.",
		},
	}
	planBoth := generatePostInvestigationApprovalPlan(both)
	if planBoth.ProjectID == "" || planBoth.ProjectName != "" {
		t.Fatalf("expected exclusively project_id when both are set, got project_id=%q project_name=%q", planBoth.ProjectID, planBoth.ProjectName)
	}
	rawBoth, err := json.Marshal(planBoth)
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}
	if parsed := parseInboxApprovalPlan("```cuan-approval\n" + string(rawBoth) + "\n```"); parsed == nil {
		t.Fatalf("expected parseInboxApprovalPlan to accept post-investigation plan: %s", string(rawBoth))
	}
}

// A stale approval card from an earlier revise cycle is work in progress, not a
// completed-task bubble. Treating any message that merely contains an approval
// block as the completion message suppressed the real completion notice while
// that card sat inside the last-ten-messages window (production msg_36036dc9
// reached done with no completion bubble in the room).
func TestPostTaskCompletionMessage_PostsAfterStaleApprovalCard(t *testing.T) {
	ctx := context.Background()
	studioRepo := db.NewMemoryProjectStudioRepository()
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil), projectStudioRepo: studioRepo}
	s.wireTaskService(s.taskSvc)

	roomID := db.GenerateUUID()
	taskID := "task-stale-approval-card"
	past := time.Now().UTC().Add(-4 * time.Hour)
	staleCard := "Hasil kode belum diperiksa dalam sesi verifikasi terpisah. Untuk melanjutkan, silakan konfirmasi.\n\n" +
		"```cuan-approval\n{\"plan\":{\"title\":\"Lanjutkan\"}}\n```\n\n[View work](/tasks/" + taskID + ")"
	if err := studioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		Content:    staleCard,
		CreatedAt:  past,
		UpdatedAt:  past,
	}); err != nil {
		t.Fatal(err)
	}

	done := &task.Task{
		ID:           taskID,
		Title:        "Satukan perubahan",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      "Perubahan sudah menyatu dan terverifikasi.",
		CompleteNote: "🚀 Perubahan telah berhasil diterapkan (Commit " + strings.Repeat("1", 40) + ").",
	}
	if err := s.PostTaskCompletionMessage(ctx, done); err != nil {
		t.Fatalf("PostTaskCompletionMessage: %v", err)
	}

	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected the stale approval card plus one completion bubble, got %d messages", len(msgs))
	}
	if !isTaskCompletionChatMessage(msgs[len(msgs)-1].Content, taskID) {
		t.Fatalf("last message is not a task completion bubble: %s", msgs[len(msgs)-1].Content)
	}

	// The deterministic message id keeps a second call from duplicating it.
	if err := s.PostTaskCompletionMessage(ctx, done); err != nil {
		t.Fatalf("second PostTaskCompletionMessage: %v", err)
	}
	after, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 {
		t.Fatalf("completion bubble must stay single, got %d messages", len(after))
	}
}

// A genuine completion bubble written by another path still suppresses the
// duplicate.
func TestPostTaskCompletionMessage_RespectsExistingCompletionBubble(t *testing.T) {
	ctx := context.Background()
	studioRepo := db.NewMemoryProjectStudioRepository()
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil), projectStudioRepo: studioRepo}
	s.wireTaskService(s.taskSvc)

	roomID := db.GenerateUUID()
	taskID := "task-existing-completion"
	past := time.Now().UTC().Add(-time.Minute)
	existing := "Pekerjaan **Satukan perubahan** telah selesai dan diverifikasi.\n\n[View work](/tasks/" + taskID + ")"
	if err := studioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		Content:    existing,
		CreatedAt:  past,
		UpdatedAt:  past,
	}); err != nil {
		t.Fatal(err)
	}

	done := &task.Task{
		ID:           taskID,
		Title:        "Satukan perubahan",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      "Perubahan sudah menyatu dan terverifikasi.",
		CompleteNote: "Bukti.",
	}
	if err := s.PostTaskCompletionMessage(ctx, done); err != nil {
		t.Fatalf("PostTaskCompletionMessage: %v", err)
	}
	msgs, err := studioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("existing completion bubble must suppress a duplicate, got %d messages", len(msgs))
	}
}

func TestFormatUnifiedTaskCompletionReadOnlyResultsAppearOnce(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{
		ID:                "task-runner-check",
		Title:             "Cek versi kernel dan arsitektur runner Cuan",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		Summary:           "`uname -r` → `6.8.0-138-generic`\n`uname -m` → `x86_64`",
		CompleteNote:      "Kedua perintah berhasil di runner-01 dengan kode keluar 0.",
	}}
	result := formatUnifiedTaskCompletionMessage(detail, inboxReviewEvaluation{
		Decision:     "pass",
		Explanation:  "Keluaran aktual di runner-01:\n\n- " + strings.ReplaceAll(detail.Summary, "\n", "\n- "),
		Deliverables: []string{"`uname -r` → `6.8.0-138-generic`", "`uname -m` → `x86_64`"},
	})
	visible, details, ok := strings.Cut(result, "```cuan-details")
	if !ok || !strings.Contains(details, "kode keluar 0") {
		t.Fatalf("verified runtime details are missing: %s", result)
	}
	for _, value := range []string{"6.8.0-138-generic", "x86_64"} {
		if strings.Count(visible, value) != 1 {
			t.Errorf("expected exactly one visible occurrence of %q: %s", value, visible)
		}
	}
}

func TestFormatUnifiedTaskCompletionReadOnlyKeepsSummaryWithFilenames(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{
		ID:                "msg_c1bad723-87b0-4af2-9a2d-c7e10f22507e",
		Title:             "Investigasi request login admin Dojo terbaru",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		Summary:           "Ditemukan aktivitas login admin normal pada 19:40-20:16 WIB untuk buchin@dropsugar.com dan buchin@dojo.cc.",
		CompleteNote:      "Detail log tersimpan di artefak.",
	}}
	result := formatUnifiedTaskCompletionMessage(detail, inboxReviewEvaluation{
		Decision:     "pass",
		Explanation:  "Aktivitas login berasal dari dua akun admin terdaftar; tidak ditemukan indikasi pembobolan.",
		Deliverables: []string{"admin_login_investigation_2026-12-30.md", "01_nginx_and_system.txt"},
	})
	visible, _, ok := strings.Cut(result, "```cuan-details")
	if !ok {
		t.Fatalf("expected cuan-details block: %s", result)
	}
	if !strings.Contains(visible, "tidak ditemukan indikasi pembobolan") {
		t.Fatalf("readonly completion dropped coordinator explanation: %s", visible)
	}
	if !strings.Contains(visible, "admin_login_investigation_2026-12-30.md") {
		t.Fatalf("readonly completion dropped deliverable filename: %s", visible)
	}
	// Fallback when explanation is empty: summary must still be visible above deliverables.
	fallback := formatUnifiedTaskCompletionMessage(detail, inboxReviewEvaluation{
		Decision:     "pass",
		Deliverables: []string{"admin_login_investigation_2026-12-30.md"},
	})
	if !strings.Contains(fallback, "buchin@dropsugar.com") {
		t.Fatalf("readonly completion dropped worker summary fallback: %s", fallback)
	}
}

func TestFormatTaskCompletionDeliverables_SurfacesConcreteOutputsWithoutDuplicates(t *testing.T) {
	urls := []string{
		"**Threads (`@buchin.co`)**: https://www.threads.com/@buchin.co/post/Dgohg6AGlXC",
		"**LinkedIn (`Mohammad Masbuchin`)**: https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/",
		"**Instagram (`@buchin.co`)**: https://www.instagram.com/p/DgohhJHGjAZ/",
		"**Facebook (`@waini.cx`)**: https://www.facebook.com/1781673193962518/posts/1789046699891834",
		"**TikTok (`@curhat.co`)**: https://www.tiktok.com/@curhat.co/video/7716407404111400213",
	}

	// Case 1: Narrative summary + structured deliverables -> all 5 URLs rendered cleanly above cuan-details.
	attemptID := "att-publish-1"
	encodedDeliverables, _ := json.Marshal(urls)
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_19ad53d1-34dc-48cf-b9a7-16494cdee921",
			Title:             "Publish Post Update Cuan x Tebar ke 5 Akun & Catat URL",
			ExecutionCategory: task.ExecutionCategoryOps,
			Summary:           "Seluruh post pembaruan telah terbit dan kelima URL permanen telah diverifikasi.",
			CompleteNote:      "Post ID 01c0b43c-8f96-4967-b42c-8c6520597fa1 diverifikasi via tebar__get_post dan tebar__list_posts.",
		},
		LatestAttempt: &task.TaskAttempt{ID: attemptID, Status: task.AttemptStatusSucceeded},
		Activities: []*task.TaskActivity{
			{
				ID:           "act-deliv-1",
				TaskID:       "msg_19ad53d1-34dc-48cf-b9a7-16494cdee921",
				AttemptID:    &attemptID,
				ActivityType: task.ActivityTypeAgentDeliverables,
				Author:       "agent_cuan",
				Message:      string(encodedDeliverables),
				CreatedAt:    time.Now().UTC(),
			},
		},
	}

	out := formatUnifiedTaskCompletionMessage(detail, inboxReviewEvaluation{
		Decision:     "pass",
		Finding:      "Seluruh post pembaruan telah terbit pada kelima akun target.",
		Explanation:  "Seluruh post pembaruan telah terbit pada kelima akun target.",
		Deliverables: urls,
	})
	for _, u := range []string{
		"https://www.threads.com/@buchin.co/post/Dgohg6AGlXC",
		"https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/",
		"https://www.instagram.com/p/DgohhJHGjAZ/",
		"https://www.facebook.com/1781673193962518/posts/1789046699891834",
		"https://www.tiktok.com/@curhat.co/video/7716407404111400213",
	} {
		if strings.Count(out, u) != 1 {
			t.Fatalf("expected URL %s exactly once in completion message, got %d:\n%s", u, strings.Count(out, u), out)
		}
	}
	detailsAt := strings.Index(out, "```cuan-details")
	firstURLAt := strings.Index(out, "https://www.threads.com")
	if detailsAt < 0 || firstURLAt < 0 || firstURLAt > detailsAt {
		t.Fatalf("deliverables must appear above collapsed technical details, got:\n%s", out)
	}
	if !strings.Contains(out, "[Lihat rincian pekerjaan](/tasks/msg_19ad53d1-34dc-48cf-b9a7-16494cdee921)") {
		t.Fatalf("expected task details link, got:\n%s", out)
	}

	// Case 2: If explanation already lists the URLs, deliverables must NOT duplicate them.
	outAlreadyVisible := formatUnifiedTaskCompletionMessage(detail, inboxReviewEvaluation{
		Decision:     "pass",
		Explanation:  "Post terbit:\n- **Threads**: https://www.threads.com/@buchin.co/post/Dgohg6AGlXC\n- **LinkedIn**: https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/\n- **Instagram**: https://www.instagram.com/p/DgohhJHGjAZ/\n- **Facebook**: https://www.facebook.com/1781673193962518/posts/1789046699891834\n- **TikTok**: https://www.tiktok.com/@curhat.co/video/7716407404111400213",
		Deliverables: urls,
	})
	if count := strings.Count(outAlreadyVisible, "https://www.threads.com/@buchin.co/post/Dgohg6AGlXC"); count != 1 {
		t.Fatalf("expected no duplicate URL when already in explanation, got %d:\n%s", count, outAlreadyVisible)
	}

	// Case 3: PostTaskCompletionMessage / formatTaskCompletionForInbox renders agent_deliverables cleanly.
	outInbox := formatTaskCompletionForInbox(detail, false)
	for _, u := range urls {
		if !strings.Contains(outInbox, u) {
			t.Fatalf("expected formatTaskCompletionForInbox to include deliverable %q, got:\n%s", u, outInbox)
		}
	}

	// Case 4: Ordinary task without deliverables stays concise with no extra headings or bullet lists.
	ordinary := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "task-ordinary",
			Title:        "Perbaiki spacing tombol kirim",
			Summary:      "Jarak tombol kirim pada tampilan mobile sudah dirapikan.",
			CompleteNote: "Lolos cek visual 390px dan 1440px.",
		},
	}
	outOrdinary := formatUnifiedTaskCompletionMessage(ordinary, inboxReviewEvaluation{
		Decision:    "pass",
		Explanation: "Jarak tombol kirim pada tampilan mobile sudah dirapikan.",
	})
	if strings.Contains(outOrdinary, "\n- ") {
		t.Fatalf("ordinary task without deliverables must stay concise without bullet lists, got:\n%s", outOrdinary)
	}

	// Case 5: Branch+SHA deliverables do not duplicate when SHA is already visible in summary,
	// and runner verifier fallback text is localized inside cuan-details.
	sha := "c521b8e1eef7ca7e178fbb638be748e66a01fe94"
	repoTask := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "task-repo-clean",
			Title:        "Buat repo GitHub buchin/hypeshift",
			Summary:      "Repo privat https://github.com/buchin/hypeshift terhubung ke Cuan dan branch main terverifikasi pada " + sha + ".",
			CommitSHA:    sha,
			TestSummary:  "No supported project verifier was available; agent report evidence retained.",
			CompleteNote: "Repo dibuat via koneksi GitHub tersimpan.",
		},
	}
	outRepo := formatUnifiedTaskCompletionMessage(repoTask, inboxReviewEvaluation{
		Decision:     "pass",
		Deliverables: []string{"https://github.com/buchin/hypeshift", "main " + sha, "dev " + sha},
	})
	if strings.Contains(outRepo, "\n- main "+sha) {
		t.Fatalf("must not duplicate commit deliverable when branch+SHA is already visible, got:\n%s", outRepo)
	}
	if !strings.Contains(outRepo, "\n- dev "+sha) {
		t.Fatalf("must preserve distinct branch+SHA deliverable when branch label is absent from summary, got:\n%s", outRepo)
	}
	if strings.Contains(outRepo, "No supported project verifier was available") || !strings.Contains(outRepo, "Tidak ada suite test otomatis pada proyek ini") {
		t.Fatalf("runner verifier fallback should be localized in cuan-details, got:\n%s", outRepo)
	}
}

func TestApplyInboxReviewEvaluation_PersistsDeliverablesAndIncludesInChat(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "queued")
	ctx := context.Background()
	s.inboxStopping.Store(false)
	s.wireTaskService(s.taskSvc)

	d.ExecutionCategory = task.ExecutionCategoryOps
	d.Summary = "Seluruh post berhasil diterbitkan dan diverifikasi."
	d.CompleteNote = "Terverifikasi via tebar__get_post."
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	d.LatestAttempt.FinishedAt = &finished
	if err := s.taskSvc.Store().UpdateAttempt(ctx, d.LatestAttempt); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "act-report-ops",
		TaskID:       d.ID,
		AttemptID:    &d.LatestAttempt.ID,
		ActivityType: "agent_report",
		Author:       d.AssignedAgent,
		NewStatus:    task.TaskStatusReview,
		Message:      d.Summary + "\n" + d.CompleteNote,
		CreatedAt:    finished,
	}); err != nil {
		t.Fatal(err)
	}

	evalPayload, _ := json.Marshal(map[string]any{
		"visual_inspection": "",
		"decision":          "pass",
		"source_review":     "not_checked",
		"requested_outcome": "completed",
		"finding":           "Post pembaruan telah terbit pada seluruh akun target.",
		"deliverables": []string{
			"**Threads (`@buchin.co`)**: https://www.threads.com/@buchin.co/post/Dgohg6AGlXC",
			"**LinkedIn (`Mohammad Masbuchin`)**: https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/",
		},
		"remaining_work": "none",
		"explanation":    "Post pembaruan telah terbit pada seluruh akun target.",
		"revision":       "",
	})

	out := s.applyInboxReviewEvaluation(ctx, q, string(evalPayload))
	if !strings.Contains(out, "https://www.threads.com/@buchin.co/post/Dgohg6AGlXC") || !strings.Contains(out, "https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/") {
		t.Fatalf("expected applyInboxReviewEvaluation output to include concrete deliverables, got:\n%s", out)
	}

	// Subsequent done-path formatting must also retain persisted coordinator_deliverables.
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone || len(after.Deliverables) != 2 {
		t.Fatalf("expected done task with 2 persisted deliverables, got status=%s deliverables=%v", after.Status, after.Deliverables)
	}
	doneFallback := s.applyInboxReviewEvaluation(ctx, q, string(evalPayload))
	if !strings.Contains(doneFallback, "https://www.threads.com/@buchin.co/post/Dgohg6AGlXC") {
		t.Fatalf("expected done-path formatter to surface persisted deliverables, got:\n%s", doneFallback)
	}
}

func TestDevNullProposalOmitsPartialApprovalMetadataFromPost(t *testing.T) {
	const draft = "Cuan menambah pemeriksaan fixture Inbox."
	detail := &task.TaskDetailResponse{Task: task.Task{
		ProjectID: "default",
		Title:     "DevNull Daily Ship Log",
		Summary:   draft + "\n\n```cuan-approval\n" + `{"execution_category":"ops","approve_label":"Setuju & Posting"}` + "\n```",
	}}
	proposal := parseInboxApprovalPlan(formatDevNullProposalForInbox(detail, true))
	if proposal == nil {
		t.Fatal("completion did not produce a valid approval")
	}
	if !strings.HasPrefix(proposal.Description, draft) || strings.Contains(proposal.Description, "cuan-approval") ||
		strings.Contains(proposal.Description, "execution_category") || proposal.ApproveLabel != devNullApproveLabel {
		t.Fatalf("expected the draft prose and a separate approval action, got %+v", proposal)
	}
}
