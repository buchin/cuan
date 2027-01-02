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

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// transitionReviewFixture seeds a code task in review with a busy project lane so
// the review request resolves to an internal coordinator continuation.
func transitionReviewFixture(t *testing.T) (*Server, *task.TaskDetailResponse, cuanDB.InboxRequest) {
	t.Helper()
	s, d, _ := stalledReviewFixture(t, "queued")
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	return s, current, q
}

// queuedReviewResponse seeds the review claim so runInboxRequest() evaluates the
// given assessment exactly as the live reply-persistence boundary would.
func queuedReviewResponse(t *testing.T, s *Server, d *task.TaskDetailResponse, q cuanDB.InboxRequest, assessment string) (cuanDB.InboxLifecycleRepository, cuanDB.InboxRequest) {
	t.Helper()
	s.inboxStopping.Store(false)
	ctx := context.Background()
	response, _ := json.Marshal(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "response": assessment}})
	binary := filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "agy")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' '"+string(response)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	repo := s.projectStudioRepo.(cuanDB.InboxLifecycleRepository)
	claimed, ok, err := repo.ClaimInboxRequest(ctx, q.RoomID, q.RequestID)
	if err != nil || !ok {
		t.Fatal("could not claim review request", err)
	}
	return repo, claimed
}

// The defect reported in the screenshot: the separate-session verification
// notice, the additional-verification notice and the stuck-assessment notice were
// persisted as agent chat replies, so they became Inbox chat bubbles, replaced the
// Inbox list preview and fired a push notification. Driving the real lifecycle
// boundary must leave the room without that bubble or preview while the cycle
// stays in the task activity history.
func TestInternalReviewTransitionsStayOutOfInboxChat(t *testing.T) {
	for _, scenario := range []struct{ name, finding, explanation, want string }{
		{"separate verification pending", "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.", "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.", "verifikasi terpisah"},
		{"additional verification prepared", "Screenshot aplikasi belum tersedia.", "Cuan menyiapkan verifikasi tambahan pada hasil yang sama.", "verifikasi tambahan"},
		{"stuck assessment notice", "Hasil kode tersimpan; sesi pemeriksaan terpisah belum dapat dimulai. Cuan menilai kendalanya sebelum melanjutkan.", "Cuan menilai kendalanya sebelum melanjutkan.", "menilai kendalanya"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, d, q := transitionReviewFixture(t)
			ctx := context.Background()
			assessment, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: scenario.finding, Explanation: scenario.explanation, RemainingWork: "verification", Revision: "Inspect the retained evidence in a separate read-only session.", ManagerAction: "continue", ManagerReason: "An in-scope check remains."})
			repo, claimed := queuedReviewResponse(t, s, d, q, string(assessment))
			s.runInboxRequest(repo, claimed)

			// No chat bubble may carry the internal transition text.
			if reply, _ := s.projectStudioRepo.GetMessageByID(ctx, q.ReplyID); reply != nil && strings.Contains(reply.Content, scenario.want) {
				t.Fatalf("internal transition leaked into an Inbox chat reply: %q", reply.Content)
			}
			messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range messages {
				if m.AuthorType == "agent" && strings.Contains(m.Content, scenario.want) {
					t.Fatalf("internal transition leaked into an agent chat bubble: %q", m.Content)
				}
			}
			// The Inbox list preview must not show the internal transition either.
			if p := clientPreviewMessage(messages); p != nil && strings.Contains(p.Content, scenario.want) {
				t.Fatalf("internal transition replaced the Inbox preview: %q", p.Content)
			}
			// The verification/retry cycle stays auditable in the task detail panel.
			after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			retained := false
			for _, a := range after.Activities {
				if a != nil && a.ActivityType == internalReviewTransitionActivity && strings.Contains(a.Message, scenario.want) {
					retained = true
					break
				}
			}
			if !retained {
				t.Fatal("verification/retry transition was not retained in task activity history")
			}
		})
	}
}

// An internal transition must not create the agent reply that feeds push dispatch:
// FinishInboxRequest is called with no reply, so DispatchAgentUpdatePush is never
// reached and the owner receives no notification for kitchen-internal progress.
func TestInternalReviewTransitionProducesNoReplyForPush(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	assessment, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.", Explanation: "Cuan menyiapkan verifikasi tambahan pada hasil yang sama.", RemainingWork: "verification", Revision: "Inspect the retained evidence in a separate read-only session.", ManagerAction: "continue", ManagerReason: "An in-scope check remains."})
	repo, claimed := queuedReviewResponse(t, s, d, q, string(assessment))
	s.runInboxRequest(repo, claimed)
	if reply, _ := s.projectStudioRepo.GetMessageByID(context.Background(), q.ReplyID); reply != nil {
		t.Fatalf("internal transition created a reply that would trigger a push: %q", reply.Content)
	}
}

