package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A review that asks for independent verification can be blocked before the
// verifier is ever scheduled (account slots full). Nothing is saved, so no
// recovery path can resume it. Live evidence: task_4ca2371d6103 stayed blocked
// for days with a succeeded implementation attempt.
func TestDeferredVerificationAdmissionIsRetriedOnlyWhenNothingWasScheduled(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := "44444444-4444-4444-8444-444444444444"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Admission room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Needs verifier", SourceRoomID: room})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatalf("mark attempt: %v", err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block task: %v", err)
	}

	// No saved assessment yet: the sweep must stay out of the way.
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	if s.needsVerificationAdmissionRetry(ctx, detail) {
		t.Fatal("without a saved verification assessment the sweep must not act")
	}
}

// The retry must be bounded by recorded receipts, not by process memory, and it
// must stop once a verifier intent exists for that exact attempt.
func TestDeferredVerificationAdmissionIsBounded(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, _ := s.authSvc.OwnerID(ctx)
	room := "55555555-5555-4555-8555-555555555555"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Bounded room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Bounded", SourceRoomID: room})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatalf("mark attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	for i := 0; i < 3; i++ {
		s.recordVerificationAdmissionDeferral(ctx, detail)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || after == nil {
		t.Fatalf("detail unavailable after receipts: %v", err)
	}
	if got := countVerificationAdmissionDeferrals(after); got != 3 {
		t.Fatalf("deferral receipts must be counted from activity, got %d", got)
	}
	// Even with a want, the bound stops a permanently exhausted pool.
	after.Status = task.TaskStatusBlocked
	if s.needsVerificationAdmissionRetry(ctx, after) {
		t.Fatal("the retry must stop after three recorded deferrals")
	}
}

// deferredAdmissionFixture prepares a blocked review that saved a
// revise/verification assessment. The source is settled only when the runner
// recorded a terminal native-verification outcome for the exact attempt.
func deferredAdmissionFixture(t *testing.T, settled bool) (*Server, *task.TaskDetailResponse, db.InboxRequest) {
	t.Helper()
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	store := s.taskSvc.Store()
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ExecutionCategory = task.ExecutionCategoryCode
	row.Status = task.TaskStatusBlocked
	row.CommitSHA = "0123456789abcdef0123456789abcdef01234567"
	row.Summary = "Implementation ready"
	row.CompleteNote = "The implementation was produced in the task workspace."
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	for _, event := range []struct{ id, kind, state string }{{"admission-report", "agent_report", task.TaskStatusBlocked}, {"admission-kind", "agent_result_kind", "implementation"}} {
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: event.id, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: event.kind, NewStatus: event.state, Message: "Implementation report", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	if settled {
		raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: task.NoSupportedProjectVerifierSummary})
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "admission-native-checks", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	assessment := inboxReviewEvaluation{Decision: "revise", Finding: "Independent verification remains.", RemainingWork: "verification", Explanation: "The source needs a separate read-only verification.", Revision: "Run the project's own checks in a separate read-only session."}
	if _, err = s.saveReviewAssessment(ctx, detail, q, assessment); err != nil {
		t.Fatal(err)
	}
	detail, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable after assessment: %v", err)
	}
	return s, detail, q
}

