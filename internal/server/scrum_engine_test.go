package server

import (
	"context"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	cuanPrompt "github.com/buchin/cuan/internal/prompt"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestAutonomousScrumEngine_AttemptSucceeded_PassAndDone(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	// 1. Setup a chat room with valid UUID
	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "scrum_master",
		Name:    "Scrum Master",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})
	roomID := cuanDB.GenerateUUID()
	room := &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent-topic:scrum_master",
		Title:     "Scrum Room",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	// 2. Setup a task bound to this room with DoD checklist
	taskID := "task-scrum-engine-pass"
	tItem := &task.Task{
		ID:                taskID,
		Title:             "Feature Alpha: Implement user export",
		Instructions:      "Implement user export with CSV output and unit tests.",
		ProjectID:         "default",
		SourceRoomID:      room.ID,
		ExecutionCategory: task.ExecutionCategoryOps,
		Status:            task.TaskStatusDoing,
		DoDChecklist: []task.DoDItem{
			{Text: "CSV generator implemented", Completed: true, Evidence: "CSV output matched the fixture schema"},
			{Text: "Targeted unit tests PASS", Completed: true, Evidence: "targeted CSV tests passed"},
		},
		Summary:      "Implemented CSV generator and added test coverage.",
		CompleteNote: "Ran go test ./... and verified CSV output export matches schema.",
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// 3. Create attempt
	attID := "att-scrum-pass-1"
	exit0 := 0
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      &exit0,
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// 4. Trigger attempt completion event through Scrum Engine
	srv.handleRunnerAttemptCompleted(ctx, runner.AttemptCompletedEvent{TaskID: taskID, AttemptID: attID, Status: string(task.AttemptStatusSucceeded), ExitCode: 0, Summary: tItem.Summary, CompleteNote: tItem.CompleteNote, SourceRoomID: room.ID})

	// 5. Drain room so review request executes
	var detail *task.TaskDetailResponse
	waitUntil(t, 2*time.Second, "task reaches done after scrum review", func() bool {
		srv.drainInboxRoom(room.ID)
		detail, _ = srv.taskSvc.GetTaskDetail(ctx, taskID)
		return detail != nil && detail.Status == task.TaskStatusDone
	})

	// 6. Verify task status is now 'done'
	if detail == nil {
		t.Fatalf("failed to get task detail")
	}
	if detail.Status != task.TaskStatusDone {
		t.Errorf("expected task status 'done', got '%s'", detail.Status)
	}
	for i, dod := range detail.DoDChecklist {
		if !dod.Completed {
			t.Errorf("expected DoD item %d ('%s') to be completed", i+1, dod.Text)
		}
	}

	// 7. Verify review message posted into chat room
	messages, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	foundReview := false
	foundSummary := false
	for _, m := range messages {
		if strings.Contains(m.Content, "sudah selesai dan diverifikasi.") && !strings.Contains(m.Content, "### Evaluasi") {
			foundReview = true
			if strings.Contains(m.Content, tItem.Summary) {
				foundSummary = true
			}
			break
		}
	}
	if !foundReview {
		t.Errorf("expected readable accepted outcome in room messages")
	}
	if !foundSummary {
		// writeTaskCompletionResults prefers the coordinator's concise explanation
		// over duplicating the raw worker summary when both are present.
		hasExplanation := false
		for _, m := range messages {
			if strings.Contains(m.Content, "sudah selesai dan diverifikasi.") && strings.Contains(m.Content, "/tasks/"+taskID) {
				hasExplanation = true
				break
			}
		}
		if !hasExplanation {
			t.Errorf("expected completed outcome link in room messages")
		}
	}
}

func TestInternalInboxReviewInputHidesIntermediateChatter(t *testing.T) {
	for _, content := range []string{
		"Hasil perubahan sudah diperiksa secara independen. Cuan sedang menerapkannya melalui jalur rilis proyek.\n\n[View work](/tasks/msg_123)",
		"Rilis hasil yang diperiksa belum tuntas.\n\n[View work](/tasks/msg_123)",
		"Keputusan review belum tersimpan. Status dan hasil pekerjaan belum diubah.\n\n[View work](/tasks/msg_123)",
		"CUAN_MESSAGE_V1\n{\"text\":\"Files from this work session\",\"attachments\":[\"a\"]}",
	} {
		if !internalInboxReviewInput(cuanDB.ProjectMessage{AuthorType: "agent", Content: content}) {
			t.Errorf("expected intermediate chatter to be hidden: %q", content)
		}
	}
	if internalInboxReviewInput(cuanDB.ProjectMessage{AuthorType: "agent", Content: "**Perbaikan badge** sudah selesai dan diverifikasi."}) {
		t.Errorf("final completion message must stay visible")
	}
}

