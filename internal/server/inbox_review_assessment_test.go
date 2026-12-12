package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestReviewAssessmentPreservesRejectedGapAtCorrectionLimit(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	for _, id := range []string{"earlier-one", "earlier-two"} {
		if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: id, TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	raw := `{"decision":"revise","finding":"Bukti screenshot aplikasi nyata belum tersedia.","explanation":"Saya akan melanjutkan pekerjaan secara otomatis.","revision":"Render the changed application at390px and desktop; inspect screenshots and report actual findings rather than an HTML mockup."}`
	out := s.applyInboxReviewEvaluation(ctx, q, raw)
	if !strings.Contains(out, "Bukti screenshot aplikasi nyata belum tersedia.") || strings.Contains(out, "Batas perbaikan otomatis") || strings.Contains(out, "akan melanjutkan") {
		t.Fatal("limit lost concrete gap or promised execution", out)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	assessment, ok := reviewAssessment(after, q.RequestID)
	if !ok || !strings.Contains(assessment.Revision, "rather than an HTML mockup") || assessment.Decision != "revise" {
		t.Fatal("rejected assessment discarded", assessment)
	}
	if checkpoint := taskRecoveryContext(after); !strings.Contains(checkpoint, "Remaining review gap") || !strings.Contains(checkpoint, "rather than an HTML mockup") {
		t.Fatal("next execution lost the saved review gap")
	}
	if len(after.Attempts) != 3 || after.Status != task.TaskStatusBlocked {
		t.Fatal("receipt reset correction budget or accepted work")
	}
	if _, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID)); err == nil {
		t.Fatal("exhausted budget created execution")
	}
	// A retry of this exact review uses its durable assessment, not a new outcome.
	s.applyInboxReviewEvaluation(ctx, q, `{"decision":"pass","finding":"Everything passed.","explanation":"Accepted","revision":""}`)
	repeated, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	count := 0
	for _, a := range repeated.Activities {
		if a.ActivityType == reviewAssessmentActivity {
			count++
		}
	}
	if count != 1 || repeated.Status != task.TaskStatusBlocked {
		t.Fatal("retry changed assessment or duplicated receipt")
	}
	repeated.TestSummary = "Different current verification"
	if _, ok := reviewAssessment(repeated, q.RequestID); ok {
		t.Fatal("old assessment survived changed evidence")
	}
}

// Two review requests can be in flight for the same attempt at once (the
// finishing ladder step and a watchdog reconcile). Production showed both
// saving a revise verdict for identical evidence 22s apart; each save then
// re-applied its effects, flapping the task review->queued->review and
// emitting the revision comment twice. Settlement dedupes minting, but saves
// deduped only per RequestID, so a second request with a snapshot predating
// the first save stored and applied the same verdict again. An identical
// verdict (same attempt, same evidence digest, same verdict fields) from a
// different request must be reported as a duplicate instead of stored, while
// a genuinely different verdict on the same evidence is still stored.
func TestSaveReviewAssessmentDedupesIdenticalVerdictAcrossRequests(t *testing.T) {
	s, d, origin := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	assessment := inboxReviewEvaluation{
		Decision:         "revise",
		RequestedOutcome: "unfinished",
		RemainingWork:    "verification",
		Finding:          publicationGapIncomplete,
		Explanation:      publicationGapIncomplete,
		Revision:         "Gap: the original project's required production publication is not verified for this exact result commit.",
	}

	// Snapshot taken before any save, as a concurrently finishing second
	// review would hold.
	stale := *d
	stale.Activities = append([]*task.TaskActivity(nil), d.Activities...)

	q1 := origin
	if _, duplicate, err := s.saveReviewAssessmentDeduped(ctx, d, q1, assessment); err != nil || duplicate {
		t.Fatalf("first save: duplicate=%v err=%v", duplicate, err)
	}

	q2 := origin
	q2.RequestID = db.GenerateUUID()
	saved2, duplicate, err := s.saveReviewAssessmentDeduped(ctx, &stale, q2, assessment)
	if err != nil || !duplicate {
		t.Fatalf("identical verdict from second request must dedupe: duplicate=%v saved=%+v err=%v", duplicate, saved2, err)
	}
	if saved2.Decision != assessment.Decision || saved2.Explanation != assessment.Explanation {
		t.Fatalf("duplicate save must return the stored verdict, got %+v", saved2)
	}

	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	countAssessments := func(detail *task.TaskDetailResponse) int {
		n := 0
		for _, a := range detail.Activities {
			if a.ActivityType == reviewAssessmentActivity {
				n++
			}
		}
		return n
	}
	if got := countAssessments(fresh); got != 1 {
		t.Fatalf("stored assessments = %d, want 1", got)
	}

	// A different verdict on the same evidence is real new information and
	// must still be stored.
	other := assessment
	other.Decision, other.RequestedOutcome, other.RemainingWork = "pass", "completed", "none"
	other.Finding, other.Explanation, other.Revision = "accepted", "accepted", ""
	q3 := origin
	q3.RequestID = db.GenerateUUID()
	if _, duplicate, err := s.saveReviewAssessmentDeduped(ctx, fresh, q3, other); err != nil || duplicate {
		t.Fatalf("different verdict must be stored: duplicate=%v err=%v", duplicate, err)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := countAssessments(after); got != 2 {
		t.Fatalf("stored assessments after different verdict = %d, want 2", got)
	}
}

type assessmentFailureStore struct{ task.Store }

func (s assessmentFailureStore) CreateActivity(ctx context.Context, a *task.TaskActivity) error {
	if a.ActivityType == reviewAssessmentActivity {
		return errors.New("temporary assessment storage failure")
	}
	return s.Store.CreateActivity(ctx, a)
}
func TestReviewAssessmentStorageFailureDefersWithoutChangingTask(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	base := s.taskSvc.Store()
	s.taskSvc = task.NewService(assessmentFailureStore{Store: base}, s.projectSvc)
	retry := false
	ctx := context.WithValue(context.Background(), inboxHandoffPersistenceKey{}, &retry)
	out := s.applyInboxReviewEvaluation(ctx, q, `{"decision":"revise","finding":"Evidence is missing.","explanation":"I will continue automatically.","revision":"Inspect original evidence."}`)
	if !retry || strings.Contains(out, "I will continue") || !strings.Contains(out, "belum tersimpan") {
		t.Fatal("failed persistence produced final progress promise", out)
	}
	after, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if after.Status != d.Status || len(after.Attempts) != 1 {
		t.Fatal("unsaved assessment changed task")
	}
	if _, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID)); err == nil {
		t.Fatal("unsaved assessment launched execution")
	}
	s.taskSvc = task.NewService(base, s.projectSvc)
}

