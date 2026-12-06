package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func inboxInvariantFixture(t *testing.T) (*Server, context.Context, string, string) {
	t.Helper()
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "p1", Name: "Project One"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	roomID := db.GenerateUUID()
	now := time.Now().UTC()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "p1", Title: "Invariant room", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return s, ctx, roomID, owner.ID
}

func acceptInboxInvariantMessage(t *testing.T, s *Server, ctx context.Context, roomID, ownerID, text string) db.InboxRequest {
	t.Helper()
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	msg := &db.ProjectMessage{ID: q.MessageID, RoomID: roomID, AuthorType: "user", Content: text, CreatedAt: now}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, msg); err != nil {
		t.Fatal(err)
	}
	return q
}

func validInvariantDelegation(q db.InboxRequest) inboxDelegation {
	return inboxDelegation{
		Title:           "Delegated approval",
		Description:     "Implement the approved scope and report verification evidence.",
		ProjectID:       "p1",
		AuthorizationID: q.MessageID,
	}
}

// A coordinator reply that claims delegation without a stored task must never
// reach the owner as a success message. The owner message is an explicit
// approval, so the application owns the truth here, not the model wording.
func TestInboxDelegationApprovalWithoutActionNeverClaimsSuccess(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…")
	if strings.Contains(out, "lempar") {
		t.Fatalf("delegation claim without a stored task leaked to the owner: %q", out)
	}
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("expected an honest failure, got %q", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("no task should exist after a rejected claim, got %d", len(tasks))
	}
}

// The approved path must persist the task before any success claim is delivered.
func TestInboxDelegationApprovalPersistsTask(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	raw, _ := json.Marshal(validInvariantDelegation(q))
	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "could not start the work") {
		t.Fatalf("valid delegation was rejected: %s", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected one stored task, got %d", len(tasks))
	}
	if tasks[0].SourceMessageID != q.MessageID {
		t.Fatalf("task must be bound to the owner approval, got %q", tasks[0].SourceMessageID)
	}
}

type failingCreateTaskStore struct {
	task.Store
}

func (failingCreateTaskStore) CreateTask(context.Context, *task.Task) error {
	return errors.New("fixture task storage offline")
}

// When task persistence fails, the owner must not receive a success reply.
func TestInboxDelegationPersistenceFailureDoesNotReportSuccess(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	base := task.NewMemoryStore()
	s.taskSvc = task.NewService(failingCreateTaskStore{Store: base}, nil)

	raw, _ := json.Marshal(validInvariantDelegation(q))
	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "lempar") || strings.Contains(out, "berhasil") {
		t.Fatalf("success claim sent despite persistence failure: %q", out)
	}
	if !strings.Contains(out, "could not start the work") || !strings.Contains(out, "could not be saved") {
		t.Fatalf("expected an actionable persistence failure, got %q", out)
	}
	if tasks, err := base.ListTasks(ctx, task.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("storage failure must not fabricate a task, got %d tasks err=%v", len(tasks), err)
	}
}