// A source the review path permanently refuses (no settled native verification)
// must not burn the three-deferral bound. Production recorded three
// verification_admission_deferred receipts in 60s and then exhausted the
// assessment for a source that could never be admitted.
func TestDeferredVerificationAdmissionDoesNotConsumeBoundForRefusedSource(t *testing.T) {
	s, d, _ := deferredAdmissionFixture(t, false)
	ctx := context.Background()
	// Production recorded receipts under older retry contracts: three with no
	// policy (the source was permanently refused) and then three under
	// settled-source-v2 (the sweep recorded before delegating to a queue that
	// never scheduled anything). Neither set proves a refused schedule, so
	// neither may keep the source blocked after the contract changes.
	seed := []string{"", "settled-source-v2", "settled-source-v2"}
	for i, policy := range seed {
		legacy, _ := json.Marshal(map[string]any{"source_attempt_id": d.LatestAttempt.ID, "source_commit": d.CommitSHA, "policy": policy, "recorded_at": time.Now().UTC()})
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: taskActivityID(verificationAdmissionDeferred, d.ID, d.LatestAttempt.ID, "legacy"+string(rune('a'+i))), TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: verificationAdmissionDeferred, Author: "coordinator", NewStatus: "deferred", Message: string(legacy), CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	if got := countVerificationAdmissionDeferrals(d); got != 0 {
		t.Fatalf("legacy receipts counted %d against the new contract", got)
	}
	if !s.needsVerificationAdmissionRetry(ctx, d) {
		t.Fatal("legacy receipts exhausted the new retry bound")
	}
	if s.verificationAdmissionPossible(ctx, d, mustAdmissionRequests(t, s, d.SourceRoomID)) {
		t.Fatal("unsettled source was treated as admissible")
	}
	for i := 0; i < 4; i++ {
		s.sweepDeferredVerificationAdmissions(ctx)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || after == nil {
		t.Fatalf("detail unavailable after sweeps: %v", err)
	}
	if got := countVerificationAdmissionDeferrals(after); got != 0 {
		t.Fatalf("permanently refused source consumed %d deferral receipts", got)
	}
	if after.Status != task.TaskStatusBlocked {
		t.Fatalf("sweep changed the honest status: %s", after.Status)
	}
}

// The sweep exists to schedule the verifier the review path already admitted.
// Recording a receipt and handing the task back to the generic review queue is
// not enough: production showed three receipts in 30s intervals and no launch,
// because the queue path ended at saved_evidence without ever calling the
// verification handoff. The retry must schedule the admitted verifier directly.
func TestDeferredVerificationAdmissionSchedulesVerifierOnRetry(t *testing.T) {
	s, d, _ := deferredAdmissionFixture(t, true)
	ctx := context.Background()
	if !s.verificationAdmissionPossible(ctx, d, mustAdmissionRequests(t, s, d.SourceRoomID)) {
		t.Fatal("settled source without a verifier was not admissible")
	}
	s.sweepDeferredVerificationAdmissions(ctx)
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || after == nil {
		t.Fatalf("detail unavailable after sweep: %v", err)
	}
	intent, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &after.Task, after.LatestAttempt.ID)
	if err != nil {
		t.Fatalf("verification intent unreadable: %v", err)
	}
	if intent == nil {
		t.Fatalf("the retry recorded %d deferrals but scheduled no verifier; task stays blocked", countVerificationAdmissionDeferrals(after))
	}
	if got := countVerificationAdmissionDeferrals(after); got != 0 {
		t.Fatalf("a scheduled verifier still recorded %d deferral receipts", got)
	}
}

// ownerLaunchedDeferredAdmissionFixture prepares the scheduled-routine shape:
// a blocked, succeeded, settled implementation with a saved
// revise/verification assessment, but no SourceMessageID and no managed
// delegation envelope. Its only authorization lineage is the recorded launch
// (provenanceOwner == "" means no launch was ever recorded).
func ownerLaunchedDeferredAdmissionFixture(t *testing.T, provenanceOwner string) (*Server, *task.TaskDetailResponse, db.InboxRequest, string) {
	t.Helper()
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	store := s.taskSvc.Store()
	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.SourceMessageID = ""
	row.Instructions = "Run the routine maintenance checks."
	row.ExecutionCategory = task.ExecutionCategoryCode
	row.Status = task.TaskStatusBlocked
	row.CommitSHA = "0123456789abcdef0123456789abcdef01234567"
	row.Summary = "Implementation ready"
	row.CompleteNote = "The implementation was produced in the task workspace."
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	for _, event := range []struct{ id, kind, state string }{{"owner-launched-report", "agent_report", task.TaskStatusBlocked}, {"owner-launched-kind", "agent_result_kind", "implementation"}} {
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: event.id, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: event.kind, NewStatus: event.state, Message: "Implementation report", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: task.NoSupportedProjectVerifierSummary})
	if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "owner-launched-native-checks", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: stamp}); err != nil {
		t.Fatal(err)
	}
	sourceRequestID := ""
	if provenanceOwner != "" {
		sourceRequestID = db.GenerateUUID()
		if _, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: row.ID, ProjectID: row.ProjectID, RequestID: db.GenerateUUID(), SourceRequestID: sourceRequestID, OwnerID: provenanceOwner, RoomID: row.SourceRoomID, AgentID: row.AssignedAgent, InstructionsHash: task.LaunchInstructionsHash(row.Instructions), CreatedAt: stamp, AvailableAt: stamp, ExpiresAt: stamp.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	assessment := inboxReviewEvaluation{Decision: "revise", Finding: "Independent verification remains.", RemainingWork: "verification", Explanation: "The source needs a separate read-only verification.", Revision: "Run the project's own checks in a separate read-only session."}
	if _, err = s.saveReviewAssessment(ctx, detail, q, assessment); err != nil {
		t.Fatal(err)
	}
	detail, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable after assessment: %v", err)
	}
	return s, detail, q, sourceRequestID
}