func TestLegacyAssessmentRecoveryIsBoundedAndNeverExecutesWork(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	// This latest successful attempt has its own report; only the assessment was lost.
	id := d.LatestAttempt.ID
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "current-final", TaskID: d.ID, AttemptID: &id, ActivityType: "agent_report", NewStatus: task.TaskStatusDone, Message: "Actual report", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	// Make the old review current under the pre-assessment policy.
	repo := s.projectStudioRepo
	key := "task-review:" + id
	old, _ := repo.GetMessageByID(ctx, delegationMessageID(key+":input"))
	old.Content += "\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + inboxReportProvenancePolicy
	if err := repo.UpdateMessage(ctx, old); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.queueInboxTaskReview(ctx, d)
	}
	reviews := reviewRequests(t, s, d.SourceRoomID)
	expected := delegationMessageID(key + ":policy:" + inboxReviewPolicyBundleID() + ":" + inboxReviewEvidenceDigest(d))
	count := 0
	for _, q := range reviews {
		if q.RequestID == expected {
			count++
			if q.State != "queued" {
				t.Fatal("assessment executed original provider")
			}
			if s.inboxReviewedTask(ctx, q) == nil {
				t.Fatal("assessment review not bound to exact task")
			}
		}
	}
	if count != 1 {
		t.Fatal("policy-contract refresh not queued exactly once", count)
	}
	after, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if len(after.Attempts) != 1 {
		t.Fatal("assessment-only repair created execution attempt")
	}
}

func TestRetiredTaskWithSuccessfulAttemptDoesNotRunNewOrStaleReview(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	row, _ := s.taskSvc.Store().GetTask(ctx, d.ID)
	row.Status = "cancelled"
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	before := len(reviewRequests(t, s, d.SourceRoomID))
	s.queueInboxTaskReview(ctx, current)
	if after := len(reviewRequests(t, s, d.SourceRoomID)); after != before {
		t.Fatal("retired task created another review")
	}
	if snapshot, ok := s.inboxTaskReviewPrompt(ctx, q); !ok || snapshot != "" {
		t.Fatal("stale review would call provider for retired task")
	}
	outcome := s.applyInboxReviewEvaluation(ctx, q, `{"decision":"pass","finding":"All passed.","explanation":"Accepted","revision":""}`)
	after, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if after.Status != "cancelled" || !strings.Contains(outcome, "dibatalkan") || len(after.Attempts) != 1 {
		t.Fatal("stale pass reopened retired scope")
	}
	for _, a := range after.Activities {
		if a.ActivityType == reviewAssessmentActivity {
			t.Fatal("retired scope stored a new active assessment")
		}
	}
}

