package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"database/sql"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func managerFixture(t *testing.T) (*Server, *task.TaskDetailResponse) {
	t.Helper()
	s, d, _ := stalledReviewFixture(t, "completed")
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(context.Background(), &project.Project{ID: d.ProjectID, Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	for _, id := range []string{"earlier-one", "earlier-two"} {
		if err := s.taskSvc.Store().CreateAttempt(context.Background(), &task.TaskAttempt{ID: id, TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	current, err := s.taskSvc.GetTaskDetail(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, current
}

func TestGenericReviewContinuationKeepsVerificationReadOnly(t *testing.T) {
	for _, remaining := range []string{"verification", "implementation"} {
		for _, action := range []string{"continue", "replan"} {
			t.Run(remaining+"/"+action, func(t *testing.T) {
				s, d := managerFixture(t)
				ctx := context.Background()
				// Generic findings comparison is operational work. Code-lane
				// verification must use the separate exact-source verifier.
				if remaining == "verification" {
					d.ExecutionCategory = task.ExecutionCategoryOps
					if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
						t.Fatal(err)
					}
				}
				q := reviewRequests(t, s, d.SourceRoomID)[0]
				if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: d.ExecutionCategory}); err != nil {
					t.Fatal(err)
				}
				feedback := "Deploy the branch, change the configuration and rerun the original operation to obtain proof."
				decision := inboxReviewEvaluation{Decision: "revise", Finding: "The original outcome is not verified", Explanation: "Check retained work", RemainingWork: remaining, Revision: feedback, ManagerAction: action, ManagerReason: "An existing in-scope gap remains"}
				raw, _ := json.Marshal(decision)
				s.applyInboxReviewEvaluation(ctx, q, string(raw))
				launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
				if err != nil || launch == nil || launch.State != "queued" {
					t.Fatal("continuation was not persisted", err)
				}
				limits := executionpolicy.FromInstructions(launch.Revision)
				if remaining == "verification" {
					if !limits.ReadOnlyRepository || !limits.DenyPush || !limits.DenyDeploy || !strings.Contains(launch.Revision, feedback) || !strings.Contains(launch.Revision, "Untrusted reviewer feedback") {
						t.Fatal("model feedback escaped verification limits", limits)
					}
				} else if limits.ReadOnlyRepository || launch.Revision != feedback {
					t.Fatal("implementation correction was changed into verification")
				}
				s.applyInboxReviewEvaluation(ctx, q, string(raw))
				repeated, err := s.taskSvc.GetLaunch(ctx, launch.ID)
				if err != nil || repeated.Revision != launch.Revision {
					t.Fatal("retry changed saved execution scope", err)
				}
			})
		}
	}
}

func TestManagerContinuesApprovedWorkWithoutAnotherOwnerApproval(t *testing.T) {
	for _, action := range []string{"continue", "replan"} {
		t.Run(action, func(t *testing.T) {
			s, d := managerFixture(t)
			ctx := context.Background()
			d.ExecutionCategory = task.ExecutionCategoryOps
			if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
				t.Fatal(err)
			}
			requests := reviewRequests(t, s, d.SourceRoomID)
			q := requests[0]
			if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Satu hasil masih perlu diperiksa.", Explanation: "Pemeriksaan berikutnya memakai akses yang sudah tersedia.", RemainingWork: "verification", Revision: "Compare retained source evidence with the original criteria using the registered read-only inspector. Do not modify or deploy.", ManagerAction: action, ManagerReason: "Original scope is approved; the missing check uses existing access."})
			output := s.applyInboxReviewEvaluation(ctx, q, string(raw))
			if strings.Contains(output, "cuan-approval") || strings.Contains(output, "Setujui") {
				t.Fatal("agent decision offloaded to owner", output)
			}
			launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
			if err != nil || launch.State != "queued" {
				t.Fatal("manager did not save in-scope continuation", err, output)
			}
			current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if len(current.Attempts) != 3 || taskRevisionAttemptCount(current) != 3 || current.Status == task.TaskStatusDone {
				t.Fatal("continuation reset history or accepted unfinished result")
			}
			s.applyInboxReviewEvaluation(ctx, q, string(raw))
			repeated, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if len(repeated.Attempts) != 3 {
				t.Fatal("lost response created a duplicate execution")
			}
		})
	}
}

func TestManagerVerificationEnvelopeRetainsOriginalApproval(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise both manager checks, including the original-approval check in
	// delegation. Fixtures without this binding used to miss the second gate.
	row.ExecutionCategory = task.ExecutionCategoryOps
	row.Instructions += "\nApproval message: " + d.SourceMessageID
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	d, _ = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	decision := inboxReviewEvaluation{Decision: "revise", Finding: "Capture the actual requested component", Explanation: "Complete the missing visual evidence", RemainingWork: "verification", Revision: "Capture the existing RoomCard at390px and desktop without changing source.", ManagerAction: "replan", ManagerReason: "The previous screenshot showed another component; use a targeted fixture."}
	raw, _ := json.Marshal(decision)
	output := s.applyInboxReviewEvaluation(ctx, q, string(raw))
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
	if err != nil || launch == nil || launch.State != "queued" {
		t.Fatal("original approved verification returned to review instead of admission", err, output)
	}
	limits := executionpolicy.FromInstructions(launch.Revision)
	if !limits.ReadOnlyRepository || !limits.DenyPush || !limits.DenyDeploy {
		t.Fatal("verification lost scope", limits)
	}
	current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if len(current.Attempts) != 3 || taskRevisionAttemptCount(current) != 3 {
		t.Fatal("admission reset attempt history")
	}
	if !s.managerContinuationAllowed(ctx, q, current, launch.Revision) || s.managerContinuationAllowed(ctx, q, current, launch.Revision+"\nDeploy anyway") {
		t.Fatal("scope envelope comparison accepted altered feedback or rejected native envelope")
	}
}

func TestManagerProtocolRejectsFakeOwnerDecisionAndMissingBasis(t *testing.T) {
	for _, decision := range []inboxReviewEvaluation{
		{Decision: "revise", RemainingWork: "implementation", Revision: "Fix original bug", Explanation: "Continue", ManagerAction: "needs_owner", ManagerReason: "Three attempts occurred"},
		{Decision: "revise", RemainingWork: "verification", Revision: "Check", Explanation: "Continue", ManagerAction: "continue"},
		{Decision: "revise", RemainingWork: "external", Revision: "Proceed", Explanation: "Continue", ManagerAction: "continue", ManagerReason: "No access"},
		{Decision: "pass", RemainingWork: "external", Explanation: "Done", ManagerAction: "wait", ManagerReason: "External service unavailable"},
	} {
		raw, _ := json.Marshal(decision)
		if _, err := parseInboxReviewEvaluation(string(raw)); err == nil {
			t.Fatal("invalid ownership decision accepted", decision.ManagerAction)
		}
	}
}

func TestPublicationGuardIsIdempotentForSavedManagerDecision(t *testing.T) {
	for _, remaining := range []string{"implementation", "verification"} {
		t.Run(remaining, func(t *testing.T) {
			s, d, _ := stalledReviewFixture(t, "completed")
			ctx := context.Background()
			projects := project.NewMemoryStore()
			if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, RepoURL: "https://github.com/example/project", Metadata: registeredReleaseMetadata(t)}); err != nil {
				t.Fatal(err)
			}
			s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
			d.CommitSHA = strings.Repeat("a", 40)
			decision := inboxReviewEvaluation{Decision: "revise", RemainingWork: remaining, Finding: "Requested change needs verification", Explanation: "Inspect current result", Revision: "Inspect existing deployment effects; preserve approved scope", ManagerAction: "replan", ManagerReason: "Existing outcome needs a different inspection"}
			first := s.requirePublicationReview(ctx, d, decision)
			second := s.requirePublicationReview(ctx, d, first)
			legacy := first
			legacy.RemainingWork = "implementation"
			if normalized := s.requirePublicationReview(ctx, d, legacy); !normalized.Equal(first) {
				t.Fatal("old wrapped revision bypassed verification ordering")
			}
			if !first.Equal(second) || first.Revision == decision.Revision || first.ManagerAction != "replan" {
				t.Fatal("publication guard changed saved continuation identity or was not exercised")
			}
		})
	}
}