func TestAutonomousScrumEngine_AttemptFailed_TriggersRequeue(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()

	// 1. Setup a chat room with valid UUID
	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "scrum_master",
		Name:    "Scrum Master",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})
	roomID := cuanDB.GenerateUUID()
	room := &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent-topic:scrum_master",
		Title:     "Scrum Room",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	// A correction requires genuine saved owner authorization. Hold the code
	// lane busy so this fixture verifies durable queueing without provider work.
	owner, err := srv.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	approved := cuanDB.InboxRequest{OwnerID: owner.ID, AgentID: "scrum_master", RoomID: room.ID, RequestID: cuanDB.GenerateUUID(), MessageID: cuanDB.GenerateUUID(), ReplyID: cuanDB.GenerateUUID(), PayloadHash: "approved-fix", State: "queued", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Hour)}
	requestStore := srv.projectStudioRepo.(cuanDB.InboxRequestRepository)
	if _, _, err := requestStore.AcceptInboxRequest(ctx, approved, &cuanDB.ProjectMessage{ID: approved.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fix compiler syntax bug in handler.", CreatedAt: approved.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	approved.State = "completed"
	if err := requestStore.FinishInboxRequest(ctx, approved, nil); err != nil {
		t.Fatal(err)
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy-scrum-lane", ProjectID: "default", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}

	// 2. Setup a task bound to this room
	taskID := "task-scrum-engine-fail"
	tItem := &task.Task{
		ID:                taskID,
		Title:             "Feature Beta: Fix syntax bug",
		Instructions:      "Fix compiler syntax bug in handler.",
		ProjectID:         "default",
		SourceRoomID:      room.ID,
		SourceMessageID:   approved.MessageID,
		ExecutionCategory: task.ExecutionCategoryCode,
		Status:            task.TaskStatusDoing,
		DoDChecklist: []task.DoDItem{
			{Text: "Syntax error fixed", Completed: false},
		},
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// 3. Create attempt 1 with failure (exit code 1)
	attID := "att-scrum-fail-1"
	exit1 := 1
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		Status:        task.AttemptStatusFailed,
		ExitCode:      &exit1,
		ErrorMessage:  "compiler error: undefined variable foo",
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// 4. Trigger attempt completion event through Scrum Engine
	srv.handleRunnerAttemptCompleted(ctx, runner.AttemptCompletedEvent{TaskID: taskID, AttemptID: attID, Status: string(task.AttemptStatusFailed), ExitCode: 1, ErrorMessage: att.ErrorMessage, SourceRoomID: room.ID})

	// 5. Drain room so review request executes
	srv.drainInboxRoom(room.ID)

	// 6. Verify task status is now 'queued' for retry
	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get task detail: %v", err)
	}
	if detail.Status != task.TaskStatusQueued {
		t.Errorf("expected task status 'queued' after auto-requeue, got '%s'", detail.Status)
	}

	// 7. Chat shows the outcome; the launch retains the full correction.
	messages, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	foundReview := false
	for _, m := range messages {
		if strings.Contains(m.Content, "Pengerjaan gagal sebelum hasilnya bisa diverifikasi.") && !strings.Contains(m.Content, "undefined variable foo") {
			foundReview = true
			break
		}
	}
	if !foundReview {
		t.Errorf("expected readable failure outcome without raw technical diagnostics")
	}
	launch, err := srv.taskSvc.LatestLaunch(ctx, taskID)
	if err != nil || launch == nil || !strings.Contains(launch.Revision, "undefined variable foo") || len(detail.Attempts) != 1 {
		t.Fatal("chat simplification lost correction detail or started another execution", err)
	}
}

func TestAutonomousScrumEngine_GlobalEventBusSubscription(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	// 1. Setup room and task with valid UUID
	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "scrum_master",
		Name:    "Scrum Master",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})
	roomID := cuanDB.GenerateUUID()
	room := &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent-topic:scrum_master",
		Title:     "Bus Test Room",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	taskID := "task-scrum-bus-test"
	_ = srv.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Bus test task",
		Instructions:      "Verify event bus propagation",
		ProjectID:         "default",
		SourceRoomID:      room.ID,
		ExecutionCategory: task.ExecutionCategoryOps,
		Status:            task.TaskStatusDoing,
		Summary:           "Done bus test",
		CompleteNote:      "Verified event bus",
	})

	attID := "att-bus-1"
	exit0 := 0
	now := time.Now().UTC()
	_ = srv.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      &exit0,
		CreatedAt:     now,
		FinishedAt:    &now,
	})

	// 2. Emit event via GlobalEventBus (as cuan-runner would)
	runner.EmitAttemptCompleted(ctx, runner.AttemptCompletedEvent{
		TaskID:        taskID,
		AttemptID:     attID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		ExitCode:      0,
		Status:        string(task.AttemptStatusSucceeded),
		SourceRoomID:  room.ID,
		Summary:       "Done bus test",
		CompleteNote:  "Verified event bus",
	})

	// 3. Drain room so review request executes
	var detail *task.TaskDetailResponse
	waitUntil(t, 2*time.Second, "task reaches done after scrum review", func() bool {
		srv.drainInboxRoom(room.ID)
		detail, _ = srv.taskSvc.GetTaskDetail(ctx, taskID)
		return detail != nil && detail.Status == task.TaskStatusDone
	})

	// 4. Verify task is completed
	if detail == nil {
		t.Fatalf("failed to get task detail")
	}
	if detail.Status != task.TaskStatusDone {
		t.Errorf("expected task status 'done', got '%s'", detail.Status)
	}
}