// A failed attempt that still filed a report is judged evidence. Requiring a
// successful attempt made settlement impossible, so the review ladder minted a
// fresh model review of the identical digest and instructions on every trigger
// (production: six assessments for one failed attempt in four minutes).
func TestSettledAssessmentOfFailedAttemptDoesNotMintAnotherReview(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	// Keep the prior succeeded attempt (which has the source receipt below) and
	// add a later attempt whose native checks failed but which still filed a
	// report. This is the production shape: failed latest attempt, earlier
	// successful implementation.
	failedAt := time.Now().UTC()
	failed := &task.TaskAttempt{ID: "failed-latest-attempt", TaskID: d.ID, RunnerID: "fixture", AgentName: d.AssignedAgent, Status: task.AttemptStatusFailed, ExitCode: new(int), ErrorMessage: "Project verification failed", CreatedAt: failedAt}
	if err := s.taskSvc.Store().CreateAttempt(ctx, failed); err != nil {
		t.Fatal(err)
	}
	prior := d.LatestAttempt.ID
	for _, event := range []*task.TaskActivity{
		{ID: "failed-report", TaskID: d.ID, AttemptID: &failed.ID, ActivityType: "agent_report", Author: d.AssignedAgent, NewStatus: task.TaskStatusBlocked, Message: "Implementation completed; native project checks failed.", CreatedAt: failedAt},
		{ID: "prior-source-receipt", TaskID: d.ID, AttemptID: &prior, ActivityType: "native_source_review_approved", Author: "coordinator", CreatedAt: failedAt.Add(-time.Minute)},
	} {
		if err := s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.ExecutionCategory = task.ExecutionCategoryReadOnly
	if err := s.taskSvc.Store().UpdateTask(ctx, &current.Task); err != nil {
		t.Fatal(err)
	}
	current, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.LatestAttempt.ID != failed.ID || !inboxReportEvidenceCurrent(current) {
		t.Fatalf("fixture must expose the failed attempt's own report, got %s", current.LatestAttempt.ID)
	}
	if !inboxReviewExecutionSucceeded(current) {
		t.Fatal("fixture must keep the earlier successful result eligible")
	}
	if _, err := s.saveReviewAssessment(ctx, current, q, inboxReviewEvaluation{Decision: "revise", Finding: "Native project checks failed on the current attempt.", Explanation: "The next attempt must fix the failing check.", RemainingWork: "implementation", Revision: "Fix the failing native check and report observed output."}); err != nil {
		t.Fatal(err)
	}
	current, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The predicate is what lets the ladder recognise already-judged evidence;
	// the observable guarantee below is that no new review is minted.

	// A completed review of this exact evidence already carries the policy
	// markers, so only a genuinely new verdict could justify another review.
	key := "task-review:" + failed.ID
	requestID := delegationMessageID(key)
	if _, _, err := repo.AcceptInboxRequest(ctx, db.InboxRequest{OwnerID: q.OwnerID, AgentID: q.AgentID, RoomID: q.RoomID, RequestID: requestID, MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: requestID, State: "queued", CreatedAt: failedAt, Deadline: failedAt.Add(time.Hour)}, &db.ProjectMessage{ID: delegationMessageID(key + ":input"), RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: currentReviewContent(current.ID, current), CreatedAt: failedAt}); err != nil {
		t.Fatal(err)
	}
	row := db.InboxRequest{OwnerID: q.OwnerID, AgentID: q.AgentID, RoomID: q.RoomID, RequestID: requestID, MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: requestID, State: "completed", CreatedAt: failedAt, Deadline: failedAt.Add(time.Hour)}
	if err := repo.FinishInboxRequest(ctx, row, nil); err != nil {
		t.Fatal(err)
	}

	before := len(reviewRequests(t, s, q.RoomID))
	for i := 0; i < 4; i++ {
		s.queueInboxTaskReview(ctx, current)
	}
	if after := len(reviewRequests(t, s, q.RoomID)); after != before {
		t.Fatalf("identical failed-attempt evidence minted %d new reviews", after-before)
	}
}

// A review can finish while another trigger already holds a detail snapshot
// from before that verdict was stored. The snapshot cannot prove absence of a
// verdict, so the ladder must consult the durable ledger instead of asking the
// model again about identical evidence (production minted three assessments of
// digest 3c17d3f1 for one stalled attempt this way, then exhausted the ladder).
func TestStaleSnapshotCannotMintAnotherReviewAfterVerdictSaved(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	repo := s.projectStudioRepo.(db.InboxRequestRepository)

	// Judge a later attempt, so its review key is fresh and the fixture's older
	// completed review cannot mask what this test exercises.
	attemptedAt := time.Now().UTC()
	attempt := &task.TaskAttempt{ID: "stale-latest-attempt", TaskID: d.ID, RunnerID: "fixture", AgentName: d.AssignedAgent, Status: task.AttemptStatusFailed, ExitCode: new(int), ErrorMessage: "Project verification failed", CreatedAt: attemptedAt}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "stale-report", TaskID: d.ID, AttemptID: &attempt.ID, ActivityType: "agent_report", Author: d.AssignedAgent, NewStatus: task.TaskStatusBlocked, Message: "Implementation completed; native project checks failed.", CreatedAt: attemptedAt}); err != nil {
		t.Fatal(err)
	}
	stale, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	stale.ExecutionCategory = task.ExecutionCategoryReadOnly
	if err := s.taskSvc.Store().UpdateTask(ctx, &stale.Task); err != nil {
		t.Fatal(err)
	}
	stale, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.LatestAttempt.ID != attempt.ID {
		t.Fatalf("fixture must judge the newest attempt, got %s", stale.LatestAttempt.ID)
	}
	snapshot := *stale
	snapshot.Activities = append([]*task.TaskActivity(nil), stale.Activities...)
	if _, found := reviewAssessment(&snapshot, ""); found {
		t.Fatal("fixture snapshot must predate the saved verdict")
	}
	if _, err := s.saveReviewAssessment(ctx, stale, q, inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "The recorded result still needs a correction.",
		Explanation:   "Keep the approved scope; correct the named gap.",
		RemainingWork: "implementation",
		Revision:      "Correct the named gap and report observed output.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, found := reviewAssessment(&snapshot, ""); found {
		t.Fatal("the stale snapshot must not observe the verdict saved afterwards")
	}
	if !s.inboxReviewVerdictExists(ctx, &snapshot) {
		t.Fatal("the durable ledger must settle evidence that already has a verdict")
	}

	// The completed review of this evidence already ran under the current
	// contract, so only the settlement decision could justify another review.
	key := "task-review:" + attempt.ID
	requestID := delegationMessageID(key)
	if _, _, err := repo.AcceptInboxRequest(ctx, db.InboxRequest{OwnerID: q.OwnerID, AgentID: q.AgentID, RoomID: q.RoomID, RequestID: requestID, MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: requestID, State: "queued", CreatedAt: attemptedAt, Deadline: attemptedAt.Add(time.Hour)}, &db.ProjectMessage{ID: delegationMessageID(key + ":input"), RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: currentReviewContent(stale.ID, stale), CreatedAt: attemptedAt}); err != nil {
		t.Fatal(err)
	}
	row := db.InboxRequest{OwnerID: q.OwnerID, AgentID: q.AgentID, RoomID: q.RoomID, RequestID: requestID, MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: requestID, State: "completed", CreatedAt: attemptedAt, Deadline: attemptedAt.Add(time.Hour)}
	if err := repo.FinishInboxRequest(ctx, row, nil); err != nil {
		t.Fatal(err)
	}

	before := len(reviewRequests(t, s, q.RoomID))
	for i := 0; i < 3; i++ {
		s.queueInboxTaskReview(ctx, &snapshot)
	}
	if after := len(reviewRequests(t, s, q.RoomID)); after != before {
		t.Fatalf("a stale snapshot minted %d duplicate review(s) after a verdict was saved", after-before)
	}
}

