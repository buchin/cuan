package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/db"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestVerificationFollowupQueuesOnceWithoutResettingCorrectionBudget(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	verificationFollowupQueueContract(t, s, d, q)
}
func TestVerificationFollowupPostgres(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) {
		s, q, d := phaseLineageSetup(t, database)
		verificationFollowupQueueContract(t, s, d, q)
	})
}

func TestVerificationFollowupDoesNotReuseAnotherSourceAtSameCommit(t *testing.T) {
	for _, sqlStore := range []bool{false, true} {
		t.Run(fmt.Sprint("postgres=", sqlStore), func(t *testing.T) {
			run := func(s *Server, d *task.TaskDetailResponse, q db.InboxRequest) {
				ctx := context.Background()
				commit := strings.Repeat("a", 40)
				prior, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: d.ID, ProjectID: d.ProjectID, RequestID: task.VerificationRequestID(d.ID, commit), OwnerID: q.OwnerID, RoomID: q.RoomID, SourceRequestID: q.RequestID, AgentID: q.AgentID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), Revision: "Preserve this previous source verification admission", CreatedAt: time.Now(), AvailableAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
				if err != nil {
					t.Fatal(err)
				}
				_ = s.taskSvc.Store().DeleteTask(ctx, "phase-blocker")
				row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
				if err != nil {
					t.Fatal(err)
				}
				row.Status = task.TaskStatusReview
				if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
					t.Fatal(err)
				}
				claimed, err := s.taskSvc.ClaimLaunch(ctx, time.Now(), "old-source-review", prior.ID)
				if err != nil || claimed == nil {
					t.Fatal("old verification fixture was not claimed", err)
				}
				if err := s.taskSvc.FinishLaunch(ctx, prior.ID, "old-source-review", "stopped", time.Now(), "Previous source review completed"); err != nil {
					t.Fatal(err)
				}
				prior, err = s.taskSvc.GetLaunch(ctx, prior.ID)
				if err != nil {
					t.Fatal(err)
				}
				verificationFollowupQueueContract(t, s, d, q)
				after, err := s.taskSvc.GetLaunch(ctx, prior.ID)
				if err != nil || after.Revision != prior.Revision || after.State != prior.State {
					t.Fatal("new source rewrote the old verification admission", after, err)
				}
			}
			if sqlStore {
				withPhasePostgres(t, func(database *sql.DB) {
					s, q, d := phaseLineageSetup(t, database)
					run(s, d, q)
				})
			} else {
				s, d, q := stalledReviewFixture(t, "completed")
				run(s, d, q)
			}
		})
	}
}