func TestPromptInjection_DirectContentVerification(t *testing.T) {
	// Verify AGENTS.md content
	guidance := cuanPrompt.GetAgentsGuidance()
	if !strings.Contains(guidance, "Zero Cognitive Fatigue") {
		t.Errorf("expected AGENTS.md guidance to contain 'Zero Cognitive Fatigue'")
	}
	if !strings.Contains(guidance, "Mandatory Design & UX Definition of Done") {
		t.Errorf("expected AGENTS.md guidance to contain 'Mandatory Design & UX Definition of Done'")
	}

	// Verify Scrum rules content (§1–§13)
	scrum := cuanPrompt.GetScrumRules()
	if !strings.Contains(scrum, "Agentic Scrum Rules (§1–§13)") {
		t.Errorf("expected scrum rules to contain title")
	}
	if !strings.Contains(scrum, "1. Tim dan batas repository") {
		t.Errorf("expected rule 1")
	}
	if !strings.Contains(scrum, "7. Evaluasi DoD") {
		t.Errorf("expected rule 7")
	}
	if !strings.Contains(scrum, "13. Poin keputusan untuk PO") {
		t.Errorf("expected rule 13")
	}

	// Verify Runner prompt construction
	runnerPrompt := cuanPrompt.BuildRunnerPrompt("Fix bug", "Check unit test", "context info")
	if !strings.Contains(runnerPrompt, "=== MANDATORY REPOSITORY GUIDANCE (AGENTS.md) ===") {
		t.Errorf("expected runner prompt to contain AGENTS.md banner")
	}
	// The runner prompt deliberately does not inject the coordinator Scrum
	// Rules banner (see TestBuildRunnerPrompt); Scrum rules belong to the
	// chat/coordinator prompt, checked below.
	if strings.Contains(runnerPrompt, "=== AGENTIC SCRUM RULES FOR DEVELOPMENT TEAM (§1–§13) ===") {
		t.Errorf("runner prompt must not contain coordinator Scrum rules banner")
	}

	// Verify Chat prompt additions
	chatAdditions := cuanPrompt.GetChatPromptAdditions()
	if !strings.Contains(chatAdditions, "=== MANDATORY REPOSITORY GUIDANCE (AGENTS.md) ===") {
		t.Errorf("expected chat additions to contain AGENTS.md banner")
	}
	if !strings.Contains(chatAdditions, "=== AGENTIC SCRUM RULES (§1–§13) ===") {
		t.Errorf("expected chat additions to contain Scrum rules banner")
	}
}