// The completion report (summary + render gallery) that the owner explicitly
// likes must not be mistaken for an internal transition and must keep its images.
func TestCompletedReviewReportRetainsRenderGallery(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	ctx := context.Background()
	imageID := seedReviewImage(t, s, d, "mobile-390px.png", 390, 844)
	// The task reaches its accepted, completed state; the report copy and gallery
	// are then delivered through the same reply-persistence boundary.
	// Mirror the production pass path (applyInboxReviewEvaluation): the done
	// transition carries taskReviewCompletionKey so the closing emitter stays
	// silent and the review reply is the single completion bubble. With a plain
	// context the closing emitter posts an identical bubble first and the
	// duplicate guard then (correctly) suppresses the review reply.
	done := task.TaskStatusDone
	summary := "Pekerjaan selesai dan galeri hasil render disertakan."
	doneCtx := context.WithValue(ctx, taskReviewCompletionKey{}, true)
	doneCtx = context.WithValue(doneCtx, taskReviewRoomIDKey{}, q.RoomID)
	if _, err := s.taskSvc.UpdateTask(doneCtx, d.ID, "coordinator", task.UpdateTaskRequest{Status: &done, Summary: &summary}); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.isInternalReviewTransition(ctx, q) {
		t.Fatal("completed report was misclassified as an internal transition")
	}
	repo, claimed := queuedReviewResponse(t, s, current, q, `{"decision":"pass","finding":"Laporan hasil render selesai.","explanation":"Pekerjaan selesai.","remaining_work":"none","revision":""}`)
	s.runInboxRequest(repo, claimed)
	reply, err := s.projectStudioRepo.GetMessageByID(ctx, q.ReplyID)
	if err != nil || reply == nil {
		t.Fatalf("completion report produced no chat reply: %v", err)
	}
	if !strings.Contains(reply.Content, summary) {
		t.Fatalf("completion report lost its summary: %q", reply.Content)
	}
	if !strings.Contains(reply.Content, attachmentEnvelope) || !strings.Contains(reply.Content, imageID) {
		t.Fatalf("completion report lost its render gallery: %q", reply.Content)
	}
}

// A genuine request for an owner decision must also stay visible.
func TestOwnerDecisionRequestIsNotAnInternalTransition(t *testing.T) {
	s, _, q := transitionReviewFixture(t)
	ctx := context.Background()
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "blocked", RequestedOutcome: "needs_input", Finding: "Perlu konfirmasi akun.", Explanation: "Akun dan produk mana yang dimaksud?", RemainingWork: "external", Revision: "", ManagerAction: "needs_owner"})
	_ = s.applyInboxReviewEvaluation(ctx, q, string(raw))
	if s.isInternalReviewTransition(ctx, q) {
		t.Fatal("owner decision request was misclassified as internal")
	}
}

// A genuine decision request must still reach the same reply boundary the
// internal transitions are filtered from: the question stays a chat bubble, the
// Inbox preview and a push-worthy update.
func TestOwnerDecisionRequestStaysInInboxChat(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	ctx := context.Background()
	assessment, _ := json.Marshal(inboxReviewEvaluation{Decision: "blocked", RequestedOutcome: "needs_input", Finding: "Perlu konfirmasi akun.", Explanation: "Akun dan produk mana yang dimaksud?", RemainingWork: "external", Revision: "", ManagerAction: "needs_owner", ManagerReason: "The owner must choose the account."})
	repo, claimed := queuedReviewResponse(t, s, d, q, string(assessment))
	s.runInboxRequest(repo, claimed)
	reply, err := s.projectStudioRepo.GetMessageByID(ctx, q.ReplyID)
	if err != nil || reply == nil {
		t.Fatalf("owner decision request produced no chat reply: %v", err)
	}
	if !strings.Contains(reply.Content, "Akun dan produk") {
		t.Fatalf("owner decision request lost its question: %q", reply.Content)
	}
}

// The initial queue notice is user-facing work state and must never be filtered.
func TestInitialQueueNoticeIsNotAnInternalTransition(t *testing.T) {
	s, _, q := transitionReviewFixture(t)
	if s.isInternalReviewTransition(context.Background(), q) {
		t.Fatal("initial queue notice was misclassified as internal")
	}
}