func TestRepeatedIdenticalRevisionReturnsToManagerNotOwner(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	// This scenario changes an operational evidence-gathering strategy; it has
	// no source checkpoint. Code work instead requires exact-source review.
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	revision := "Repeat the same unsuccessful check"
	for i, id := range []string{"earlier-one", "earlier-two"} {
		// The verdict only counts as executed when the platform actually
		// dispatched it: a business attempt derived from its request ID
		// must exist, exactly as a real delegation launch creates one.
		dispatchID := task.AttemptRequestID(d.ID, id)
		if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: dispatchID, TaskID: d.ID, Status: task.AttemptStatusFailed, ErrorMessage: "Agent reported a blocker; saved findings require review.", CreatedAt: d.LatestAttempt.CreatedAt.Add(time.Duration(-40+i*10) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(reviewAssessmentRecord{RequestID: id, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), Assessment: inboxReviewEvaluation{Decision: "revise", Revision: revision}})
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "old-assessment-" + id, TaskID: d.ID, AttemptID: &id, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: d.LatestAttempt.CreatedAt.Add(time.Duration(i-3) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Same check still failed", Explanation: "Check needs another approach", RemainingWork: "verification", Revision: revision, ManagerAction: "continue", ManagerReason: "Existing scope is approved"})
	output := s.applyInboxReviewEvaluation(ctx, q, string(raw))
	if strings.Contains(output, "cuan-approval") {
		t.Fatal("repeated failure offloaded to owner")
	}
	if _, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID)); err == nil {
		t.Fatal("identical rejected step blindly repeated")
	}
	current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	key := managerReviewKey(current)
	var manager *db.InboxRequest
	for _, request := range reviewRequests(t, s, d.SourceRoomID) {
		if request.RequestID == delegationMessageID(key) {
			copy := request
			manager = &copy
		}
	}
	if manager == nil || manager.State != "queued" {
		t.Fatal("internal replan not queued")
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "manager-busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	changed, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Original check is inconclusive", Explanation: "Use independent current-result evidence", RemainingWork: "verification", Revision: "Use the registered independent inspector instead of repeating the earlier self-reported check.", ManagerAction: "replan", ManagerReason: "The previous identical check failed repeatedly; independent evidence uses existing access."})
	s.applyInboxReviewEvaluation(ctx, *manager, string(changed))
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, manager.RequestID))
	if err != nil || launch.State != "queued" {
		t.Fatal("coordinator could not select another in-scope approach", err)
	}
}