// A busy project lane must queue the approved task, never swallow it.
func TestInboxDelegationBusyLaneStillRecordsQueuedTask(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	active, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Active work", Instructions: "Active project work", ProjectID: "p1", Status: task.TaskStatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, active.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, active.ID, "owner", task.CreateAttemptRequest{RunnerID: "fixture", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}

	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")
	raw, _ := json.Marshal(validInvariantDelegation(q))
	out := s.applyInboxDelegation(ctx, q, "```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "could not start the work") {
		t.Fatalf("busy lane must queue the task, not fail: %s", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("busy lane swallowed the approved task, got %d", len(tasks))
	}
	if tasks[0].Status != task.TaskStatusQueued {
		t.Fatalf("busy lane task must be recorded as queued, got %q", tasks[0].Status)
	}
}

// A plain execution order outside the approval phrase list must not be a hole:
// the reply claim is rejected because no task is bound to the owner message.
func TestInboxDelegationOrderWithoutPhraseListNeverClaimsSuccess(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Kerjakan sekarang sesuai rencana tadi ya")

	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…")
	if strings.Contains(out, "lempar") {
		t.Fatalf("delegation claim without a stored task leaked to the owner: %q", out)
	}
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("expected an honest failure, got %q", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("no task should exist after a rejected claim, got %d", len(tasks))
	}
}

// The invariant is about stored state, not the owner's wording: when a task is
// genuinely bound to the message, ordinary prose is not suppressed.
func TestInboxDelegationClaimBackedByStoredTaskIsDelivered(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Kerjakan sekarang sesuai rencana tadi ya")
	if _, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, q.MessageID, task.CreateTaskRequest{
		SourceRoomID: room,
		ProjectID:    "p1",
		Title:        "Backed work",
		Instructions: "Cuan managed delegation v1.\nImplement the approved scope.",
	}); err != nil {
		t.Fatal(err)
	}

	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…")
	if !strings.Contains(out, "lempar ke tim dev") {
		t.Fatalf("a claim backed by a stored task must still be delivered, got %q", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected the existing stored task to be reused, got %d", len(tasks))
	}
}

// The invariant is about stored state, not the model's phrasing. A delegation
// claim expressed with wording outside any memorized sentence must be judged by
// the same rule: no task was stored for this turn, so the claim cannot ship.
func TestInboxDelegationClaimParaphrasesNeverShipWithoutStoredTask(t *testing.T) {
	for _, claim := range []string{
		"Sudah ane serahkan ke tim dev.",
		"Sudah ane assign ke tim dev.",
		"Oke, sudah ane teruskan ke tim dev ya, tunggu kabar.",
		"Aman, tim dev sudah mulai kerjakan sekarang.",
		"Siap, ane lempar ke tim dev sekarang: cek dulu filternya.",
	} {
		t.Run(claim, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Kerjakan sekarang sesuai rencana tadi ya")

			out := s.applyInboxDelegation(ctx, q, claim)
			if !strings.Contains(out, "could not start the work") {
				t.Fatalf("unbacked delegation claim shipped to the owner: %q", out)
			}
			for _, leaked := range []string{"tim dev", "tim operasi", "serahkan", "assign", "teruskan"} {
				if strings.Contains(strings.ToLower(out), leaked) && !strings.Contains(strings.ToLower(out), "no task was stored") {
					t.Fatalf("claim wording %q leaked in failure reply %q", leaked, out)
				}
			}
			tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
			if err != nil {
				t.Fatal(err)
			}
			if len(tasks) != 0 {
				t.Fatalf("no task may exist after a rejected claim, got %d", len(tasks))
			}
		})
	}
}

// A persisted plan approval is the structural authorization. When it exists but
// no task was stored, the turn failed regardless of how the reply is worded.
func TestInboxDelegationRecordedApprovalWithoutStoredTaskFails(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	approval, _ := json.Marshal(attachmentMessage{Text: "Approved: Inbox tab row", Approval: &approvedInboxPlan{
		MessageID: db.GenerateUUID(),
		Plan:      inboxApprovalPlan{Title: "Inbox tab row", Description: "Remove the Semua filter from the Inbox tab row.", ProjectID: "p1"},
	}})
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, attachmentEnvelope+string(approval))

	out := s.applyInboxDelegation(ctx, q, "Baik, saya mulai kerjakan sekarang.")
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("a recorded approval with no stored task must fail, got %q", out)
	}
}

