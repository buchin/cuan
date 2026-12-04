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