// Production defect: applying a revise verdict launches the next attempt
// immediately, so by the time the lifecycle classifies the outgoing reply the
// latest attempt has already advanced past the attempt the saved assessment
// belongs to. Classification must follow the review request that produced the
// reply, not the now-current latest attempt.
func TestInternalReviewTransitionAfterNextAttemptLaunched(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	ctx := context.Background()
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.", Explanation: "Cuan menyiapkan verifikasi tambahan pada hasil yang sama.", RemainingWork: "verification", Revision: "Inspect the retained evidence in a separate read-only session.", ManagerAction: "continue", ManagerReason: "An in-scope check remains."})
	_ = s.applyInboxReviewEvaluation(ctx, q, string(raw))
	next := &task.TaskAttempt{ID: "next-attempt-after-verdict", TaskID: d.ID, RunnerID: "fixture", AgentName: q.AgentID, Status: task.AttemptStatusQueued, CreatedAt: time.Now().UTC().Add(time.Hour)}
	if err := s.taskSvc.Store().CreateAttempt(ctx, next); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || current.LatestAttempt == nil || current.LatestAttempt.ID != next.ID {
		t.Fatalf("fixture did not advance the latest attempt: %v %+v", err, current.LatestAttempt)
	}
	if !s.isInternalReviewTransition(ctx, q) {
		t.Fatal("internal transition leaked once the next attempt became latest")
	}
}

// A duplicate review request for a superseded attempt can no longer bind to
// the current attempt; applying it yields only the generic "being reviewed"
// fallback. That fallback is orchestration noise, not a user-facing outcome,
// and must never become a chat bubble.
func TestStaleReviewRequestIsInternalTransition(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	ctx := context.Background()
	next := &task.TaskAttempt{ID: "next-attempt-after-verdict", TaskID: d.ID, RunnerID: "fixture", AgentName: q.AgentID, Status: task.AttemptStatusQueued, CreatedAt: time.Now().UTC().Add(time.Hour)}
	if err := s.taskSvc.Store().CreateAttempt(ctx, next); err != nil {
		t.Fatal(err)
	}
	stale := q
	stale.RequestID = "stale-superseded-review-request"
	if !s.isInternalReviewTransition(ctx, stale) {
		t.Fatal("stale review fallback was misclassified as a user-facing outcome")
	}
}

func TestFailedReviewLaunchNoticeIsNotSuppressed(t *testing.T) {
	if !isFailedReviewLaunchNotice("I could not start the work: missing authorization No new execution was started.") {
		t.Fatal("expected failed launch notice to be detected")
	}
	if !isFailedReviewLaunchNotice("No new execution was started.") {
		t.Fatal("expected no-new-execution notice to be detected")
	}
	if isFailedReviewLaunchNotice("Cuan menyiapkan verifikasi tambahan pada hasil yang sama.") {
		t.Fatal("normal internal transition must not be classified as a failed launch")
	}
}

func TestBlockedOrIdleTaskReviewIsNeverSwallowed(t *testing.T) {
	s, d, q := transitionReviewFixture(t)
	ctx := context.Background()
	raw, _ := json.Marshal(inboxReviewEvaluation{
		Decision:      "revise",
		Finding:       "CLI codex tidak tersedia di lingkungan verifikasi.",
		Explanation:   "Perubahan sudah lulus unit test, tetapi belum diuji pada sesi Codex nyata.",
		RemainingWork: "verification",
		Revision:      "Verify live resume when Codex CLI is available.",
		ManagerAction: "replan",
		ManagerReason: "Needs runtime verification.",
	})
	_ = s.applyInboxReviewEvaluation(ctx, q, string(raw))
	d.Status = task.TaskStatusBlocked
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if s.isInternalReviewTransition(ctx, q) {
		t.Fatal("blocked task explanation must never be swallowed as an internal transition")
	}
}

// seedReviewImage publishes one native-shaped render capture for the attempt and
// returns its attachment id, so the completed report can prove the gallery stays.
func seedReviewImage(t *testing.T, s *Server, d *task.TaskDetailResponse, name string, width, height int) string {
	t.Helper()
	dir := t.TempDir()
	writeTestPNG(t, filepath.Join(dir, name), width, height)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := readTaskArtifacts(root, d.ID, d.LatestAttempt.ID, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishTaskArtifacts(context.Background(), d, "owner", files); err != nil {
		t.Fatal(err)
	}
	images := s.inboxReviewImages(context.Background(), d)
	if len(images) != 1 {
		t.Fatalf("render capture was not registered: %+v", images)
	}
	return images[0].ID
}

func writeTestPNG(t *testing.T, path string, width, height int) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}