// A scheduled routine has no originating Inbox message, so verification
// admission must resolve its authorization from the recorded launch — the
// same lineage interruption recovery already trusts — bound to the reviewing
// request's owner. A foreign launch or a missing launch stays refused and
// must not consume the bounded deferral receipts.
func TestOwnerLaunchedDeferredVerificationAdmissionUsesRecordedLaunch(t *testing.T) {
	for _, scenario := range []string{"matching", "foreign", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			provenanceOwner := qOwnerForScenario(scenario)
			s, d, q, sourceRequestID := ownerLaunchedDeferredAdmissionFixture(t, provenanceOwner)
			ctx := context.Background()

			// The just-saved provenance launch is still queued in this
			// fixture; production's attempt launch is stopped by now. Clear
			// the presentation field so the snapshot gate judges lineage,
			// not fixture launch state.
			snapshotDetail := *d
			snapshotDetail.Launch = nil
			snapshotOrigin := db.InboxRequest{OwnerID: q.OwnerID, RoomID: d.SourceRoomID}
			if got := s.reviewSnapshotRecoveryAuthorized(ctx, &snapshotDetail, snapshotOrigin); got != (scenario == "matching") {
				t.Fatalf("snapshot authorization = %v, want %v for %s", got, scenario == "matching", scenario)
			}
			if got := s.verificationAdmissionPossible(ctx, d, mustAdmissionRequests(t, s, d.SourceRoomID)); got != (scenario == "matching") {
				t.Fatalf("admission possible = %v, want %v for %s", got, scenario == "matching", scenario)
			}

			s.sweepDeferredVerificationAdmissions(ctx)
			after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil || after == nil || after.LatestAttempt == nil {
				t.Fatalf("detail unavailable after sweep: %v", err)
			}
			intent, intentErr := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &after.Task, after.LatestAttempt.ID)
			if intentErr != nil {
				t.Fatalf("verification intent unreadable: %v", intentErr)
			}
			if scenario == "matching" {
				if intent == nil {
					t.Fatalf("owner-launched routine scheduled no verifier; deferrals=%d", countVerificationAdmissionDeferrals(after))
				}
				if intent.SourceRequestID != sourceRequestID || intent.OwnerID != q.OwnerID || intent.AssessmentRequestID != q.RequestID {
					t.Fatalf("verifier bound to wrong lineage: %+v", intent)
				}
				if got := countVerificationAdmissionDeferrals(after); got != 0 {
					t.Fatalf("scheduled verifier still recorded %d deferral receipts", got)
				}
				return
			}
			if intent != nil {
				t.Fatalf("%s lineage scheduled a verifier: %+v", scenario, intent)
			}
			if got := countVerificationAdmissionDeferrals(after); got != 0 {
				t.Fatalf("permanently refused %s lineage consumed %d deferral receipts", scenario, got)
			}
			if after.Status != task.TaskStatusBlocked {
				t.Fatalf("sweep changed the honest status: %s", after.Status)
			}
		})
	}
}

func qOwnerForScenario(scenario string) string {
	switch scenario {
	case "matching":
		return "owner"
	case "foreign":
		return "owner_admin"
	default:
		return ""
	}
}

func mustAdmissionRequests(t *testing.T, s *Server, roomID string) []db.InboxRequest {
	t.Helper()
	requests, err := s.projectStudioRepo.(db.InboxRequestRepository).ListInboxRequests(context.Background(), roomID)
	if err != nil {
		t.Fatal(err)
	}
	return requests
}
