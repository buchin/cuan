package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/task"
)

func stalledReviewFixture(t *testing.T, state string, executionStatus ...string) (*Server, *task.TaskDetailResponse, db.InboxRequest) {
	t.Helper()
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	now := time.Now().UTC()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	origin := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), PayloadHash: db.GenerateUUID(), State: "queued", CreatedAt: now.Add(-time.Hour), Deadline: now.Add(time.Hour)}
	if _, _, err := repo.AcceptInboxRequest(ctx, origin, &db.ProjectMessage{ID: origin.MessageID, RoomID: room.RoomID, AuthorType: "user", Content: "Compare existing findings and report them", CreatedAt: origin.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	origin.State = "completed"
	if err := repo.FinishInboxRequest(ctx, origin, nil); err != nil {
		t.Fatal(err)
	}
	item := &task.Task{ID: "review-recovery-task", ProjectID: "default", SourceRoomID: room.RoomID, SourceMessageID: origin.MessageID, AssignedAgent: origin.AgentID, Title: "Compare retained findings", Instructions: "Cuan managed delegation v1.\nCompare existing findings and report them", Status: task.TaskStatusReview, Summary: "Existing findings compared", CompleteNote: "The recorded inputs differ in two named sections", CreatedAt: now, UpdatedAt: now}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	attempt := &task.TaskAttempt{ID: "review-recovery-attempt", TaskID: item.ID, RunnerID: "fixture", AgentName: origin.AgentID, Status: task.AttemptStatusSucceeded, ExitCode: new(int), CreatedAt: now}
	if len(executionStatus) > 0 {
		attempt.Status = executionStatus[0]
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	key := "task-review:" + attempt.ID
	q := db.InboxRequest{OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: room.RoomID, RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: delegationMessageID(key), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err := repo.AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Legacy review [/tasks/" + item.ID + "]: UNKNOWN_OLD_TOOL_OPERATION", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// The old provider process is terminal, including unknown historical tool use.
	s.projectStudioRepo.(db.InboxLifecycleRepository).AppendInboxStep(ctx, q.RoomID, q.RequestID, "runtime_tool_started", "Unknown old operation")
	q.State = state
	q.SafeError = "Provider process stopped; result unknown"
	if err := repo.FinishInboxRequest(ctx, q, nil); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, detail, q
}
func reviewRequests(t *testing.T, s *Server, room string) []db.InboxRequest {
	t.Helper()
	rows, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(context.Background(), room)
	if err != nil {
		t.Fatal(err)
	}
	var result []db.InboxRequest
	for _, q := range rows {
		if q.MessageID != "" {
			m, _ := s.projectStudioRepo.GetMessageByID(context.Background(), q.MessageID)
			if m != nil && m.AuthorID == "cuan_work_review" {
				result = append(result, q)
			}
		}
	}
	return result
}
func seedReadOnlyReviewEvidence(t *testing.T, s *Server, d *task.TaskDetailResponse) {
	t.Helper()
	ctx := context.Background()
	// This fixture compares retained findings; it does not implement code.
	d.ExecutionCategory = task.ExecutionCategoryReadOnly
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	// This acceptance fixture represents a finished native read-only audit,
	// not merely an old task-level summary without attempt-bound proof.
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
}

func TestScheduledShipLogReviewsSavedDraftOnce(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	store := s.taskSvc.Store()
	d.Title = "DevNull Daily Ship Log"
	d.Instructions = "Prepare the Daily Ship Log draft for dev-null.sh and request Owner approval."
	d.Summary = "Hari ini Cuan mempercepat pemeriksaan Inbox."
	d.Status = task.TaskStatusBlocked
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := store.UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	attemptID := &d.LatestAttempt.ID
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID: "ship-log-draft", TaskID: d.ID, AttemptID: attemptID, ActivityType: "agent_report",
		Author: d.AssignedAgent, NewStatus: task.TaskStatusReview, Message: d.Summary,
	}); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(reviewAssessmentRecord{
		RequestID: old.RequestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
		EvidenceDigest: inboxReviewEvidenceDigest(d),
		Assessment: inboxReviewEvaluation{
			Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "implementation",
			Finding: "No Inbox delivery receipt", Explanation: "The draft exists but the card was not observed.",
			Revision: "Deliver the card and check it in Inbox.",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID: "ship-log-old-review", TaskID: d.ID, AttemptID: attemptID, ActivityType: reviewAssessmentActivity,
		Author: "coordinator", Message: string(raw),
	}); err != nil {
		t.Fatal(err)
	}
	sched := &scheduler.ScheduledTask{ID: "ship-log", Title: d.Title, Prompt: d.Instructions, ProjectID: d.ProjectID}
	for i := 0; i < 2; i++ {
		if err := s.executeScheduledTask(ctx, sched); err != nil {
			t.Fatal(err)
		}
	}
	requests := reviewRequests(t, s, old.RoomID)
	if len(requests) != 2 {
		t.Fatalf("expected the old and one corrected review, got %d", len(requests))
	}
	for _, q := range requests {
		if q.RequestID == old.RequestID {
			continue
		}
		msg, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if err != nil || msg == nil || !strings.Contains(msg.Content, preparedShipLogApprovalReviewMarker) {
			t.Fatalf("corrected review did not identify its approval context: %v", err)
		}
		snapshot, ok := s.inboxTaskReviewPrompt(ctx, q)
		if !ok || !strings.Contains(snapshot, "prepared_inbox_approval") || !strings.Contains(snapshot, d.Summary) {
			t.Fatalf("queued review did not bind to its saved draft: %s", snapshot)
		}
		q.MessageID = old.MessageID
		if s.inboxReviewedTask(ctx, q) != nil {
			t.Fatal("a different review message must not use the corrected request identity")
		}
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || fresh.Status != task.TaskStatusBlocked || fresh.LatestAttempt.ID != *attemptID {
		t.Fatalf("the re-review must retain the worker attempt and defer acceptance to the coordinator: %v", err)
	}
}

func TestStalledReviewReconcilesCurrentSnapshotWithoutReplayingOldProvider(t *testing.T) {
	for _, state := range []string{"failed", "interrupted", "completed"} {
		t.Run(state, func(t *testing.T) {
			s, d, old := stalledReviewFixture(t, state)
			ctx := context.Background()
			seedReadOnlyReviewEvidence(t, s, d)
			var scans sync.WaitGroup
			for i := 0; i < 8; i++ {
				scans.Add(1)
				go func() { defer scans.Done(); s.queueInboxTaskReview(ctx, d) }()
			}
			scans.Wait()
			rows := reviewRequests(t, s, old.RoomID)
			if len(rows) != 2 {
				t.Fatalf("recovery duplicated: %d", len(rows))
			}
			var recovery db.InboxRequest
			for _, q := range rows {
				if q.RequestID != old.RequestID {
					recovery = q
				} else if q.State != state {
					t.Fatal("old request was replayed")
				}
			}
			snapshot, ok := s.inboxTaskReviewPrompt(ctx, recovery)
			if !ok || !strings.Contains(snapshot, d.CompleteNote) || strings.Contains(snapshot, "UNKNOWN_OLD_TOOL_OPERATION") || recovery.State != "queued" {
				t.Fatal("recovery did not use current tool-free snapshot", snapshot)
			}
			after, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if after.Status != d.Status || len(after.Attempts) != 1 {
				t.Fatal("snapshot creation started work or changed task status")
			}
			// A properly bound snapshot applies the decision, instead of merely displaying it.
			output := s.applyInboxReviewEvaluation(ctx, recovery, `{"decision":"pass","explanation":"The supplied findings cover the approved comparison.","revision":""}`)
			after, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
			if after.Status != task.TaskStatusDone || !strings.Contains(output, "supplied findings") {
				t.Fatal("recovered review was only displayed", output)
			}
		})
	}
}
func TestStalledReviewRecoveryIsBoundedAndTracksOnlyNewEvidence(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "interrupted")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	for round := 0; round < 4; round++ {
		s.queueInboxTaskReview(ctx, d)
		rows := reviewRequests(t, s, old.RoomID)
		want := min(round+2, 3)
		if len(rows) != want {
			t.Fatalf("round%d: got%d want%d", round, len(rows), want)
		}
		for _, q := range rows {
			if q.State == "queued" {
				q.State = "interrupted"
				if err := repo.FinishInboxRequest(ctx, q, nil); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	d.Status = task.TaskStatusBlocked
	s.queueInboxTaskReview(ctx, d)
	if len(reviewRequests(t, s, old.RoomID)) != 3 {
		t.Fatal("administrative change reset budget")
	}
	d.CompleteNote += "; new verified evidence"
	s.queueInboxTaskReview(ctx, d)
	if len(reviewRequests(t, s, old.RoomID)) != 4 {
		t.Fatal("genuinely new evidence not reviewed")
	}
}
func TestStalledReviewRecoveryPreservesCancellationAndNewExecution(t *testing.T) {
	for _, state := range []string{"canceled", "cancel-requested", "cancelled-launch", "queued-launch", "claimed-launch", "queued-task", "running", "done"} {
		t.Run(state, func(t *testing.T) {
			s, d, old := stalledReviewFixture(t, "interrupted")
			switch state {
			case "canceled":
				d.LatestAttempt.Status = task.AttemptStatusCanceled
			case "cancel-requested":
				d.LatestAttempt.CancelRequested = true
			case "cancelled-launch":
				d.Launch = &task.LaunchInfo{State: "cancelled"}
			case "queued-launch":
				d.Launch = &task.LaunchInfo{State: "queued"}
			case "claimed-launch":
				d.Launch = &task.LaunchInfo{State: "claimed"}
			case "queued-task":
				d.Status = task.TaskStatusQueued
			case "running":
				d.LatestAttempt.Status = task.AttemptStatusRunning
			case "done":
				d.Status = task.TaskStatusDone
			}
			s.queueInboxTaskReview(context.Background(), d)
			if len(reviewRequests(t, s, old.RoomID)) != 1 {
				t.Fatal(fmt.Sprint("terminal or active state created recovery: ", state))
			}
		})
	}
}

func TestStalledReviewRecoveryRequiresStoredOwnerApproval(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "interrupted")
	ctx := context.Background()
	requests, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(ctx, old.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var origin db.InboxRequest
	for _, q := range requests {
		if q.MessageID == d.SourceMessageID {
			origin = q
		}
	}
	if !s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) {
		t.Fatal("valid owner approval rejected")
	}
	for _, kind := range []string{"missing", "canceled", "foreign-room", "foreign-message"} {
		copy := origin
		switch kind {
		case "missing":
			copy.OwnerID = ""
		case "canceled":
			copy.State = "cancelled"
		case "foreign-room":
			copy.RoomID = "other-room"
		case "foreign-message":
			copy.MessageID = old.MessageID
		}
		if s.reviewSnapshotRecoveryAuthorized(ctx, d, copy) {
			t.Fatal("invalid approval admitted", kind)
		}
	}
}

func TestReviewChainAdvancesDownCompletedDerivedReviews(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	// Step 1: the base review predates the current policy bundle -> exactly one
	// migration review is queued for this evidence.
	s.queueInboxTaskReview(ctx, d)
	rows := reviewRequests(t, s, old.RoomID)
	if len(rows) != 2 {
		t.Fatalf("expected 2 review requests, got %d", len(rows))
	}

	// Complete the derived migration review with its verdict.
	var derived *db.InboxRequest
	for i := range rows {
		if rows[i].RequestID != old.RequestID {
			derived = &rows[i]
			break
		}
	}
	if derived == nil {
		t.Fatal("derived review not found")
	}
	if _, err := s.saveReviewAssessment(ctx, d, *derived, inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "The recorded result still needs a correction.",
		Explanation:   "Keep the approved scope; correct the named gap.",
		RemainingWork: "implementation",
		Revision:      "Correct the named gap and report observed output.",
	}); err != nil {
		t.Fatal(err)
	}
	derived.State = "completed"
	if err := repo.FinishInboxRequest(ctx, *derived, nil); err != nil {
		t.Fatal(err)
	}

	// Step 2: Calling queueInboxTaskReview without evidence change should not queue anything new
	s.queueInboxTaskReview(ctx, d)
	rows2 := reviewRequests(t, s, old.RoomID)
	if len(rows2) != 2 {
		t.Fatalf("expected still 2 review requests, got %d", len(rows2))
	}

	// Step 3: Evidence changes -> the chain loop must traverse the completed base
	// and migration reviews and queue one :evidence: review for the new digest.
	d.CompleteNote += "; updated test evidence note"
	s.queueInboxTaskReview(ctx, d)
	rows3 := reviewRequests(t, s, old.RoomID)
	if len(rows3) != 3 {
		t.Fatalf("expected 3 review requests after evidence change, got %d", len(rows3))
	}
}

func TestQueueInboxTaskReview_ChainedEvaluationV2(t *testing.T) {
	s, d, old := stalledReviewFixture(t, "completed", task.AttemptStatusSucceeded)
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	// Update old message so it has ownership policy
	oldMsg, err := s.projectStudioRepo.GetMessageByID(ctx, old.MessageID)
	if err != nil || oldMsg == nil {
		t.Fatal("failed to get old message")
	}
	// The seeded review already ran under the current policy bundle, so the
	// ladder — not a contract migration — is what this test exercises.
	oldMsg.Content = currentReviewContent(d.ID, d)
	if err := s.projectStudioRepo.UpdateMessage(ctx, oldMsg); err != nil {
		t.Fatal(err)
	}

	// First queue call: queues :evaluation:
	s.queueInboxTaskReview(ctx, d)

	reqs, err := repo.ListInboxRequests(ctx, old.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var evalReq *db.InboxRequest
	for i := range reqs {
		if reqs[i].State == "queued" {
			evalReq = &reqs[i]
			break
		}
	}
	if evalReq == nil {
		t.Fatalf("expected queued :evaluation: request, got none among %d requests", len(reqs))
	}

	// Mark the :evaluation: request as completed
	evalReq.State = "completed"
	if err := repo.FinishInboxRequest(ctx, *evalReq, nil); err != nil {
		t.Fatal(err)
	}

	// Second queue call: chain loop encounters completed :evaluation: and must advance to :evaluation-v2:
	s.queueInboxTaskReview(ctx, d)

	reqs2, err := repo.ListInboxRequests(ctx, old.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var v2Req *db.InboxRequest
	for i := range reqs2 {
		if reqs2[i].State == "queued" && reqs2[i].RequestID != evalReq.RequestID {
			v2Req = &reqs2[i]
			break
		}
	}
	if v2Req == nil {
		t.Fatalf("expected queued :evaluation-v2: request, got none among %d requests", len(reqs2))
	}
	if bound := s.inboxReviewedTask(ctx, *v2Req); bound == nil || bound.ID != d.ID {
		t.Fatalf("evaluation-v2 request failed to bind task: got %+v", bound)
	}

	// Third queue call: complete :evaluation-v2: and ensure chain loop advances to :evaluation-v3:
	v2Req.State = "completed"
	if err := repo.FinishInboxRequest(ctx, *v2Req, nil); err != nil {
		t.Fatal(err)
	}

	s.queueInboxTaskReview(ctx, d)

	reqs3, err := repo.ListInboxRequests(ctx, old.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var v3Req *db.InboxRequest
	for i := range reqs3 {
		if reqs3[i].State == "queued" && reqs3[i].RequestID != evalReq.RequestID && reqs3[i].RequestID != v2Req.RequestID {
			v3Req = &reqs3[i]
			break
		}
	}
	if v3Req == nil {
		t.Fatalf("expected queued :evaluation-v3: request, got none among %d requests", len(reqs3))
	}
	if bound := s.inboxReviewedTask(ctx, *v3Req); bound == nil || bound.ID != d.ID {
		t.Fatalf("evaluation-v3 request failed to bind task: got %+v", bound)
	}
}

func TestQueueInboxTaskReviewProviderOutageRecovery(t *testing.T) {
	s, d, origin := stalledReviewFixture(t, "failed")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	baseKey := "task-review:" + d.LatestAttempt.ID
	digest := inboxReviewEvidenceDigest(d)
	past := time.Now().UTC().Add(-20 * time.Minute)
	seedReq := func(key, state, safeErr string, ts time.Time) db.InboxRequest {
		req := db.InboxRequest{
			OwnerID:     origin.OwnerID,
			AgentID:     origin.AgentID,
			RoomID:      origin.RoomID,
			RequestID:   delegationMessageID(key),
			MessageID:   delegationMessageID(key + ":input"),
			ReplyID:     delegationMessageID(key + ":reply"),
			PayloadHash: delegationMessageID(key),
			State:       "queued",
			CreatedAt:   ts,
			Deadline:    ts.Add(10 * time.Minute),
		}
		if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
			ID:         req.MessageID,
			RoomID:     req.RoomID,
			AuthorType: "system",
			AuthorID:   "cuan_work_review",
			Content:    "Review [/tasks/" + d.ID + "]\nReview evidence digest: " + digest,
			CreatedAt:  ts,
		}); err != nil {
			t.Fatal(err)
		}
		req.State = state
		req.SafeError = safeErr
		if err := repo.FinishInboxRequest(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
		return req
	}

	reconcileKey := baseKey + ":reconcile:" + digest
	seedReq(reconcileKey, "failed", "The provider could not reply.", past)
	retryKey := reconcileKey + ":retry"
	seedReq(retryKey, "failed", "The provider could not reply.", time.Now().UTC())
	// Within the 15-minute cooldown, repeated scans must NOT re-queue or claim true.
	if s.queueInboxTaskReview(ctx, d) {
		t.Fatal("expected cooldown to suppress immediate provider recovery")
	}
	if !isReviewProviderOutageRecoverable(db.InboxRequest{State: "failed", SafeError: "The provider could not reply.", CreatedAt: past}, time.Now().UTC()) {
		t.Fatal("expected aged transient provider failure to be recoverable")
	}

	recovery1Key := retryKey + ":provider-recovery:1"
	req1 := seedReq(recovery1Key, "failed", "The provider could not reply.", past)
	if bound := s.inboxReviewedTask(ctx, req1); bound == nil || bound.ID != d.ID {
		t.Fatalf("provider-recovery:1 failed to bind task: %+v", bound)
	}
	req2Key := retryKey + ":provider-recovery:2"
	req2 := seedReq(req2Key, "failed", "The provider could not reply.", past)
	if bound := s.inboxReviewedTask(ctx, req2); bound == nil || bound.ID != d.ID {
		t.Fatalf("provider-recovery:2 failed to bind task: %+v", bound)
	}
	if s.queueInboxTaskReview(ctx, d) {
		t.Fatal("expected exhausted provider recovery chain to stop and return false")
	}
}

// A generic provider failure already ran the full account failover chain inside
// the failed request. The ladder used to advance immediately at the early steps
// (:reconcile:, then :retry:) although only the :provider-recovery: step honored
// the 15-minute cooldown, so production minted three failed requests a minute
// apart, each re-running failover against the same down providers. Every
// provider-failed ladder step must wait out the same recovery cooldown before
// the next step is minted; watchdog rescans mint it once the cooldown lapses.
func TestQueueInboxTaskReviewDefersRemintAfterFreshProviderFailure(t *testing.T) {
	s, d, origin := stalledReviewFixture(t, "failed")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	baseKey := "task-review:" + d.LatestAttempt.ID
	digest := inboxReviewEvidenceDigest(d)
	reconcileKey := baseKey + ":reconcile:" + digest
	now := time.Now().UTC()
	req := db.InboxRequest{
		OwnerID:     origin.OwnerID,
		AgentID:     origin.AgentID,
		RoomID:      origin.RoomID,
		RequestID:   delegationMessageID(reconcileKey),
		MessageID:   delegationMessageID(reconcileKey + ":input"),
		ReplyID:     delegationMessageID(reconcileKey + ":reply"),
		PayloadHash: delegationMessageID(reconcileKey),
		State:       "queued",
		CreatedAt:   now,
		Deadline:    now.Add(10 * time.Minute),
	}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
		ID:         req.MessageID,
		RoomID:     req.RoomID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    "Review [/tasks/" + d.ID + "]\nReview evidence digest: " + digest,
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	req.State = "failed"
	req.SafeError = "The provider could not reply."
	if err := repo.FinishInboxRequest(ctx, req, nil); err != nil {
		t.Fatal(err)
	}

	before := len(reviewRequests(t, s, origin.RoomID))
	if s.queueInboxTaskReview(ctx, d) {
		t.Fatal("fresh generic provider failure must not mint the next review step immediately")
	}
	if got := len(reviewRequests(t, s, origin.RoomID)); got != before {
		t.Fatalf("review request count grew %d -> %d during provider cooldown", before, got)
	}
}

func TestQueueInboxTaskReviewBreaksPolicyHeaderCycle(t *testing.T) {
	s, d, origin := stalledReviewFixture(t, "completed", task.AttemptStatusFailed)
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	d.ExecutionCategory = task.ExecutionCategoryCode
	d.CommitSHA = strings.Repeat("a", 40)
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}

	baseKey := "task-review:" + d.LatestAttempt.ID
	digest := inboxReviewEvidenceDigest(d)
	past := time.Now().UTC().Add(-time.Minute)
	seedCompleted := func(key, content string) {
		req := db.InboxRequest{
			OwnerID:     origin.OwnerID,
			AgentID:     origin.AgentID,
			RoomID:      origin.RoomID,
			RequestID:   delegationMessageID(key),
			MessageID:   delegationMessageID(key + ":input"),
			ReplyID:     delegationMessageID(key + ":reply"),
			PayloadHash: delegationMessageID(key),
			State:       "queued",
			CreatedAt:   past,
			Deadline:    past.Add(10 * time.Minute),
		}
		if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
			ID:         req.MessageID,
			RoomID:     req.RoomID,
			AuthorType: "system",
			AuthorID:   "cuan_work_review",
			Content:    content,
			CreatedAt:  past,
		}); err != nil {
			t.Fatal(err)
		}
		req.State = "completed"
		if err := repo.FinishInboxRequest(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a historical review chain where :ownership-assessment: lacks the v7
	// publication policy and :publication-assessment: lacks the ownership policy.
	// Reading each marker in turn used to alternate between those two keys across
	// all 30 steps on every delivery scan. The policy bundle migrates the chain
	// with exactly one review and then stops.
	ownershipKey := baseKey + ":ownership-assessment:" + digest
	pubKey := baseKey + ":publication-assessment:" + digest
	headerBase := "Review [/tasks/" + d.ID + "]\nReview evidence digest: " + digest + "\n" +
		strings.Join([]string{inboxReportProvenancePolicy, inboxReviewAssessmentPolicy, inboxVerificationReviewPolicy, inboxVisualReviewPolicy, inboxOperationalReviewPolicy}, "\n")
	seedCompleted(ownershipKey, headerBase+"\n"+inboxOwnershipPolicy)
	seedCompleted(pubKey, headerBase+"\n"+inboxPublicationReviewPolicy)

	if !s.queueInboxTaskReview(ctx, d) {
		t.Fatal("expected one policy-bundle migration review for the historical chain")
	}
	migrationKey := baseKey + ":policy:" + inboxReviewPolicyBundleID() + ":" + digest
	var migration *db.InboxRequest
	for _, row := range reviewRequests(t, s, origin.RoomID) {
		if row.RequestID == delegationMessageID(migrationKey) {
			copied := row
			migration = &copied
		}
	}
	if migration == nil || migration.State != "queued" {
		t.Fatalf("missing bound migration review: %+v", migration)
	}
	if bound := s.inboxReviewedTask(ctx, *migration); bound == nil || bound.ID != d.ID {
		t.Fatal("migration review lost canonical task binding")
	}
	if _, err := s.saveReviewAssessment(ctx, d, *migration, inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "The recorded result still needs a correction.",
		Explanation:   "Keep the approved scope; correct the named gap.",
		RemainingWork: "implementation",
		Revision:      "Correct the named gap and report observed output.",
	}); err != nil {
		t.Fatal(err)
	}
	migration.State = "completed"
	if err := repo.FinishInboxRequest(ctx, *migration, nil); err != nil {
		t.Fatal(err)
	}
	if s.queueInboxTaskReview(ctx, d) {
		t.Fatal("a completed policy migration must not queue another review")
	}
}

func TestBlockedBundleVerdictStopsReleaseReReview(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	now := time.Now().UTC()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	origin := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), PayloadHash: db.GenerateUUID(), State: "completed", CreatedAt: now.Add(-time.Hour), Deadline: now.Add(time.Hour)}
	if _, _, err := repo.AcceptInboxRequest(ctx, origin, &db.ProjectMessage{ID: origin.MessageID, RoomID: room.RoomID, AuthorType: "user", Content: "Split settings tabs", CreatedAt: origin.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	item := &task.Task{ID: "blocked-verdict-task", ProjectID: "default", SourceRoomID: room.RoomID, SourceMessageID: origin.MessageID, AssignedAgent: origin.AgentID, Title: "Split settings tabs", Instructions: "Cuan managed delegation v1.\nSplit settings tabs", Status: task.TaskStatusBlocked, CreatedAt: now, UpdatedAt: now}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	exitOne := 1
	attempt := &task.TaskAttempt{ID: "blocked-verdict-attempt", TaskID: item.ID, RunnerID: "runner-01", AgentName: origin.AgentID, Status: task.AttemptStatusFailed, ExitCode: &exitOne, ErrorMessage: "open task Codex profile: Codex runtime profile is not private", CreatedAt: now}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	baseKey := "task-review:" + attempt.ID
	req := db.InboxRequest{OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: room.RoomID, RequestID: delegationMessageID(baseKey), MessageID: delegationMessageID(baseKey + ":input"), ReplyID: delegationMessageID(baseKey + ":reply"), PayloadHash: delegationMessageID(baseKey), State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	msg := &db.ProjectMessage{ID: req.MessageID, RoomID: room.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", AuthorName: "Cuan", Content: "Review the result for [Task](/tasks/" + item.ID + ").\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + inboxReviewPolicyBundleMarker(), CreatedAt: now}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, msg); err != nil {
		t.Fatal(err)
	}
	rawAssessment, _ := json.Marshal(reviewAssessmentRecord{
		RequestID:        req.RequestID,
		InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(d),
		Assessment: inboxReviewEvaluation{
			Decision:         "blocked",
			Finding:          "Codex runtime profile is not private",
			Explanation:      "Execution stopped before modifying workspace.",
			RemainingWork:    "external",
			RequestedOutcome: "unfinished",
			ManagerAction:    "wait",
			ManagerReason:    "Runtime profile permission check failed.",
		},
	})
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "act-blocked-assessment",
		TaskID:       item.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawAssessment),
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.queueInboxTaskReview(ctx, d) {
		t.Fatal("expected settled blocked verdict to suppress plain review")
	}
	if s.queueInboxTaskReviewWithRelease(ctx, d, strings.Repeat("a", 40)) {
		t.Fatal("expected settled blocked verdict to suppress release A re-review")
	}
	if s.queueInboxTaskReviewWithRelease(ctx, d, strings.Repeat("b", 40)) {
		t.Fatal("expected settled blocked verdict to suppress release B re-review")
	}
	if got := len(reviewRequests(t, s, room.RoomID)); got != 1 {
		t.Fatalf("expected only the 1 original review request, got %d", got)
	}
}