func TestApprovedContinuationAfterSuccessfulVerifierUsesProjectRunner(t *testing.T) {
	s, d, review := stalledReviewFixture(t, "completed")
	seedCodeVerificationProject(t, s)
	ctx := context.Background()
	store := s.taskSvc.Store()
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ExecutionCategory = task.ExecutionCategoryCode
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	assessment := inboxReviewEvaluation{
		Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification",
		Finding:       "Uji lokal lulus, tetapi alur pada VPS uji belum diverifikasi.",
		Explanation:   "Penerimaan paket pada alur uji normal belum terbukti.",
		Revision:      "Gunakan lingkungan uji yang sudah disetujui untuk menjalankan alur deployment normal dan buktikan paket utuh dapat diterima.",
		ManagerAction: "replan", ManagerReason: "Pemeriksaan read-only sebelumnya tidak menjalankan alur uji normal.",
	}
	sourceAttemptID := d.LatestAttempt.ID
	verificationFollowupQueueContract(t, s, d, review, strings.Repeat("a", 40))
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, sourceAttemptID)))
	if err != nil || job == nil {
		t.Fatal("saved read-only verifier missing", err)
	}
	if err = store.DeleteTask(ctx, "busy"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "approved-continuation-verifier", job.ID); err != nil {
		t.Fatal(err)
	}
	verifier, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: job.RequestID, OwnerAuthorized: true})
	if err != nil {
		fresh, _ := s.taskSvc.GetLaunch(ctx, job.ID)
		current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
		t.Fatalf("create verifier attempt: %v; launch=%+v task_status=%s assigned=%s", err, fresh, current.Status, current.AssignedAgent)
	}
	service := runner.NewService(runner.NewMemoryStore(store), store, nil)
	service.SetEventBus(runner.NewEventBus())
	claim, err := service.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute)
	if err != nil || !claim.Claimed {
		t.Fatal("read-only verifier did not claim", err)
	}
	if _, err = service.Complete(ctx, verifier.ID, runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusSucceeded, VerifiedSourceCommit: d.CommitSHA, AgentReportRequired: true, AgentReportConfirmed: true, RepositoryVerification: &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("b", 64)}}); err != nil {
		t.Fatal(err)
	}
	if err = store.(task.LaunchStore).FinishLaunch(ctx, job.ID, "approved-continuation-verifier", "stopped", time.Now(), "Verifier complete"); err != nil {
		t.Fatal(err)
	}
	if err = store.CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.saveReviewAssessment(ctx, d, review, assessment); err != nil {
		t.Fatal(err)
	}
	approval := db.InboxRequest{OwnerID: review.OwnerID, AgentID: review.AgentID, RoomID: review.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), PayloadHash: db.GenerateUUID(), State: "queued", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Hour)}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err = repo.AcceptInboxRequest(ctx, approval, &db.ProjectMessage{ID: approval.MessageID, RoomID: approval.RoomID, AuthorType: "user", AuthorID: approval.OwnerID, Content: "Approved: Lanjutkan pemeriksaan", CreatedAt: approval.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	approval.State = "completed"
	if err = repo.FinishInboxRequest(ctx, approval, nil); err != nil {
		t.Fatal(err)
	}
	unauthorized := approval
	unauthorized.OwnerID = "another-owner"
	if _, started := s.startApprovedVerifiedContinuation(ctx, unauthorized, review, d, assessment); started {
		t.Fatal("foreign approval authorized a writable continuation")
	}
	waitAssessment := assessment
	waitAssessment.ManagerAction = "wait"
	if _, started := s.startApprovedVerifiedContinuation(ctx, approval, review, d, waitAssessment); started {
		t.Fatal("a wait verdict authorized execution")
	}
	failedVerifier := *d
	failedAttempt := *d.LatestAttempt
	failedAttempt.Status = task.AttemptStatusFailed
	failedVerifier.LatestAttempt = &failedAttempt
	if _, started := s.startApprovedVerifiedContinuation(ctx, approval, review, &failedVerifier, assessment); started {
		t.Fatal("a failed verifier authorized writable continuation")
	}
	message := s.resumeApprovedVerification(ctx, approval, d, review.RequestID, assessment)
	if !strings.Contains(message, "Gue lanjutkan tugas yang sama lewat runner proyek") || strings.Contains(message, "verifier recovery is not authorized") {
		t.Fatalf("approved continuation was refused or misreported: %s", message)
	}
	continuedID := delegationMessageID("owner-approved-verifier-continuation:" + d.ID + ":" + approval.RequestID)
	continued, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, continuedID))
	if err != nil || continued == nil || continued.State != "queued" {
		t.Fatal("owner-approved continuation did not enter the project lane", err)
	}
	var originalRequestID string
	requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range requests {
		if request.OwnerID == review.OwnerID && request.MessageID == d.SourceMessageID {
			originalRequestID = request.RequestID
			break
		}
	}
	if originalRequestID == "" || continued.SourceRequestID != originalRequestID || isTypedSystemLaunchRevision(continued.Revision) || !strings.Contains(continued.Revision, "Owner-approved continuation of the original task") {
		t.Fatal("continuation lost original task authority or retained verifier-only scope", continued)
	}
	if got, err := task.VerificationIntentForLaunch(&d.Task, continued); err != nil || got != nil {
		t.Fatal("writable continuation was misrepresented as a verifier", err)
	}
}