func TestScrumFallbackCannotApproveSummaryWithoutCriterionEvidence(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{Summary: "Finished", CompleteNote: "Checked", DoDChecklist: []task.DoDItem{{Text: "Check actual result", Completed: false}}}, LatestAttempt: &task.TaskAttempt{Status: task.AttemptStatusSucceeded, AttemptNumber: 1}}
	if decision := evaluateTaskDoDDeterministic(d); decision.Decision == "pass" {
		t.Fatal("fallback approved unchecked criteria")
	}
	d.DoDChecklist[0].Completed = true
	if decision := evaluateTaskDoDDeterministic(d); decision.Decision == "pass" {
		t.Fatal("fallback approved criterion without evidence")
	}
	d.DoDChecklist[0].Evidence = "Observed output matched expected value"
	if decision := evaluateTaskDoDDeterministic(d); decision.Decision != "pass" {
		t.Fatalf("verified result rejected: %+v", decision)
	}
}

func TestCancelledTaskReviewNeverClaimsAcceptanceOrRequestsRevision(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{Status: task.TaskStatusBlocked, DoDChecklist: []task.DoDItem{{Text: "Create the actual file", Completed: false}}}, LatestAttempt: &task.TaskAttempt{Status: task.AttemptStatusCanceled, AttemptNumber: 1}}
	result := evaluateTaskDoDDeterministic(d)
	if result.Decision != "blocked" || result.Revision != "" || strings.Contains(result.Explanation, "[x]") || strings.Contains(result.Explanation, "PO") || !strings.Contains(result.Explanation, "dibatalkan") {
		t.Fatalf("misleading canceled review: %+v", result)
	}
}

func TestScrumFallbackChatCopyPreservesFullEvidenceAndTechnicalRevision(t *testing.T) {
	d := &task.TaskDetailResponse{Task: task.Task{Summary: "Saved result", CompleteNote: "INTERNAL_EVIDENCE_ONLY: full verification report", DoDChecklist: []task.DoDItem{{Text: "Original criterion", Completed: true, Evidence: "INTERNAL_EVIDENCE_ONLY: observed expected output"}}}, LatestAttempt: &task.TaskAttempt{ID: "attempt", Status: task.AttemptStatusSucceeded, AttemptNumber: 1}}
	decision := evaluateTaskDoDDeterministic(d)
	if decision.Decision != "pass" || strings.Contains(decision.Explanation, "INTERNAL_EVIDENCE_ONLY") || strings.Contains(decision.Explanation, "###") || strings.Contains(decision.Explanation, "[x]") {
		t.Fatal("chat repeated internal review document", decision)
	}
	if d.DoDChecklist[0].Evidence != "INTERNAL_EVIDENCE_ONLY: observed expected output" || !d.DoDChecklist[0].Completed {
		t.Fatal("chat simplification lost evidence")
	}
	exit := 1
	d.LatestAttempt.Status = task.AttemptStatusFailed
	d.LatestAttempt.ExitCode = &exit
	d.LatestAttempt.ErrorMessage = "INTERNAL_DIAGNOSTIC_ONLY: undefined variable foo"
	decision = evaluateTaskDoDDeterministic(d)
	if decision.Decision != "revise" || !strings.Contains(decision.Revision, "undefined variable foo") || strings.Contains(decision.Explanation, "INTERNAL_DIAGNOSTIC_ONLY") || strings.Contains(decision.Explanation, "otomatis") {
		t.Fatal("lost correction detail or promised an unrecorded launch", decision)
	}
}

func TestAutonomousScrumEngine_TaskAlreadyDone_DeliversProactiveSummary(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "scrum_master",
		Name:    "Scrum Master",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})
	roomID := cuanDB.GenerateUUID()
	room := &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent-topic:scrum_master",
		Title:     "Scrum Room",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	taskID := "task-scrum-done-proactive"
	tItem := &task.Task{
		ID:           taskID,
		Title:        "Feature Delta: Payment reconciliation",
		Instructions: "Reconcile payment records and activate access.",
		ProjectID:    "default",
		SourceRoomID: room.ID,
		Status:       task.TaskStatusDone,
		Summary:      "Akun customer rifqi270994@gmail.com dan payment ID 76 berhasil diaktifkan penuh.",
		CompleteNote: "Data membership 21004 aktif pada live API Dojo.",
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attID := "att-scrum-done-1"
	exit0 := 0
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      &exit0,
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// Trigger attempt completion event through Scrum Engine
	srv.handleRunnerAttemptCompleted(ctx, runner.AttemptCompletedEvent{TaskID: taskID, AttemptID: attID, Status: string(task.AttemptStatusSucceeded), ExitCode: 0, Summary: tItem.Summary, CompleteNote: tItem.CompleteNote, SourceRoomID: room.ID})

	// Verify that the completion summary report was immediately and proactively posted to the room
	messages, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	found := false
	for _, m := range messages {
		if strings.Contains(m.Content, tItem.Summary) && strings.Contains(m.Content, taskID) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected proactive completion summary report in chat room")
	}
}