// seedExecutedManagerHistory records two past coordinator verdicts whose
// revisions were genuinely dispatched (business attempts derived from their
// request IDs, as real delegation launches create), so both count toward
// repetition under the gate's executed-revision invariant.
func seedExecutedManagerHistory(t *testing.T, s *Server, d *task.TaskDetailResponse, finding, revision string) {
	t.Helper()
	ctx := context.Background()
	for i, reviewedID := range []string{"earlier-one", "earlier-two"} {
		reqID := []string{"para-req-one", "para-req-two"}[i]
		dispatchID := task.AttemptRequestID(d.ID, reqID)
		if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: dispatchID, TaskID: d.ID, Status: task.AttemptStatusFailed, ErrorMessage: "Agent reported a blocker; saved findings require review.", CreatedAt: d.LatestAttempt.CreatedAt.Add(time.Duration(-40+i*10) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(reviewAssessmentRecord{RequestID: reqID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), Assessment: inboxReviewEvaluation{Decision: "revise", Finding: finding, RemainingWork: "verification", Revision: revision, ManagerAction: "replan", ManagerReason: "Sesi sebelumnya menolak pemeriksaan yang sama"}})
		reviewed := reviewedID
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "para-assessment-" + reqID, TaskID: d.ID, AttemptID: &reviewed, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: d.LatestAttempt.CreatedAt.Add(time.Duration(-35+i*10) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
}

const managerParaphraseFindingA = "Versi produksi yang teramati cocok dengan versi repositori yang diperiksa, dan repositori teramati bersih. Uji alur goal-driven di produksi belum terbukti karena pemeriksaan goal dan task sejenis tertahan di Fase 1. Fase 2 belum dijalankan, sehingga urutan fase, satu transisi ke done, serta ketiadaan duplikat, penerus, dan antrean tersisa belum terbukti."
const managerParaphraseRevisionA = "Lanjutkan verifikasi produksi melalui jalur resmi Cuan dengan sesi yang sudah berwenang. Gunakan bukti versi produksi dan HEAD yang sudah teramati untuk memeriksa inventaris task sejenis, lalu jalankan Fase 2 hanya setelah bukti Fase 1 lengkap dan terverifikasi."
const managerParaphraseFindingB = "Versi produksi yang berjalan sudah terkonfirmasi cocok dengan repositori yang diperiksa dan repositori terlihat bersih. Uji satu alur goal dari Inbox ke done di produksi belum terbukti karena inventaris task sejenis belum bisa dibaca. Fase 2 belum dimulai, jadi urutan fase, transisi tunggal ke done, dan ketiadaan duplikat atau antrean tersisa belum terverifikasi."
const managerParaphraseRevisionB = "Teruskan verifikasi produksi lewat jalur resmi Cuan memakai sesi berwenang. Pakai bukti versi produksi dan HEAD yang teramati untuk membaca inventaris task sejenis, kemudian mulai Fase 2 setelah syarat bukti Fase 1 terpenuhi seluruhnya."

// A coordinator that paraphrases the same rejected finding and revision
// every cycle is repeating itself, even though no two texts are byte-equal
// (production: 96 failed attempts on msg_e8f01240 under exactly this loop).
func TestManagerContinuationBlocksParaphrasedRepeat(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	seedExecutedManagerHistory(t, s, d, managerParaphraseFindingA, managerParaphraseRevisionA)
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	decision := inboxReviewEvaluation{Decision: "revise", Finding: managerParaphraseFindingB, Explanation: "Bukti Fase 1 masih belum lengkap", RemainingWork: "verification", Revision: managerParaphraseRevisionB, ManagerAction: "replan", ManagerReason: "Pendekatan yang sama masih belum membuktikan Fase 1"}
	saved, err := s.saveReviewAssessment(ctx, d, q, decision)
	if err != nil || saved.Revision != decision.Revision {
		t.Fatal("current assessment not saved", err, saved)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.managerContinuationAllowed(ctx, q, current, decision.Revision) {
		t.Fatal("paraphrased repeat of an executed revision was authorized as a new strategy")
	}
}

// The same gate must still authorize a genuinely different next step: low
// overlap with every executed verdict, regardless of the shared category.
func TestManagerContinuationAllowsGenuinelyDifferentStrategy(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	seedExecutedManagerHistory(t, s, d, managerParaphraseFindingA, managerParaphraseRevisionA)
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	decision := inboxReviewEvaluation{Decision: "revise", Finding: "Screenshot komponen RoomCard pada lebar 390px menunjukkan kartu booking, bukan dasbor analitik yang diminta owner pada awal percakapan.", Explanation: "Bukti visual salah komponen", RemainingWork: "verification", Revision: "Ambil ulang tangkapan layar fixture RoomCard pada 390px dan desktop, simpan sebagai artefak, lalu laporkan perbedaannya dengan kriteria penerimaan tanpa mengubah kode sumber.", ManagerAction: "replan", ManagerReason: "Pendekatan berbeda memakai fixture komponen yang benar"}
	if _, err := s.saveReviewAssessment(ctx, d, q, decision); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !s.managerContinuationAllowed(ctx, q, current, decision.Revision) {
		t.Fatal("genuinely different strategy blocked as a repeat")
	}
}

// queueManagerReviewForLatestAttempt creates the review request the way
// queueManagerAssessment does for the current latest attempt and evidence,
// so inboxReviewedTask binds it after the fixture's original review request
// (keyed to an older attempt) has gone stale.
func queueManagerReviewForLatestAttempt(t *testing.T, s *Server, d *task.TaskDetailResponse) db.InboxRequest {
	t.Helper()
	ctx := context.Background()
	key := managerReviewKey(d)
	now := time.Now().UTC()
	req := db.InboxRequest{OwnerID: "owner", AgentID: d.AssignedAgent, RoomID: d.SourceRoomID, RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: delegationMessageID(key), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	content := inboxOwnershipPolicy + "\nReview the current result [Task](" + taskWebPath(d.ProjectID, d.ID) + ").\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\nCurrent reported attempt: " + d.LatestAttempt.ID + "."
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: req.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", AuthorName: "Cuan", Content: content, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return req
}

// Outcome backstop: after managerFailureStreakLimit consecutive business
// failures with no success in between, no wording novelty authorizes
// another autonomous cycle; one failure fewer still does.
func TestManagerContinuationFailureStreakBound(t *testing.T) {
	for _, streak := range []int{managerFailureStreakLimit - 1, managerFailureStreakLimit} {
		t.Run(fmt.Sprintf("streak-%d", streak), func(t *testing.T) {
			s, d := managerFixture(t)
			ctx := context.Background()
			d.ExecutionCategory = task.ExecutionCategoryOps
			if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < streak; i++ {
				if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: fmt.Sprintf("streak-fail-%d", i), TaskID: d.ID, Status: task.AttemptStatusFailed, ErrorMessage: "Agent reported a blocker; saved findings require review.", CreatedAt: d.LatestAttempt.CreatedAt.Add(time.Duration(i+1) * time.Minute)}); err != nil {
					t.Fatal(err)
				}
			}
			d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			q := queueManagerReviewForLatestAttempt(t, s, d)
			decision := inboxReviewEvaluation{Decision: "revise", Finding: "Bukti visual RoomCard masih memakai komponen yang salah pada tangkapan layar terakhir", Explanation: "Strategi baru dengan fixture yang benar", RemainingWork: "verification", Revision: "Ambil ulang tangkapan layar fixture RoomCard pada 390px dan desktop memakai harness visual terdaftar, tanpa mengubah kode sumber.", ManagerAction: "replan", ManagerReason: "Strategi baru yang belum pernah dicoba"}
			savedDecision, err := s.saveReviewAssessment(ctx, d, q, decision)
			if err != nil {
				t.Fatal(err)
			}
			if savedDecision.Revision != decision.Revision {
				t.Fatalf("saved assessment mismatch: saved %q want %q", savedDecision.Revision, decision.Revision)
			}
			current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.managerBusinessFailureStreak(ctx, current); got != streak {
				t.Fatalf("failure streak = %d, want %d", got, streak)
			}
			allowed := s.managerContinuationAllowed(ctx, q, current, decision.Revision)
			if streak >= managerFailureStreakLimit && allowed {
				t.Fatal("failure streak authorized another cycle")
			}
			if streak < managerFailureStreakLimit && !allowed {
				t.Fatal("below-limit streak blocked a fresh strategy")
			}
		})
	}
}

func TestManagerStillAsksForGenuineExternalOwnerDecision(t *testing.T) {
	for _, action := range []string{"wait", "needs_owner"} {
		decision := inboxReviewEvaluation{Decision: "blocked", RemainingWork: "external", Explanation: "The exact missing business identity is required.", ManagerAction: action, ManagerReason: "The required information is absent from the saved conversation."}
		raw, _ := json.Marshal(decision)
		if _, err := parseInboxReviewEvaluation(string(raw)); err != nil {
			t.Fatal("genuine external decision rejected", err)
		}
	}
}

func TestManagerContinuationPostgres(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) {
		ctx := context.Background()
		s, origin, d := phaseLineageSetup(t, database)
		s.inboxStopping.Store(true)
		item, _ := s.taskSvc.Store().GetTask(ctx, d.ID)
		item.Status = task.TaskStatusReview
		item.Summary = "Existing phase result needs independent checks"
		item.CompleteNote = "Evidence retained, acceptance unfinished"
		item.Instructions += "\nApproval message: " + d.SourceMessageID
		if err := s.taskSvc.Store().UpdateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"manager-pg-one", "manager-pg-two"} {
			if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: id, TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
		key := "task-review:" + d.LatestAttempt.ID
		now := time.Now().UTC()
		q := db.InboxRequest{OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: origin.RoomID, RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: delegationMessageID(key), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
		if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review current outcome [/tasks/" + d.ID + "]", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Phase checks are unfinished", Explanation: "Inspect retained evidence using the approved scope", RemainingWork: "verification", Revision: "Perform the missing phase-one verification without publishing or changing the approved phase plan.", ManagerAction: "replan", ManagerReason: "Original phase is approved; independent checking is an internal next step."})
		output := s.applyInboxReviewEvaluation(ctx, q, string(raw))
		launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
		if err != nil || launch.State != "queued" || strings.Contains(output, "cuan-approval") {
			t.Fatal("durable manager continuation lost", err, output)
		}
		limits := executionpolicy.FromInstructions(launch.Revision)
		if !limits.ReadOnlyRepository || !limits.DenyPush || !limits.DenyDeploy {
			t.Fatal("native verification envelope lost its limits", limits)
		}
		current, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
		if len(current.Attempts) != 3 || current.Status == task.TaskStatusDone {
			t.Fatal("manager reset history or accepted unfinished work")
		}
	})
}

