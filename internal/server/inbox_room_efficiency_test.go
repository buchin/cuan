package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestExplicitNewInstructionNotBlockedByPriorContinuationCard(t *testing.T) {
	s, d, reviewReq := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Cuan", LocalPath: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	decision := inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "Read-only audit needs owner decision.",
		Explanation:   "Silakan lanjutkan perbaikan.",
		RemainingWork: "implementation",
		Revision:      "Continue read-only audit.",
	}
	if _, err := s.saveReviewAssessment(ctx, d, reviewReq, decision); err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	cardPlan := inboxApprovalPlan{
		Title:       "Lanjutkan perbaikan",
		Description: decision.Explanation,
		ProjectID:   d.ProjectID,
		Continuation: &inboxContinuationPlan{
			RemainingWork:       "implementation",
			TaskID:              d.ID,
			AttemptID:           d.LatestAttempt.ID,
			AssessmentRequestID: reviewReq.RequestID,
			Revision:            decision.Revision,
		},
	}
	rawPlan, _ := json.Marshal(cardPlan)
	cardMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     reviewReq.RoomID,
		AuthorType: "agent",
		AuthorID:   reviewReq.AgentID,
		Content:    "```cuan-approval\n" + string(rawPlan) + "\n```",
		CreatedAt:  now.Add(time.Second),
		UpdatedAt:  now.Add(time.Second),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, cardMsg); err != nil {
		t.Fatal(err)
	}

	store := s.projectStudioRepo.(db.InboxRequestRepository)
	newMsgID := db.GenerateUUID()
	newReq := db.InboxRequest{
		OwnerID:     reviewReq.OwnerID,
		AgentID:     reviewReq.AgentID,
		RoomID:      reviewReq.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   newMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: "new-explicit-work",
		State:       "running",
		CreatedAt:   now.Add(2 * time.Second),
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, newReq, &db.ProjectMessage{
		ID:         newMsgID,
		RoomID:     reviewReq.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		Content:    "Benahin project di chat ini ke cuan, dan jalankan task perbaikan",
		CreatedAt:  now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	delegationPayload, _ := json.Marshal(inboxDelegation{
		Title:             "Perbaiki lifecycle sesi terminal",
		Description:       "Perbaiki sinkronisasi status sesi terminal backend dan frontend.",
		ProjectID:         d.ProjectID,
		AuthorizationID:   newMsgID,
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	out := s.applyInboxDelegation(ctx, newReq, "Siap, langsung saya jalankan.\n```cuan-delegate\n"+string(delegationPayload)+"\n```")
	if strings.Contains(out, "the continuation differs from the approved recommendation") || strings.Contains(out, "I could not start the work") {
		t.Fatalf("explicit new task instruction was blocked by prior continuation card: %s", out)
	}
	if !strings.Contains(out, "/tasks/") {
		t.Fatalf("expected created task link in delegation output, got: %s", out)
	}

	// Negative control: bare affirmation ("Gas") after a continuation card MUST still bind to the continuation.
	affMsgID := db.GenerateUUID()
	affReq := db.InboxRequest{
		OwnerID:     reviewReq.OwnerID,
		AgentID:     reviewReq.AgentID,
		RoomID:      reviewReq.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   affMsgID,
		ReplyID:     db.GenerateUUID(),
		PayloadHash: "affirmation",
		State:       "running",
		CreatedAt:   now.Add(3 * time.Second),
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := store.AcceptInboxRequest(ctx, affReq, &db.ProjectMessage{
		ID:         affMsgID,
		RoomID:     reviewReq.RoomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		Content:    "Gas",
		CreatedAt:  now.Add(3 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Make cardMsg immediately precede affReq
	cardMsg2 := *cardMsg
	cardMsg2.ID = db.GenerateUUID()
	cardMsg2.CreatedAt = now.Add(2500 * time.Millisecond)
	if err := s.projectStudioRepo.CreateMessage(ctx, &cardMsg2); err != nil {
		t.Fatal(err)
	}
	swappedPayload, _ := json.Marshal(inboxDelegation{
		Title:           "Task lain",
		Description:     "Scope beda",
		ProjectID:       d.ProjectID,
		AuthorizationID: affMsgID,
	})
	neg := s.applyInboxDelegation(ctx, affReq, "```cuan-delegate\n"+string(swappedPayload)+"\n```")
	if !strings.Contains(neg, "the continuation differs from the approved recommendation") {
		t.Fatalf("expected bare affirmation to enforce continuation check, got: %s", neg)
	}
}

func TestDeterministicAcceptanceGapSkipsDuplicateManagerAssessments(t *testing.T) {
	s, d, reviewReq := stalledReviewFixture(t, "running")
	ctx := context.Background()
	now := time.Now().UTC()

	for i := 0; i < 3; i++ {
		if _, err := s.taskSvc.CreateAttempt(ctx, d.ID, reviewReq.OwnerID, task.CreateAttemptRequest{
			RunnerID:  "runner-1",
			AgentName: reviewReq.AgentID,
			RequestID: db.GenerateUUID(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Leave one DoD item unchecked so enforcePassEvidenceAndScope deterministically rejects pass.
	d.DoDChecklist = []task.DoDItem{{ID: "dod_1", Text: "Required evidence", Completed: false}}
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Point reviewReq at latest attempt
	key := "task-review:" + fresh.LatestAttempt.ID
	req2 := db.InboxRequest{
		OwnerID:     reviewReq.OwnerID,
		AgentID:     reviewReq.AgentID,
		RoomID:      reviewReq.RoomID,
		RequestID:   delegationMessageID(key),
		MessageID:   delegationMessageID(key + ":input"),
		ReplyID:     delegationMessageID(key + ":reply"),
		PayloadHash: delegationMessageID(key),
		State:       "running",
		CreatedAt:   now.Add(time.Minute),
		Deadline:    now.Add(time.Hour),
	}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := repo.AcceptInboxRequest(ctx, req2, &db.ProjectMessage{
		ID:         req2.MessageID,
		RoomID:     req2.RoomID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    "Review [Task](/tasks/" + d.ID + ")",
		CreatedAt:  now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	beforeCount := len(reviewRequests(t, s, reviewReq.RoomID))
	_ = s.applyInboxReviewEvaluation(ctx, req2, `{"decision":"pass","visual_inspection":"","source_review":"not_checked","finding":"All good","remaining_work":"none","explanation":"Done","revision":""}`)
	afterCount := len(reviewRequests(t, s, reviewReq.RoomID))
	if afterCount != beforeCount {
		t.Fatalf("expected zero extra queueManagerAssessment requests on deterministic DoD gap, got %d -> %d", beforeCount, afterCount)
	}

	// Also verify queueManagerAssessment does not mint :retry when origin is already the :manager: key.
	mgrKey := managerReviewKey(fresh)
	mgrReq := req2
	mgrReq.RequestID = delegationMessageID(mgrKey)
	if s.queueManagerAssessment(ctx, mgrReq, fresh) {
		t.Fatal("expected queueManagerAssessment to reject :retry loop on completed :manager: request")
	}
}

func TestDirectWorkAndTargetAttachmentScoping(t *testing.T) {
	if !isDirectProjectWork("Benahin project di chat ini ke cuan, dan jalankan task perbaikan") {
		t.Fatal("expected 'Benahin ...' to match direct project work")
	}
	if !isDirectProjectWork("Tolong jalankan perbaikan session banner") {
		t.Fatal("expected 'Tolong jalankan perbaikan ...' to match direct project work")
	}
	if isDirectProjectWork("Kenapa sesi terminal berhenti?") {
		t.Fatal("did not expect diagnostic question to match direct project work")
	}

	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	ownerID := "owner_att_scope"
	t.Setenv("HOME", t.TempDir())
	attID := db.GenerateUUID()
	dir := filepath.Join(os.Getenv("HOME"), ".local", "share", "cuan", "attachments", ownerID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attFile := filepath.Join(dir, attID)
	if err := os.WriteFile(attFile, []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	// Save attachment metadata expected by loadAttachment if needed, or test empty target message cleanly
	roomID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Scope"})
	oldMsgID := db.GenerateUUID()
	newMsgID := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: oldMsgID, RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
		Content: encodeAttachmentMessage("Old screenshot", []string{attID}), CreatedAt: time.Now().UTC().Add(-time.Minute),
	})
	_ = s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: newMsgID, RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
		Content: "Lah kok kacau gini responnya", CreatedAt: time.Now().UTC(),
	})

	paths := s.inboxTargetAttachmentPaths(ctx, db.InboxRequest{OwnerID: ownerID, RoomID: roomID, MessageID: newMsgID})
	if len(paths) != 0 {
		t.Fatalf("expected target message without attachments to return 0 paths, got %v", paths)
	}
}

func TestRequestFailedAccountDeprioritizedAcrossStages(t *testing.T) {
	s, _, registered, p, b, home, backupHome := setupFailoverFixture(t)
	owner := p.OwnerID
	if _, err := agent.SetProviderAccountFailover(owner, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFailover(owner, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "generic-error"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	ctx := withInboxRequestFailedAccounts(context.Background())
	prompt := "Your display name: @main\nhello"

	// Stage 1: primary fails with a non-quota error, records primary in ctx, and fails over to backup.
	out1, fail1 := s.executeInboxWithFailover(ctx, owner, registered, prompt, home, t.TempDir(), false, nil)
	if fail1 != "" || !strings.Contains(out1, "Same agent backup answer") {
		t.Fatalf("expected stage 1 failover to backup, got out=%q fail=%q", out1, fail1)
	}
	if !isInboxRequestFailedAccount(ctx, p.ID) {
		t.Fatalf("expected primary account %s to be marked failed in request context", p.ID)
	}

	// Stage 2 (e.g. delegation_recovery): even if primary stopped failing, the same request must prefer healthy backup first.
	_ = os.Remove(filepath.Join(home, "generic-error"))
	out2, fail2 := s.executeInboxWithFailover(ctx, owner, registered, prompt, home, t.TempDir(), false, nil)
	if fail2 != "" || !strings.Contains(out2, "Same agent backup answer") {
		t.Fatalf("expected stage 2 to use healthy backup directly, got out=%q fail=%q", out2, fail2)
	}

	pCalls, _ := os.ReadFile(filepath.Join(home, "calls"))
	bCalls, _ := os.ReadFile(filepath.Join(backupHome, "calls"))
	if len(pCalls) != 1 {
		t.Fatalf("expected failed primary account to be called only once in stage 1, got %d calls", len(pCalls))
	}
	if len(bCalls) != 2 {
		t.Fatalf("expected healthy backup account to serve both stage 1 failover and stage 2 directly, got %d calls", len(bCalls))
	}
}

func TestRecoverCoordinatorReplyRejectsNonDelegateActionWithDelegationClaim(t *testing.T) {
	claimReply := "Ane lempar ke tim dev sekarang, task-nya langsung masuk antrean."
	for _, actionKind := range []string{"approval", "project"} {
		raw, _ := json.Marshal(map[string]any{
			"reply":       claimReply,
			"topic_title": "Test",
			"action": map[string]any{
				"kind":    actionKind,
				"payload": map[string]any{"title": "Proposal", "action": "create", "name": "Proyek"},
			},
		})
		out, reason := recoverCoordinatorReplyContent(string(raw), false)
		if out != "" || reason == "" {
			t.Fatalf("%s with unbacked delegation claim should fail validation, got out=%q reason=%q", actionKind, out, reason)
		}
	}

	rawDelegate, _ := json.Marshal(map[string]any{
		"reply":       claimReply,
		"topic_title": "Test",
		"action": map[string]any{
			"kind":    "delegation",
			"payload": validInvariantDelegation(db.InboxRequest{MessageID: "msg_delegate_ok"}),
		},
	})
	out, reason := recoverCoordinatorReplyContent(string(rawDelegate), false)
	if reason != "" || !strings.Contains(out, "```cuan-delegate") {
		t.Fatalf("cuan-delegate should pass validation, got out=%q reason=%q", out, reason)
	}
}

func TestApplyInboxDelegationDistinguishesNonApprovalClaimFailure(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Dropdown pemilihan project di halaman new work ide bagus ga?")

	out := s.applyInboxReplyActions(ctx, q, "Ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.", nil)
	if strings.Contains(out, "lempar") {
		t.Fatalf("unbacked delegation claim leaked to owner: %q", out)
	}
	if strings.Contains(out, "the approval was received") {
		t.Fatalf("non-approval question turn must not claim approval was received: %q", out)
	}
	if !strings.Contains(out, "execution was not approved yet") {
		t.Fatalf("expected non-approval explanation, got %q", out)
	}
}

func TestSlowFreeRouteSkipsInPlaceFormatRepairAndFailsOver(t *testing.T) {
	oldThreshold := inboxSlowFreeRepairThreshold
	inboxSlowFreeRepairThreshold = 50 * time.Millisecond
	t.Cleanup(func() { inboxSlowFreeRepairThreshold = oldThreshold })

	s, _, registered, p, _, home, backupHome := setupFailoverFixture(t)
	owner := p.OwnerID
	configureOpenCodeBrainForTest(t, s)
	freeBrain, err := agent.EnsureBYOKProviderAccountWithCredential(owner, agent.ProviderOpenCode, "OpenCode", "openrouter/free", "https://openrouter.ai/api/v1", "sk-or-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.SetProviderAccountFailover(owner, freeBrain.ID, true); err != nil {
		t.Fatal(err)
	}
	freeHome, err := agent.ProviderAccountHome(owner, freeBrain.ID)
	if err != nil {
		t.Fatal(err)
	}

	bin := filepath.Dir(home)
	openCodeScript := "#!/bin/sh\n" +
		"printf 'x' >> \"$HOME/opencode-calls\"\n" +
		"sleep 0.1\n" +
		"echo 'not valid json envelope'\n"
	opencodeBin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(opencodeBin, []byte(openCodeScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(opencodeBin)+":"+bin+":/usr/bin:/bin")

	ctx := withInboxRequestFailedAccounts(context.Background())
	out, failure := s.executeInboxWithFailover(ctx, owner, registered, "Your display name: @main\nhello", home, t.TempDir(), false, nil)
	if failure != "" || (!strings.Contains(out, "Primary") && !strings.Contains(out, "backup")) {
		t.Fatalf("expected failover to answer, got out=%q failure=%q", out, failure)
	}
	freeCalls, _ := os.ReadFile(filepath.Join(freeHome, "opencode-calls"))
	if string(freeCalls) != "x" {
		t.Fatalf("expected slow free brain to be called once without in-place format_repair, got %q (backup=%q)", string(freeCalls), backupHome)
	}
}

func TestInboxFailoverMarksRevokedAuthAccountLoginRequired(t *testing.T) {
	s, _, registered, p, _, home, backupHome := setupFailoverFixture(t)
	owner := p.OwnerID
	if _, err := agent.SetProviderAccountFailover(owner, p.ID, true); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"printf 'x' >> \"$HOME/calls\"\n" +
		"if [ \"$HOME\" = \"" + home + "\" ]; then\n" +
		"  echo 'Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again.' 1>&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"printf '%s\\n' '{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"{\\\"reply\\\":\\\"Same agent backup answer\\\",\\\"topic_title\\\":\\\"\\\",\\\"action\\\":null}\"}}'\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	installInboxSandboxStub(t, bin)
	t.Setenv("PATH", bin+":/usr/bin:/bin")

	out, failure := s.executeInboxWithFailover(context.Background(), owner, registered, "hello", home, t.TempDir(), false, nil)
	if failure != "" || !strings.Contains(out, "Same agent backup answer") {
		t.Fatalf("expected backup answer, got out=%q failure=%q", out, failure)
	}
	updated, err := agent.GetProviderAccount(owner, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.State != "login_required" {
		t.Fatalf("revoked account state = %q, want login_required", updated.State)
	}
	backupCalls, _ := os.ReadFile(filepath.Join(backupHome, "calls"))
	if string(backupCalls) != "x" {
		t.Fatalf("expected backup called once, got %q", string(backupCalls))
	}
}