func TestAutonomousScrumEngine_BackgroundTask_DoesNotHijackUnrelatedRoom(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "scrum_master",
		Name:    "Scrum Master",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})
	roomID := cuanDB.GenerateUUID()
	room := &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj-unrelated",
		Topic:     "unrelated conversation",
		Title:     "User Chat Room",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("failed to create room: %v", err)
	}

	taskID := "task-background-maintenance"
	tItem := &task.Task{
		ID:           taskID,
		Title:        "Routine code health maintenance",
		Instructions: "Inspect dependencies and run security audit",
		ProjectID:    "proj-unrelated",
		SourceRoomID: "", // pure background task
		Status:       task.TaskStatusDone,
		Summary:      "All dependencies inspected and healthy.",
		CompleteNote: "Security check passed with 0 vulnerabilities.",
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attID := "att-bg-done-1"
	exit0 := 0
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "cuan-runner",
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      &exit0,
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// Trigger attempt completion event with NO room specified
	srv.handleRunnerAttemptCompleted(ctx, runner.AttemptCompletedEvent{TaskID: taskID, AttemptID: attID, Status: string(task.AttemptStatusSucceeded), ExitCode: 0, Summary: tItem.Summary, CompleteNote: tItem.CompleteNote})

	// Verify that the unrelated room was NOT spammed with the background task completion
	messages, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatalf("failed to list messages: %v", err)
	}
	for _, m := range messages {
		if strings.Contains(m.Content, taskID) || strings.Contains(m.Content, tItem.Summary) {
			t.Errorf("unrelated chat room was hijacked by background task completion: %s", m.Content)
		}
	}
}