// currentReviewContent mirrors what queueInboxTaskReview writes today: the
// evidence digest plus the whole policy bundle. A review without the bundle is
// a legacy contract and legitimately earns one refresh.
func currentReviewContent(taskID string, d *task.TaskDetailResponse) string {
	content := "Review the result for [Task](/tasks/" + taskID + ").\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + inboxReviewPolicyBundleMarker()
	for _, policy := range inboxReviewPolicies() {
		content += "\n" + policy
	}
	return content
}

// The review schema does not require requested_outcome, so coordinator
// emissions legitimately omit it. A revise verdict without the field means
// the work is unfinished — the value every system-generated revise verdict
// sets explicitly — and must canonicalize at parse time or gates comparing
// against the literal wedge on a cosmetic omission (production: the
// verified-correction gate kept refusing an approved correction whose verdict
// simply left the field out, while earlier identical verdicts that included
// it were accepted).
func TestParseReviewEvaluationDefaultsReviseOutcomeUnfinished(t *testing.T) {
	parsed, err := parseInboxReviewEvaluation(`{"decision":"revise","finding":"Gap remains","explanation":"Correction needed","remaining_work":"implementation","revision":"Apply the correction","manager_action":"continue","manager_reason":"Within approved scope"}`)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.RequestedOutcome != "unfinished" {
		t.Fatalf("omitted requested_outcome must canonicalize to unfinished, got %q", parsed.RequestedOutcome)
	}
	explicit, err := parseInboxReviewEvaluation(`{"decision":"blocked","requested_outcome":"needs_input","finding":"Decision needed","explanation":"Owner must choose","remaining_work":"external"}`)
	if err != nil {
		t.Fatal(err)
	}
	if explicit.RequestedOutcome != "needs_input" {
		t.Fatalf("explicit requested_outcome must be preserved, got %q", explicit.RequestedOutcome)
	}
}