// Ordinary conversation must not be mistaken for a delegation claim: offers,
// questions, negations and future intentions are not assertions of handoff.
func TestInboxDelegationConversationIsNotTreatedAsClaim(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Rencana ini sudah oke?")
	for _, reply := range []string{
		"Halo! Ada yang bisa saya bantu?",
		"Mau ane lempar ke tim dev sekarang?",
		"Belum ane serahkan ke tim dev, nunggu konfirmasi ente.",
		"Kalau setuju, nanti ane assign ke tim dev.",
		"Pekerjaan sebelumnya sudah selesai dan tidak ada yang perlu dikerjakan lagi.",
	} {
		out := s.applyInboxDelegation(ctx, q, reply)
		if strings.Contains(out, "could not start the work") {
			t.Fatalf("conversation wrongly rejected: %q -> %q", reply, out)
		}
	}
}

// The transport-recovery path must apply the same assertion grammar, so a
// paraphrase salvaged from an invalid envelope cannot claim delegation.
func TestCoordinatorRecoveryRejectsUnlistedDelegationClaim(t *testing.T) {
	for _, reply := range []string{
		"Sudah ane serahkan ke tim dev.",
		"Sudah ane assign ke tim dev.",
		"Aman, tim dev sudah mulai kerjakan sekarang.",
	} {
		if out, failure := recoverCoordinatorReply(reply, false); out != "" || failure == "" {
			t.Fatalf("recovery shipped unbacked claim %q: out=%q failure=%q", reply, out, failure)
		}
	}
}

// The claim detector is a grammar over verb roots and actors, not a set of
// memorized sentences, so inflections and paraphrases the application has never
// stored must still be recognized. It only signals detection; stored state still
// decides whether the claim is real.
func TestInboxReplyClaimsDelegationGrammar(t *testing.T) {
	claims := []string{
		"Siap, ane lempar ke tim dev sekarang…",
		"Sudah ane serahkan ke tim dev.",
		"Sudah ane assign ke tim dev.",
		"Oke, sudah ane teruskan ke tim dev ya, tunggu kabar.",
		"Aman, tim dev sudah mulai kerjakan sekarang.",
		"Sudah didelegasikan ke tim developer.",
		"Tim operasi lagi garap sekarang.",
		"Sudah dialihkan ke tim operasi.",
		"Task sudah dibuat, tinggal nunggu runner.",
		"Ane buat task-nya sekarang ya.",
		"The task has been created and the team is on it.",
		"I've delegated this to the engineering team.",
		"Work is handed off to the runner.",
	}
	for _, reply := range claims {
		if !inboxReplyClaimsDelegation(reply) {
			t.Errorf("paraphrased claim not detected: %q", reply)
		}
	}
	conversation := []string{
		"Halo! Ada yang bisa saya bantu?",
		"Mau ane lempar ke tim dev sekarang?",
		"Belum ane serahkan ke tim dev, nunggu konfirmasi ente.",
		"Kalau setuju, nanti ane assign ke tim dev.",
		"Pekerjaan sebelumnya sudah selesai dan tidak ada yang perlu dikerjakan lagi.",
		"Tim dev biasanya butuh dua hari untuk tugas seperti ini.",
		"Rencananya tim dev akan mulai besok.",
		"Apakah task ini perlu dibuatkan sekarang?",
		"Saya tidak bisa lempar ini ke tim dev tanpa persetujuan.",
		"Fitur ini sedang dalam perencanaan.",
	}
	for _, reply := range conversation {
		if inboxReplyClaimsDelegation(reply) {
			t.Errorf("conversation wrongly flagged as claim: %q", reply)
		}
	}
}

// Asking about delegation is a question, not a claim, and must not be turned
// into a failure response.
func TestInboxDelegationQuestionIsNotTreatedAsClaim(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Rencana ini sudah oke?")

	out := s.applyInboxDelegation(ctx, q, "Mau ane lempar ke tim dev sekarang?")
	if strings.Contains(out, "could not start the work") {
		t.Fatalf("a delegation question must not become a failure, got %q", out)
	}
	if !strings.Contains(out, "Mau ane lempar") {
		t.Fatalf("the question must be delivered unchanged, got %q", out)
	}
}