func TestShouldSkipDuplicateInboxReply(t *testing.T) {
	ctx := context.Background()
	srv, _ := setupTestChatServer(t)
	roomID := cuanDB.GenerateUUID()
	if err := srv.projectStudioRepo.CreateRoom(ctx, &cuanDB.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Dedup Room"}); err != nil {
		t.Fatal(err)
	}
	firstUserMsg := cuanDB.GenerateUUID()
	secondUserMsg := cuanDB.GenerateUUID()
	now := time.Now().UTC()

	// 1. User reply "Siap" to u1; same reply to u2 must NOT be skipped, while exact duplicate to u1 IS skipped.
	if err := srv.projectStudioRepo.CreateMessage(ctx, &cuanDB.ProjectMessage{
		ID: cuanDB.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "agent_cuan",
		Content: "Siap", ReplyToID: &firstUserMsg, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if !shouldSkipDuplicateInboxReply(ctx, srv.projectStudioRepo, roomID, firstUserMsg, "Siap", false) {
		t.Fatal("expected exact duplicate reply to same user message to be skipped")
	}
	if shouldSkipDuplicateInboxReply(ctx, srv.projectStudioRepo, roomID, secondUserMsg, "Siap", false) {
		t.Fatal("expected legitimate short reply to a different user message NOT to be skipped")
	}

	// 2. Scrum Engine already posted completion for task t_123 -> snapshotReview completion MUST be skipped.
	if err := srv.projectStudioRepo.CreateMessage(ctx, &cuanDB.ProjectMessage{
		ID: cuanDB.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "scrum_master",
		Content: "Hasil pekerjaan memenuhi kriteria yang disepakati.\n\nFix selesai.\n\n[View work](/tasks/t_123)", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if !shouldSkipDuplicateInboxReply(ctx, srv.projectStudioRepo, roomID, "", "Pekerjaan telah selesai dan diverifikasi.\n\nFix selesai.\n\n[View work](/tasks/t_123)", true) {
		t.Fatal("expected duplicate completion notice for t_123 to be skipped")
	}

	// 3. Customer draft for t_123 is NOT skipped if previous message had no draft, and IS skipped once draft exists.
	draftMsg := "Investigasi selesai.\n\n**Draf balasan untuk pengunjung:**\n> Halo kak, sudah beres!\n\n[View work](/tasks/t_123)"
	if shouldSkipDuplicateInboxReply(ctx, srv.projectStudioRepo, roomID, "", draftMsg, true) {
		t.Fatal("expected customer reply draft NOT to be skipped when no draft was posted yet")
	}
	if err := srv.projectStudioRepo.CreateMessage(ctx, &cuanDB.ProjectMessage{
		ID: cuanDB.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "scrum_master",
		Content: draftMsg, CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if !shouldSkipDuplicateInboxReply(ctx, srv.projectStudioRepo, roomID, "", draftMsg, true) {
		t.Fatal("expected duplicate customer reply draft to be skipped")
	}
}

func TestEnsureTaskCompletionDeliveredSkipsUnifiedCompletionMessage(t *testing.T) {
	srv, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	roomID := cuanDB.GenerateUUID()
	now := time.Now().UTC()
	if err := srv.projectStudioRepo.CreateMessage(ctx, &cuanDB.ProjectMessage{
		ID:         cuanDB.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "cuan",
		Content:    "Pekerjaan **Audit Branch** telah selesai dan diverifikasi.\n\n[Lihat rincian pekerjaan](/tasks/t_456)",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	srv.ensureTaskCompletionDelivered(ctx, &task.TaskDetailResponse{
		Task: task.Task{ID: "t_456", Status: task.TaskStatusDone, SourceRoomID: roomID, Summary: "Audit selesai"},
	}, roomID)
	msgs, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected no duplicate Scrum Master message, got %d messages", len(msgs))
	}
}

func TestEnsureTaskCompletionDelivered_PostInvestigationEmitsProposalOnce(t *testing.T) {
	srv, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	roomID := cuanDB.GenerateUUID()
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "t_inv_1",
			Title:             "Sesi Analisis Mandiri: Audit MCP",
			Status:            task.TaskStatusDone,
			ProjectID:         "cuan",
			SourceRoomID:      roomID,
			Summary:           "Ditemukan 7 celah nyata dan daftar perbaikan konkret.",
			ExecutionCategory: task.ExecutionCategoryReadOnly,
			CreatedAt:         time.Now().UTC().Add(-time.Minute),
		},
	}
	srv.ensureTaskCompletionDelivered(ctx, detail, roomID)
	srv.ensureTaskCompletionDelivered(ctx, detail, roomID)

	msgs, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	if plan := parseInboxApprovalPlan(msgs[0].Content); plan != nil {
		t.Fatalf("expected no blanket cuan-approval card in delivered completion message, got: %s", msgs[0].Content)
	}
}

// A completion recovered by the repair sweep must say the same thing a normal
// completion says. This path used to hand-roll its own plain bubble, so a code
// task that was already merged and live reached the owner as a bare "sudah
// selesai dan diverifikasi" with none of the publication status or structured
// evidence the canonical formatter carries (production msg_36036dc9).
func TestEnsureTaskCompletionDeliveredReportsLivePublication(t *testing.T) {
	srv, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	roomID := cuanDB.GenerateUUID()
	commit := strings.Repeat("a", 40)
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "t_live_1",
			Title:             "Rilis ulang demo",
			Status:            task.TaskStatusDone,
			ProjectID:         "cuan",
			SourceRoomID:      roomID,
			Summary:           "Demo kini menyajikan versi main terbaru.",
			CompleteNote:      "🚀 Perubahan telah berhasil diterapkan (Commit " + commit + ").",
			CommitSHA:         commit,
			ExecutionCategory: task.ExecutionCategoryCode,
		},
	}
	srv.ensureTaskCompletionDelivered(ctx, detail, roomID)
	srv.ensureTaskCompletionDelivered(ctx, detail, roomID)

	msgs, err := srv.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected exactly one completion bubble, got %d", len(msgs))
	}
	if !strings.Contains(msgs[0].Content, "sudah aktif berjalan di produksi") {
		t.Fatalf("expected live publication status, got: %s", msgs[0].Content)
	}
	if strings.Contains(msgs[0].Content, "```cuan-details") {
		t.Fatalf("completion bubble must not include cuan-details: %s", msgs[0].Content)
	}
}