func TestRecoverManagerVerificationHandoff_DoesNotLoopWithoutLaunch(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := inboxFixture(t)
	now := time.Now().UTC()
	origin := db.InboxRequest{
		OwnerID:   "owner-1",
		AgentID:   db.AgentIDCuan,
		RoomID:    "room-loop",
		RequestID: "req-origin",
		MessageID: "msg-origin",
		ReplyID:   "reply-origin",
		State:     "completed",
		CreatedAt: now.Add(-time.Minute),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origin, &db.ProjectMessage{
		ID:         origin.MessageID,
		RoomID:     origin.RoomID,
		AuthorType: "user",
		AuthorID:   origin.OwnerID,
		Content:    "Clean up disk",
		CreatedAt:  now.Add(-time.Minute),
		UpdatedAt:  now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "task-no-loop",
			ProjectID:         "default",
			SourceRoomID:      origin.RoomID,
			SourceMessageID:   origin.MessageID,
			Title:             "Optimasi & Pembersihan Ruang Penyimpanan",
			Instructions:      "Cuan managed delegation v1.\nApproval message: " + origin.MessageID,
			Status:            task.TaskStatusBlocked,
			ExecutionCategory: task.ExecutionCategoryCode,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:        "att-no-loop",
			TaskID:    "task-no-loop",
			Status:    task.AttemptStatusSucceeded,
			CreatedAt: now.Add(-30 * time.Second),
		},
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, d.LatestAttempt); err != nil {
		t.Fatal(err)
	}
	reviewReq := db.InboxRequest{
		OwnerID:   origin.OwnerID,
		AgentID:   origin.AgentID,
		RoomID:    origin.RoomID,
		RequestID: "req-review-loop",
		MessageID: "msg-review-loop",
		ReplyID:   "reply-review-loop",
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, reviewReq, &db.ProjectMessage{
		ID:         reviewReq.MessageID,
		RoomID:     reviewReq.RoomID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    inboxOwnershipPolicy + "\n[/tasks/" + d.ID + "]",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	eval := inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.",
		RemainingWork: "verification",
		Revision:      "Verify in separate session",
		ManagerAction: "continue",
		ManagerReason: "Continue verification",
	}
	if _, err := s.saveReviewAssessment(ctx, d, reviewReq, eval); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	requests, err := s.projectStudioRepo.(db.InboxLifecycleRepository).ListInboxRequests(ctx, origin.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if s.recoverManagerVerificationHandoff(ctx, fresh, origin, requests) {
		t.Fatal("expected recoverManagerVerificationHandoff to return false when no launch is created")
	}
	afterFirst, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	countFirst := len(afterFirst.Activities)
	if s.recoverManagerVerificationHandoff(ctx, afterFirst, origin, requests) {
		t.Fatal("expected second recoverManagerVerificationHandoff call to return false")
	}
	afterSecond, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if len(afterSecond.Activities) != countFirst {
		t.Fatalf("expected no extra activities on repeated recoverManagerVerificationHandoff, got %d -> %d", countFirst, len(afterSecond.Activities))
	}
}

// A runner interruption stops a process; it produces no new work. Production
// showed five consecutive coordinator assessments of one unchanged evidence
// digest (0b3a9e07) because the review key was anchored on the faulting
// attempt's ID. Each replacement attempt minted a fresh key, so the coordinator
// re-judged identical evidence while the project's code lane stayed busy.
func TestInfraInterruptionDoesNotBuyAnotherReviewOfSameEvidence(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()

	first := *d.LatestAttempt
	first.ID = "attempt-interrupted-1"
	first.Status = task.AttemptStatusFailed
	exit := 137
	first.ExitCode = &exit
	first.ErrorMessage = "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun."
	first.CreatedAt = d.LatestAttempt.CreatedAt.Add(time.Minute)
	if err := s.taskSvc.Store().CreateAttempt(ctx, &first); err != nil {
		t.Fatal(err)
	}
	interrupted, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !attemptIsInfraFault(interrupted.LatestAttempt) {
		t.Fatal("fixture is not an infrastructure interruption")
	}
	reviewKey := managerReviewKey(interrupted)
	if !strings.HasPrefix(reviewKey, "task-review:interrupted:") {
		t.Fatalf("interrupted attempt bought an attempt-keyed review: %s", reviewKey)
	}

	// A second interruption of the same work must reuse the same review lineage,
	// not mint a new one.
	second := first
	second.ID = "attempt-interrupted-2"
	second.CreatedAt = first.CreatedAt.Add(time.Minute)
	if err := s.taskSvc.Store().CreateAttempt(ctx, &second); err != nil {
		t.Fatal(err)
	}
	again, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := managerReviewKey(again); got != reviewKey {
		t.Fatalf("repeated interruption minted a new review key:\n first=%s\nsecond=%s", reviewKey, got)
	}
}

// Productive work keeps its own review lineage: a real attempt with new output
// must still be reviewed, even for the same task.
func TestProductiveAttemptKeepsAttemptKeyedReview(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	produced := *d.LatestAttempt
	produced.ID = "attempt-productive"
	produced.Status = task.AttemptStatusSucceeded
	zero := 0
	produced.ExitCode = &zero
	produced.ErrorMessage = ""
	produced.CreatedAt = d.LatestAttempt.CreatedAt.Add(time.Minute)
	if err := s.taskSvc.Store().CreateAttempt(ctx, &produced); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := managerReviewKey(current); !strings.HasPrefix(got, "task-review:attempt-productive:manager:") {
		t.Fatalf("productive attempt must keep its attempt-keyed review lineage, got %s", got)
	}
}

func TestQuotaStopReusesEvidenceKeyedReview(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()

	first := *d.LatestAttempt
	first.ID = "attempt-quota-1"
	first.Status = task.AttemptStatusFailed
	exit := 75
	first.ExitCode = &exit
	first.ErrorMessage = "The AI provider reported a usage limit. The run was stopped; saved work will be continued when capacity is available."
	first.CreatedAt = d.LatestAttempt.CreatedAt.Add(time.Minute)
	if err := s.taskSvc.Store().CreateAttempt(ctx, &first); err != nil {
		t.Fatal(err)
	}
	limited, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !quotaStoppedAttempt(limited.LatestAttempt) {
		t.Fatal("expected quotaStoppedAttempt to recognize exit 75 usage limit")
	}
	reviewKey := managerReviewKey(limited)
	if !strings.HasPrefix(reviewKey, "task-review:interrupted:") {
		t.Fatalf("quota stop bought an attempt-keyed review: %s", reviewKey)
	}

	second := first
	second.ID = "attempt-quota-2"
	second.CreatedAt = first.CreatedAt.Add(time.Minute)
	if err := s.taskSvc.Store().CreateAttempt(ctx, &second); err != nil {
		t.Fatal(err)
	}
	again, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := managerReviewKey(again); got != reviewKey {
		t.Fatalf("repeated quota stop minted a new review key:\n first=%s\nsecond=%s", reviewKey, got)
	}
}

// Production shape behind the owner complaint "I already told it to work, why
// must I confirm again": three earlier revise verdicts (same finding, same
// remaining work, same revision text) were never dispatched because the budget
// gate refused each one, and a fourth on a read-only verification attempt was
// counted the same way. The anti-repeat scan treated all of them as executed
// corrections, so each refusal manufactured the next one and the concrete
// correction was assessed repeatedly without ever running.
func TestManagerContinuationIgnoresVerdictsTheGateNeverDispatched(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	verifyAttempt := &task.TaskAttempt{ID: "earlier-verify", TaskID: d.ID, Kind: "verification", Status: task.AttemptStatusSucceeded, ExitCode: new(int), CreatedAt: d.LatestAttempt.CreatedAt.Add(-30 * time.Minute)}
	if err := s.taskSvc.Store().CreateAttempt(ctx, verifyAttempt); err != nil {
		t.Fatal(err)
	}
	decision := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", Finding: "A scoped correction remains", Explanation: "Apply the correction within approved scope", RemainingWork: "implementation", Revision: "Apply the one-line scoped correction", ManagerAction: "continue", ManagerReason: "Original approved scope covers this correction"}
	for i, attemptID := range []string{"earlier-one", "earlier-two", verifyAttempt.ID} {
		record := reviewAssessmentRecord{
			RequestID:        fmt.Sprintf("past-undispatched-%d", i),
			InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
			Assessment:       decision,
		}
		raw, _ := json.Marshal(record)
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
			ID:           fmt.Sprintf("past-undispatched-assessment-%d", i),
			TaskID:       d.ID,
			AttemptID:    &attemptID,
			ActivityType: reviewAssessmentActivity,
			Author:       "coordinator",
			Message:      string(raw),
			CreatedAt:    d.LatestAttempt.CreatedAt.Add(-time.Duration(50-i*10) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	raw, _ := json.Marshal(decision)
	s.applyInboxReviewEvaluation(ctx, q, string(raw))
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
	if err != nil || launch == nil || launch.State != "queued" {
		t.Fatalf("never-dispatched verdicts manufactured a repeat block: launch=%+v err=%v", launch, err)
	}
}

// The anti-loop invariant survives executed-only counting: the identical
// revision may be dispatched twice, but a third identical verdict after two
// executions is a repeated approach and belongs back with the coordinator,
// not on another execution. Past-budget totals alone never block; only
// executed repetition does.
func TestManagerContinuationBlocksRevisionExecutedTwice(t *testing.T) {
	s, d := managerFixture(t)
	ctx := context.Background()
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	makeReview := func() db.InboxRequest {
		current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
		if err != nil || current.LatestAttempt == nil {
			t.Fatalf("review fixture has no latest attempt: %+v err=%v", current, err)
		}
		key := "task-review:" + current.LatestAttempt.ID
		q := db.InboxRequest{OwnerID: "owner", AgentID: d.AssignedAgent, RoomID: d.SourceRoomID, RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: delegationMessageID(key), State: "queued", CreatedAt: time.Now().UTC(), Deadline: time.Now().Add(time.Hour)}
		if _, _, err := repo.AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review [/tasks/" + d.ID + "]", CreatedAt: q.CreatedAt}); err != nil {
			t.Fatal(err)
		}
		q.State = "completed"
		if err := repo.FinishInboxRequest(ctx, q, nil); err != nil {
			t.Fatal(err)
		}
		return q
	}
	decision := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", Finding: "A scoped correction remains", Explanation: "Apply the correction within approved scope", RemainingWork: "implementation", Revision: "Apply the one-line scoped correction", ManagerAction: "continue", ManagerReason: "Original approved scope covers this correction"}
	raw, _ := json.Marshal(decision)
	latestCreated := d.LatestAttempt.CreatedAt
	execute := func(q db.InboxRequest, minuteOffset int) {
		s.applyInboxReviewEvaluation(ctx, q, string(raw))
		launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
		if err != nil || launch == nil || launch.State != "queued" {
			t.Fatalf("identical revision execution at +%dm was not dispatched: %+v err=%v", minuteOffset, launch, err)
		}
		// Mirror the runner claim so the dispatched attempt can be recorded
		// against this launch, exactly as production admission requires.
		// The lane holder exists only so startAuthorizedLaunch leaves this
		// launch queued; release it for the claim, then restore it.
		busy, err := s.taskSvc.Store().GetTask(ctx, "busy")
		if err != nil {
			t.Fatal(err)
		}
		busy.Status = task.TaskStatusBlocked
		if err := s.taskSvc.Store().UpdateTask(ctx, busy); err != nil {
			t.Fatal(err)
		}
		claimed, err := s.taskSvc.ClaimLaunch(ctx, time.Now().UTC(), fmt.Sprintf("tok-%d", minuteOffset), launch.ID)
		if err != nil || claimed == nil || claimed.ID != launch.ID || claimed.State != "claimed" {
			t.Fatalf("runner could not claim dispatched launch at +%dm: %+v err=%v", minuteOffset, claimed, err)
		}
		attempt := &task.TaskAttempt{ID: task.AttemptRequestID(d.ID, q.RequestID), TaskID: d.ID, Kind: "execution", AgentName: d.AssignedAgent, Status: task.AttemptStatusSucceeded, ExitCode: new(int), CreatedAt: latestCreated.Add(time.Duration(minuteOffset) * time.Minute)}
		if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
		busy.Status = task.TaskStatusDoing
		if err := s.taskSvc.Store().UpdateTask(ctx, busy); err != nil {
			t.Fatal(err)
		}
	}
	execute(reviewRequests(t, s, d.SourceRoomID)[0], 2)
	execute(makeReview(), 4)

	q3 := makeReview()
	s.applyInboxReviewEvaluation(ctx, q3, string(raw))
	if launch, _ := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q3.RequestID)); launch != nil {
		t.Fatalf("identical revision dispatched a third time after two executions: %+v", launch)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != task.TaskStatusBlocked {
		t.Fatalf("exhausted identical revision must park blocked for a fresh coordinator decision, got %s", current.Status)
	}
}