func verificationFollowupQueueContract(t *testing.T, s *Server, d *task.TaskDetailResponse, q db.InboxRequest, commits ...string) {
	t.Helper()
	// The in-memory fixture's default project has no repository, which the
	// production gate treats as "no source to review" (fc7b9cce). This
	// contract exercises verifier scheduling for a retained exact commit, so
	// seed the repo-backed project it assumes. Postgres setups carry their
	// own project and are left untouched.
	if d.ProjectID == "default" {
		seedCodeVerificationProject(t, s)
	}
	ctx := context.Background()
	store := s.taskSvc.Store()
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now()
	for _, event := range []struct{ id, kind, state string }{{"final", "agent_report", "review"}, {"kind", "agent_result_kind", "implementation"}} {
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: event.id, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: event.kind, NewStatus: event.state, Message: "Actual implementation report", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	row.Status = task.TaskStatusReview
	row.Summary = "Implementation ready"
	row.CompleteNote = "Actual checks passed; screenshot evidence pending"
	row.CommitSHA = strings.Repeat("a", 40)
	if len(commits) > 0 {
		row.CommitSHA = commits[0]
	}
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old-one", "old-two"} {
		if err = store.CreateAttempt(ctx, &task.TaskAttempt{ID: id, TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: "Project verification: test.sh --fast (exit 0)"})
	if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "source-checks", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err = store.CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	assessment := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", Finding: "Screenshot aplikasi belum tersedia.", RemainingWork: "verification", Explanation: "Evidence missing.", Revision: "Capture actual application at390px and desktop and inspect."}
	if _, err = s.saveReviewAssessment(ctx, d, q, assessment); err != nil {
		t.Fatal(err)
	}
	// A storage outage must retain the saved assessment and reuse the same intent.
	failing := reviewLaunchFailureStore{Store: store, LaunchStore: store.(task.LaunchStore), failure: errors.New("temporary launch outage")}
	s.taskSvc = task.NewService(failing, s.projectSvc)
	if outcome, ok := s.startVerificationFollowup(ctx, q, d, assessment); ok || strings.Contains(outcome, "verifikasi tambahan") {
		t.Fatal("promised unsaved verification")
	}
	s.taskSvc = task.NewService(store, s.projectSvc)
	for i := 0; i < 3; i++ {
		outcome, ok := s.startVerificationFollowup(ctx, q, d, assessment)
		if !ok || !strings.Contains(outcome, "verifikasi tambahan") {
			t.Fatalf("not queued %v %s", ok, outcome)
		}
	}
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil || job == nil || job.State != "queued" {
		t.Fatalf("missing durable intent %+v %v", job, err)
	}
	proof, err := task.VerificationIntentForLaunch(&d.Task, job)
	if err != nil || proof == nil || proof.SourceAttemptID != d.LatestAttempt.ID {
		t.Fatal("invalid source proof", err)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || len(after.Attempts) != 3 {
		t.Fatal("created attempt behind busy project", err)
	}
	if taskRevisionAttemptCount(s.reviewBudgetDetail(ctx, after)) < 3 {
		t.Fatal("reset correction budget")
	}
	for _, kind := range []string{"implementation", "external"} {
		rejected := assessment
		rejected.RemainingWork = kind
		if _, ok := s.startVerificationFollowup(ctx, q, d, rejected); ok {
			t.Fatal("accepted nonverification work")
		}
	}
	canceled := *d
	canceled.Status = "cancelled"
	if _, ok := s.startVerificationFollowup(ctx, q, &canceled, assessment); ok {
		t.Fatal("revived retired task")
	}
}

func TestVerificationReviewRequiresBackendSourceReceipt(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	verificationReviewReceiptContract(t, s, d, q)
}
func TestVisualAcceptanceAuditPostgres(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) {
		s, q, d := phaseLineageSetup(t, database)
		verificationReviewReceiptContract(t, s, d, q)
	})
}
func verificationReviewReceiptContract(t *testing.T, s *Server, d *task.TaskDetailResponse, q db.InboxRequest) {
	t.Helper()
	verificationFollowupQueueContract(t, s, d, q)
	ctx := context.Background()
	store := s.taskSvc.Store()
	_ = store.DeleteTask(ctx, "phase-blocker")
	if err := store.DeleteTask(ctx, "busy"); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.(task.LaunchStore).ClaimLaunch(ctx, time.Now(), "verifier-launch", job.ID); err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, d.ID, "owner", task.CreateAttemptRequest{RunnerID: "verifier", AgentName: d.AssignedAgent, RequestID: job.RequestID, OwnerAuthorized: true})
	if err != nil {
		t.Fatal(err)
	}
	service := runner.NewService(runner.NewMemoryStore(store), store, nil)
	service.SetEventBus(runner.NewEventBus())
	claim, err := service.Claim(ctx, runner.ClaimTaskRequest{RunnerID: "verifier"}, time.Minute)
	if err != nil || !claim.Claimed {
		t.Fatal("claim failed", err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.verificationReviewContext(ctx, d) != nil {
		t.Fatal("running verifier supplied source acceptance context")
	}
	_, err = service.Complete(ctx, att.ID, runner.CompleteAttemptRequest{RunnerID: "verifier", Status: task.AttemptStatusSucceeded, VerifiedSourceCommit: d.CommitSHA, AgentReportRequired: true, AgentReportConfirmed: true, RepositoryVerification: &runner.RepositoryVerification{Baseline: strings.Repeat("b", 64), Final: strings.Repeat("b", 64)}})
	if err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	evidence := s.verificationReviewContext(ctx, d)
	if evidence == nil || evidence["source_attempt_id"] == att.ID || evidence["source_commit"] != d.CommitSHA || evidence["repository_unchanged"] != true {
		t.Fatal("missing source context", evidence)
	}
	d.ExecutionCategory = task.ExecutionCategoryCode
	if decision := s.requireIndependentCodeReview(ctx, d, inboxReviewEvaluation{Decision: "pass"}); decision.Decision != "pass" {
		t.Fatal("valid independent execution remained blocked", decision)
	}
	changed := *d
	changed.CommitSHA = strings.Repeat("c", 40)
	if decision := s.requireIndependentCodeReview(ctx, &changed, inboxReviewEvaluation{Decision: "pass"}); decision.Decision != "revise" {
		t.Fatal("old verifier accepted a changed source commit", decision)
	}
	if task.AttemptVerificationEvidence(d).Current == evidence["source_project_checks"] {
		t.Fatal("historical source tests attributed to verifier")
	}
	// Model reports once accepted without reading delivered images must return
	// to review automatically, preserving source, artifacts and execution count.
	publishReviewFixtureImage(t, s, d)
	q.RequestID = db.GenerateUUID()
	if _, err = s.saveReviewAssessment(ctx, d, q, inboxReviewEvaluation{Decision: "pass", Explanation: "Old text-only acceptance", RemainingWork: "none"}); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = task.TaskStatusDone
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	candidates, err := store.(task.VerificationAcceptanceAuditStore).UninspectedVerificationTaskIDs(ctx)
	if err != nil || len(candidates) != 1 {
		t.Fatal("missing exact accepted verifier candidate", candidates, err)
	}
	s.reconcileVisualAcceptances(ctx)
	s.reconcileVisualAcceptances(ctx)
	audited, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || audited.Status != task.TaskStatusReview || audited.CommitSHA != d.CommitSHA || len(audited.Attempts) != 4 {
		t.Fatal("audit altered execution or accepted unchecked images", err)
	}
	candidates, err = store.(task.VerificationAcceptanceAuditStore).UninspectedVerificationTaskIDs(ctx)
	if err != nil || len(candidates) != 0 {
		t.Fatal("completed audit scanned repeatedly", candidates, err)
	}
	for _, a := range d.Activities {
		if a.ActivityType == "verification_source_verified" {
			a.Author = "agent"
		}
	}
	if s.verificationReviewContext(ctx, d) != nil {
		t.Fatal("agent could supply backend source receipt")
	}
	if decision := s.requireIndependentCodeReview(ctx, d, inboxReviewEvaluation{Decision: "pass"}); decision.Decision != "revise" {
		t.Fatal("agent-authored receipt bypassed independent gate", decision)
	}
}

func TestQueueInboxTaskReviewPreservesSourceRoomOverCrossRoomLaunch(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	crossRoomID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: crossRoomID, ProjectID: d.ProjectID, Title: "Follow-up chat", Topic: "general", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	savedLaunch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           d.ID,
		ProjectID:        d.ProjectID,
		RequestID:        "cross-room-launch",
		OwnerID:          q.OwnerID,
		RoomID:           crossRoomID,
		SourceRequestID:  q.RequestID,
		AgentID:          q.AgentID,
		InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimedLaunch, err := s.taskSvc.ClaimLaunch(ctx, now, "lease-tok", savedLaunch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, claimedLaunch.ID, claimedLaunch.LeaseToken, "stopped", now, ""); err != nil {
		t.Fatal(err)
	}
	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = task.TaskStatusReview
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	exitZero := 0
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "attempt-cross-room-2",
		TaskID:        d.ID,
		AttemptNumber: 2,
		RunnerID:      "fixture",
		AgentName:     q.AgentID,
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      &exitZero,
		CreatedAt:     now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.queueInboxTaskReview(context.WithValue(ctx, inboxDeliveryDiagnosticKey{}, true), fresh)

	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	crossReqs, err := repo.ListInboxRequests(ctx, crossRoomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(crossReqs) != 0 {
		t.Fatalf("expected no review queued in cross room %s, got %+v", crossRoomID, crossReqs)
	}
	sourceReqs, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		t.Fatal(err)
	}
	foundReview := false
	for _, req := range sourceReqs {
		if strings.HasPrefix(req.RequestID, "") && req.RequestID != q.RequestID {
			if msg, err := s.projectStudioRepo.GetMessageByID(ctx, req.MessageID); err == nil && msg != nil && msg.AuthorID == "cuan_work_review" {
				foundReview = true
				break
			}
		}
	}
	if !foundReview {
		t.Fatalf("expected cuan_work_review queued in source room %s, got %+v", d.SourceRoomID, sourceReqs)
	}
}

func TestVerificationFollowupExcludesOptionalUnsetDSNSkipsFromGaps(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	if d.ProjectID == "default" {
		seedCodeVerificationProject(t, s)
	}
	ctx := context.Background()
	store := s.taskSvc.Store()
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now()
	for _, event := range []struct{ id, kind, state string }{{"final-dsn", "agent_report", "review"}, {"kind-dsn", "agent_result_kind", "implementation"}} {
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: event.id, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: event.kind, NewStatus: event.state, Message: "Actual implementation report", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	row.Status = task.TaskStatusReview
	row.Summary = "Implementation ready"
	row.CompleteNote = "Actual checks passed"
	row.CommitSHA = strings.Repeat("d", 40)
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: "Project verification: test.sh --fast (exit 0)"})
	if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "source-checks-dsn", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	assessment := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", Finding: "Independent verification remains.", RemainingWork: "verification", Explanation: "The source needs a separate read-only verification.", Revision: "Check changed logic."}
	saved, err := s.saveReviewAssessment(ctx, d, q, assessment)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, ok := s.startVerificationFollowup(ctx, q, d, saved); !ok {
		t.Fatalf("rejected verification followup: %s", outcome)
	}
	job, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil || job == nil {
		t.Fatalf("missing verification launch: %+v %v", job, err)
	}
	if !strings.Contains(job.Revision, "CUAN_LIFECYCLE_SQL_DSN") {
		t.Fatalf("expected verification prompt to exempt optional unset DSN skips, got revision=%q", job.Revision)
	}
}
