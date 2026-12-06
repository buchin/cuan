package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxContinuationRequiresCurrentSavedAssessment(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	decision := inboxReviewEvaluation{Decision: "revise", Explanation: "Evidence is missing.", Revision: "Run only the missing original checks; preserve saved work.", RemainingWork: "verification"}
	if _, err := s.saveReviewAssessment(ctx, d, q, decision); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	plan := parseInboxApprovalPlan(continuationPlan(d, q.RequestID, decision))
	if plan == nil {
		t.Fatal("no executable proposal")
	}
	if err := s.validateInboxContinuation(ctx, q.RoomID, plan); err != nil {
		t.Fatal(err)
	}
	store := s.projectStudioRepo.(db.InboxRequestRepository)
	proposalRequest := q
	proposalRequest.RequestID, proposalRequest.MessageID, proposalRequest.ReplyID = db.GenerateUUID(), db.GenerateUUID(), db.GenerateUUID()
	proposalRequest.State = "queued"
	if _, _, err := store.AcceptInboxRequest(ctx, proposalRequest, &db.ProjectMessage{ID: proposalRequest.MessageID, RoomID: q.RoomID, AuthorType: "system", Content: "Saved recommendation", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	proposalRequest.State = "completed"
	if err := store.FinishInboxRequest(ctx, proposalRequest, &db.ProjectMessage{ID: proposalRequest.ReplyID, RoomID: q.RoomID, AuthorType: "agent", AuthorID: q.AgentID, Content: continuationPlan(d, q.RequestID, decision), CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.persistedInboxPlan(ctx, q.RoomID, q.OwnerID, q.AgentID, proposalRequest.ReplyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.persistedInboxPlan(ctx, q.RoomID, "different-owner", q.AgentID, proposalRequest.ReplyID); err == nil {
		t.Fatal("foreign owner approved proposal")
	}
	raw := approvedPlanDelegation(&approvedInboxPlan{Plan: *plan}, "owner-approval")
	_, parsed, err := parseInboxDelegation(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed == nil || parsed.TaskID != d.ID || parsed.Revision != decision.Revision || parsed.AuthorizationID != "owner-approval" || parsed.Title != "" {
		t.Fatal("approval did not continue the original task", raw)
	}
	original, _ := json.Marshal(plan)
	for _, status := range []string{task.TaskStatusDone, "cancelled", task.TaskStatusDoing} {
		item, err := s.taskSvc.Store().GetTask(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		item.Status = status
		if err := s.taskSvc.Store().UpdateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		if s.validateInboxContinuation(ctx, q.RoomID, plan) == nil {
			t.Fatal("accepted proposal after task state changed", status)
		}
	}
	if _, err := s.taskSvc.UpdateTask(ctx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"revision", "description", "attempt", "assessment", "room"} {
		var altered inboxApprovalPlan
		_ = json.Unmarshal(original, &altered)
		room := q.RoomID
		switch scenario {
		case "revision":
			altered.Continuation.Revision = "Do unrelated work."
		case "description":
			altered.Description = "A different visible promise."
		case "attempt":
			altered.Continuation.AttemptID = "old-attempt"
		case "assessment":
			altered.Continuation.AssessmentRequestID = "not-saved"
		case "room":
			room = "other-room"
		}
		if s.validateInboxContinuation(ctx, room, &altered) == nil {
			t.Fatal("accepted altered proposal", scenario)
		}
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "newer-attempt", TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if s.validateInboxContinuation(ctx, q.RoomID, plan) == nil {
		t.Fatal("accepted stale attempt proposal")
	}
	// A lost HTTP response can be retried after execution has already changed
	// the task. A previously accepted decision must remain readable/idempotent;
	// it must not be confused with a fresh approval of stale work.
	approval := q
	approval.RequestID = delegationMessageID("approve-plan:" + q.RoomID + ":" + proposalRequest.ReplyID)
	approval.MessageID, approval.ReplyID = db.GenerateUUID(), db.GenerateUUID()
	approval.State = "queued"
	decisionEnvelope, _ := json.Marshal(attachmentMessage{Text: "Approved: " + plan.Title, Approval: &approvedInboxPlan{MessageID: proposalRequest.ReplyID, Plan: *plan}})
	if _, _, err := store.AcceptInboxRequest(ctx, approval, &db.ProjectMessage{ID: approval.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: attachmentEnvelope + string(decisionEnvelope), CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.persistedInboxPlan(ctx, q.RoomID, q.OwnerID, q.AgentID, proposalRequest.ReplyID); err != nil {
		t.Fatal("accepted decision replay lost its receipt", err)
	}
	if s.validateInboxContinuation(ctx, q.RoomID, plan) == nil {
		t.Fatal("receipt replay authorized a new stale execution")
	}
}

func TestInboxContinuationApprovalHTTPReplaySurvivesTaskAdvance(t *testing.T) {
	s, token, call, _ := inboxFixture(t)
	s.inboxStopping.Store(true) // Test durable HTTP admission without provider work.
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	now := time.Now().UTC()
	store := s.projectStudioRepo.(db.InboxRequestRepository)
	source := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), PayloadHash: "source", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err := store.AcceptInboxRequest(ctx, source, &db.ProjectMessage{ID: source.MessageID, RoomID: room, AuthorType: "user", Content: "Check the saved work.", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	source.State = "completed"
	if err := store.FinishInboxRequest(ctx, source, nil); err != nil {
		t.Fatal(err)
	}
	item := &task.Task{ID: "continuation-http-task", ProjectID: "default", SourceRoomID: room, SourceMessageID: source.MessageID, Instructions: "Cuan managed delegation v1.\nCheck the saved work.", Title: "Check saved work", Status: task.TaskStatusBlocked, CreatedAt: now, UpdatedAt: now}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "http-source-attempt", TaskID: item.ID, Status: task.AttemptStatusFailed, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	proposal := source
	proposal.RequestID, proposal.MessageID, proposal.ReplyID = db.GenerateUUID(), db.GenerateUUID(), db.GenerateUUID()
	proposal.PayloadHash, proposal.State = "proposal", "queued"
	if _, _, err := store.AcceptInboxRequest(ctx, proposal, &db.ProjectMessage{ID: proposal.MessageID, RoomID: room, AuthorType: "system", Content: "Review saved work.", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	decision := inboxReviewEvaluation{Decision: "revise", Explanation: "A check is missing.", Revision: "Run the missing original check and report its actual result.", RemainingWork: "verification"}
	if _, err := s.saveReviewAssessment(ctx, d, proposal, decision); err != nil {
		t.Fatal(err)
	}
	proposal.State = "completed"
	content := continuationPlan(d, proposal.RequestID, decision)
	if err := store.FinishInboxRequest(ctx, proposal, &db.ProjectMessage{ID: proposal.ReplyID, RoomID: room, AuthorType: "agent", AuthorID: source.AgentID, Content: content, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	post := func() db.InboxRequest {
		t.Helper()
		body := fmt.Sprintf(`{"request_id":%q,"message":"Approve","approve_message_id":%q}`, db.GenerateUUID(), proposal.ReplyID)
		w := call("POST", "/api/v1/chat/conversations/"+room+"/messages", body)
		if w.Code != 200 && w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Request db.InboxRequest }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Request
	}
	accepted := post()
	item.Status = task.TaskStatusDoing
	if err := s.taskSvc.Store().UpdateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		replay := post()
		if replay.RequestID != accepted.RequestID || replay.MessageID != accepted.MessageID {
			t.Fatal("approval retry duplicated admission")
		}
	}
	requests, err := store.ListInboxRequests(ctx, room)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 {
		t.Fatal("replay inserted another request", len(requests))
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil || len(after.Attempts) != 1 || after.Status != task.TaskStatusDoing {
		t.Fatal("HTTP replay changed execution", err)
	}
}

func TestInboxContinuationBlockedVerdictIsNotExecutable(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	// A blocked verdict records a question or prerequisite. The review contract
	// forbids it from carrying a revision, so it must never authorize execution:
	// one tap used to re-run the whole task with the question as its prompt.
	decision := inboxReviewEvaluation{
		Decision:         "blocked",
		Finding:          "Hasil pekerjaan tersimpan, tetapi penerapannya di website belum bisa diverifikasi.",
		Explanation:      "Hasil pekerjaan tersimpan. Koneksi untuk memverifikasi website belum tersedia; pekerjaan ini belum bisa dinyatakan selesai.",
		RemainingWork:    "external",
		ManagerAction:    "wait",
		ManagerReason:    "The registered project has no usable production verification connection.",
		RequestedOutcome: "unfinished",
	}
	if _, err := s.saveReviewAssessment(ctx, d, q, decision); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	if plan := continuationPlan(d, q.RequestID, decision); plan != "" {
		t.Fatalf("blocked verdict produced an executable plan: %s", plan)
	}
	// Even a handcrafted card cannot borrow authority the assessment never wrote.
	crafted := &inboxApprovalPlan{
		Title:       "Lanjutkan: Landing page",
		Description: decision.Explanation,
		ProjectID:   d.ProjectID,
		Continuation: &inboxContinuationPlan{
			RemainingWork:       "external",
			TaskID:              d.ID,
			AttemptID:           d.LatestAttempt.ID,
			AssessmentRequestID: q.RequestID,
			Revision:            "Lanjutkan perbaikan Landing page sesuai persetujuan pemilik.",
		},
	}
	if err := s.validateInboxContinuation(ctx, q.RoomID, crafted); err == nil {
		t.Fatal("blocked verdict authorized an execution it never wrote")
	}
}

func TestInboxContinuationWatchdogCardApproval(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	decision := inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "Hasil pekerjaan tersimpan, tetapi pemeriksaan akhir belum lengkap.",
		Explanation:   "Hasil pekerjaan tersimpan. Pemeriksaan akhir perlu dilengkapi sebelum pekerjaan dinyatakan selesai.",
		RemainingWork: "verification",
		Revision:      "Lanjutkan pemeriksaan akhir pada hasil yang sudah tersimpan tanpa mengulang pekerjaan.",
	}
	if _, err := s.saveReviewAssessment(ctx, d, q, decision); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}

	room := q.RoomID
	ownerID := q.OwnerID
	now := time.Now().UTC()

	// Watchdog / Agent posts message directly to project_messages without an inbox_requests row
	cardMsgID := db.GenerateUUID()
	cardPlan := inboxApprovalPlan{
		Title:             "Lanjutkan: Landing page",
		Description:       decision.Explanation,
		ProjectID:         d.ProjectID,
		ExecutionCategory: "code",
		RequiredStages:    []string{"implement"},
		Continuation: &inboxContinuationPlan{
			RemainingWork:       "verification",
			TaskID:              d.ID,
			AttemptID:           d.LatestAttempt.ID,
			AssessmentRequestID: q.RequestID,
			Revision:            decision.Revision,
		},
	}
	rawPlan, _ := json.Marshal(cardPlan)
	cardMsgContent := fmt.Sprintf("Untuk melanjutkan perbaikan, silakan konfirmasi melalui tombol di bawah:\n\n```cuan-approval\n%s\n```\n\n[View work](/tasks/%s)", string(rawPlan), d.ID)
	cardMsg := &db.ProjectMessage{
		ID:         cardMsgID,
		RoomID:     room,
		AuthorType: "agent",
		AuthorID:   q.AgentID,
		Content:    cardMsgContent,
		CreatedAt:  now.Add(time.Second),
		UpdatedAt:  now.Add(time.Second),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, cardMsg); err != nil {
		t.Fatal(err)
	}

	// 1. Verify persistedInboxPlan resolves and validates the card
	plan, err := s.persistedInboxPlan(ctx, room, ownerID, q.AgentID, cardMsgID)
	if err != nil {
		t.Fatalf("persistedInboxPlan failed: %v", err)
	}
	if plan == nil || plan.Plan.Continuation == nil || plan.Plan.Continuation.TaskID != d.ID {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	// 2. Verify foreign owner is rejected
	if _, err := s.persistedInboxPlan(ctx, room, "foreign-owner", q.AgentID, cardMsgID); err == nil {
		t.Fatal("foreign owner was not rejected")
	}

	// 3. Verify conversational approval ("Gas") resolves conversationalApprovalID before new messages
	convApproveID := s.conversationalApprovalID(ctx, room, "Gas")
	if convApproveID != cardMsgID {
		t.Fatalf("conversationalApprovalID expected %q, got %q", cardMsgID, convApproveID)
	}

	// 4. Verify approve payload is accepted
	// Generate an authenticated user approval payload
	approvalID := delegationMessageID("approve-plan:" + room + ":" + cardMsgID)
	userMsgID := db.GenerateUUID()
	decisionEnvelope, _ := json.Marshal(attachmentMessage{
		Text:     "Approved: " + cardPlan.Title,
		Approval: &approvedInboxPlan{MessageID: cardMsgID, Plan: cardPlan},
	})
	store := s.projectStudioRepo.(db.InboxRequestRepository)
	userReq := db.InboxRequest{
		RoomID:      room,
		RequestID:   approvalID,
		PayloadHash: fmt.Sprintf("%x", sha256.Sum256(decisionEnvelope)),
		MessageID:   userMsgID,
		ReplyID:     db.GenerateUUID(),
		OwnerID:     ownerID,
		AgentID:     q.AgentID,
		State:       "queued",
		CreatedAt:   now.Add(2 * time.Second),
		Deadline:    now.Add(24 * time.Hour),
	}
	userMsg := &db.ProjectMessage{
		ID:         userMsgID,
		RoomID:     room,
		AuthorType: "user",
		Content:    attachmentEnvelope + string(decisionEnvelope),
		CreatedAt:  now.Add(2 * time.Second),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, userReq, userMsg); err != nil {
		t.Fatalf("AcceptInboxRequest failed: %v", err)
	}

	// Verify inboxApprovedPlan accepts this approved plan
	approved, err := s.inboxApprovedPlan(ctx, userReq)
	if err != nil {
		t.Fatalf("inboxApprovedPlan failed: %v", err)
	}
	if approved == nil || approved.MessageID != cardMsgID {
		t.Fatalf("expected approved plan for %s, got %+v", cardMsgID, approved)
	}
}

func TestInboxContinuationStaleCardAutoDismissedAndUpdated(t *testing.T) {
	s, token, call, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	now := time.Now().UTC()
	store := s.projectStudioRepo.(db.InboxRequestRepository)

	source := db.InboxRequest{
		OwnerID:     owner.ID,
		AgentID:     "agent_lifecycle",
		RoomID:      room,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		PayloadHash: "source-req",
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, source, &db.ProjectMessage{
		ID:         source.MessageID,
		RoomID:     room,
		AuthorType: "user",
		Content:    "Periksa timeline task chat.",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:              "task-stale-card-test",
		ProjectID:       "default",
		SourceRoomID:    room,
		SourceMessageID: source.MessageID,
		Instructions:    "Cuan managed delegation v1.\nPenyederhanaan Timeline Task Chat",
		Title:           "Penyederhanaan Timeline Task Chat",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	attemptItem := &task.TaskAttempt{
		ID:        "attempt-stale-card-test",
		TaskID:    taskItem.ID,
		Status:    task.AttemptStatusFailed,
		CreatedAt: now,
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attemptItem); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}

	proposal := source
	proposal.RequestID, proposal.MessageID, proposal.ReplyID = db.GenerateUUID(), db.GenerateUUID(), db.GenerateUUID()
	proposal.PayloadHash, proposal.State = "proposal", "completed"
	decision := inboxReviewEvaluation{
		Decision:      "revise",
		Explanation:   "Rilis hasil yang diperiksa belum tuntas.",
		Revision:      "Lengkapi pemeriksaan agar hasil pekerjaan bisa dipastikan.",
		RemainingWork: "verification",
	}
	if _, err := s.saveReviewAssessment(ctx, d, proposal, decision); err != nil {
		t.Fatal(err)
	}

	cardPlan := continuationPlan(d, proposal.RequestID, decision)
	cardMsgContent := fmt.Sprintf("Rilis hasil yang diperiksa belum tuntas.\n\nUntuk melanjutkan, silakan konfirmasi melalui tombol di bawah:%s\n\n[View work](/tasks/%s)", cardPlan, d.ID)
	cardMsg := &db.ProjectMessage{
		ID:         proposal.ReplyID,
		RoomID:     room,
		AuthorType: "agent",
		AuthorID:   source.AgentID,
		Content:    cardMsgContent,
		CreatedAt:  now.Add(time.Second),
		UpdatedAt:  now.Add(time.Second),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, cardMsg); err != nil {
		t.Fatal(err)
	}

	// 1. Initial State: Task is blocked, continuation card is present and approvable
	msgs, _, err := s.getFormattedMessagesResultPaged(ctx, room, "", 50, "")
	if err != nil {
		t.Fatalf("getFormattedMessagesResultPaged failed: %v", err)
	}
	var targetDTO *ChatMessageDTO
	for i := range msgs {
		if msgs[i].UUID == cardMsg.ID {
			targetDTO = &msgs[i]
			break
		}
	}
	if targetDTO == nil {
		t.Fatalf("target DTO for message %s not found", cardMsg.ID)
	}
	if targetDTO.ApprovalPlan == nil || targetDTO.ApprovalPlan.Title != "Lanjutkan pemeriksaan" {
		t.Fatalf("expected ApprovalPlan 'Lanjutkan pemeriksaan', got: %+v", targetDTO.ApprovalPlan)
	}

	// 2. Final State: Task is verified and marked DONE.
	// The card must be automatically DISMISSED (ApprovalPlan == nil, ApprovalTitle == "")
	// and the prompt text referencing the button stripped.
	itemDone, err := s.taskSvc.Store().GetTask(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	itemDone.Status = task.TaskStatusDone
	if err := s.taskSvc.Store().UpdateTask(ctx, itemDone); err != nil {
		t.Fatal(err)
	}

	msgs, _, err = s.getFormattedMessagesResultPaged(ctx, room, "", 50, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		if msgs[i].UUID == cardMsg.ID {
			targetDTO = &msgs[i]
			break
		}
	}
	if targetDTO.ApprovalPlan != nil {
		t.Fatalf("expected ApprovalPlan to be dismissed (nil) after task is done, got: %+v", targetDTO.ApprovalPlan)
	}
	if targetDTO.ApprovalTitle != "" {
		t.Fatalf("expected ApprovalTitle to be empty, got: %q", targetDTO.ApprovalTitle)
	}
	if strings.Contains(targetDTO.Message, "Untuk melanjutkan, silakan konfirmasi melalui tombol di bawah:") {
		t.Fatalf("expected stale prompt line to be stripped from message text, got: %s", targetDTO.Message)
	}

	// 4. Stale Card Click / Approval Rejection:
	// If a user clicks an expired/stale card, the API returns HTTP 409
	// with clean error message WITHOUT raw technical suffixes like ': continuationDescriptionMatches false'
	body := fmt.Sprintf(`{"request_id":%q,"message":"Approve","approve_message_id":%q}`, db.GenerateUUID(), cardMsg.ID)
	w := call("POST", "/api/v1/chat/conversations/"+room+"/messages", body)
	if w.Code != 409 {
		t.Fatalf("expected status 409 Conflict for stale card approval, got: %d (%s)", w.Code, w.Body.String())
	}
	var errResp struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("failed to decode error json: %v", err)
	}
	expectedMsg := "This recommendation is no longer current. Check the latest task result before approving."
	if errResp.Error != expectedMsg {
		t.Fatalf("expected clean error %q, got: %q", expectedMsg, errResp.Error)
	}
	if strings.Contains(errResp.Error, "continuationDescriptionMatches") || strings.Contains(errResp.Error, "status mismatch") {
		t.Fatalf("error exposed raw technical debugging detail: %q", errResp.Error)
	}
}
