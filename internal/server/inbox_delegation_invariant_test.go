package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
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

func TestInboxStatusQuestionCannotStartOrRetryTask(t *testing.T) {
	for _, existingTask := range []bool{false, true} {
		name := "new_task"
		if existingTask {
			name = "existing_task"
		}
		t.Run(name, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			original := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Bikinkan task untuk audit proyek ini")
			var existing *task.Task
			if existingTask {
				var err error
				existing, err = s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
					SourceRoomID: room, SourceMessageID: original.MessageID,
					ProjectID: "p1", Title: "Existing audit", Instructions: "Audit the project and report evidence.",
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			question := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Kenapa task-nya belum jalan?")
			d := validInvariantDelegation(question)
			if existing != nil {
				d.TaskID = existing.ID
				d.AuthorizationID = original.MessageID
				d.Revision = "Start the already approved audit."
			}
			raw, _ := json.Marshal(d)
			out := s.applyInboxDelegation(ctx, question, "```cuan-delegate\n"+string(raw)+"\n```")
			if !strings.Contains(out, "does not authorize starting or retrying work") {
				t.Fatalf("status question launched or hid the reason: %q", out)
			}
			tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
			if err != nil || len(tasks) != boolInt(existing != nil) {
				t.Fatalf("status question changed task count: count=%d err=%v", len(tasks), err)
			}
			if existing != nil {
				launch, err := s.taskSvc.LatestLaunch(ctx, existing.ID)
				if (err != nil && !errors.Is(err, task.ErrTaskNotFound)) || launch != nil {
					t.Fatalf("status question created a launch: launch=%+v err=%v", launch, err)
				}
			}
		})
	}
}

func TestDirectProjectWorkAuthorizesScopedIndonesianInstructions(t *testing.T) {
	allowed := []string{
		"Di proyek cuan (branch dev), tolong tambahkan fitur kecil baru: ringkasan jumlah token aktif.",
		"Tolong tambahkan tombol copy di halaman profile.",
		"Di branch dev, perbaiki bug login.",
		"Untuk proyek cuan: ubah label status menjadi lebih ringkas.",
		"In project cuan, please add a total field to the API response.",
	}
	for _, prompt := range allowed {
		if !isDirectProjectWork(prompt) {
			t.Errorf("expected direct work authorization for %q", prompt)
		}
	}
	denied := []string{
		"Di proyek cuan, apa status task terakhir?",
		"Kenapa task-nya belum jalan?",
		"Tolong jelaskan progres fitur access token",
		"Di proyek cuan, gimana hasilnya?",
	}
	for _, prompt := range denied {
		if isDirectProjectWork(prompt) {
			t.Errorf("expected status/question prompt to be denied: %q", prompt)
		}
	}
}

func TestApprovalTurnAfterCancelledTaskExplainsCancellation(t *testing.T) {
	// Per b27050c1, applyInboxDelegation no longer guesses execution-approval turns
	// from a free-text wordlist (like "gas") to discard the coordinator's reply.
	// A conversational reply without a cuan-delegate block passes through without
	// reviving or launching the cancelled task.
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	orig := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Bikinkan fitur ringkasan token aktif")
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		SourceRoomID: room, SourceMessageID: orig.MessageID,
		ProjectID: "p1", Title: "Ringkasan jumlah access token aktif", Instructions: "Implement summary.",
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled := task.TaskStatusCancelled
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &cancelled}); err != nil {
		t.Fatal(err)
	}

	replyTurn := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "gas")
	reply := "Oke, mau lanjutkan yang mana?"
	out := s.applyInboxDelegation(ctx, replyTurn, reply)
	if out != reply {
		t.Fatalf("expected conversational reply to pass through without wordlist override, got %q", out)
	}
	refreshed, err := s.taskSvc.Store().GetTask(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Status != task.TaskStatusCancelled {
		t.Fatalf("expected cancelled task to stay cancelled, got %q", refreshed.Status)
	}
	if launch, err := s.taskSvc.LatestLaunch(ctx, created.ID); err != nil || launch != nil {
		t.Fatalf("expected no launch for cancelled task on free-text reply, got launch=%+v err=%v", launch, err)
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func TestAmbiguousLaunchRecoveryRequiresExecutionApproval(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		userMessage string
		reason      string
		want        bool
	}{
		{"concurrent_approved", "Gas", task.ConcurrentTaskLaunchError, true},
		{"concurrent_status_question", "Kenapa task-nya belum jalan?", task.ConcurrentTaskLaunchError, false},
		{"session_starting_approved", "Gas", task.SessionStartingLaunchError, true},
		{"session_starting_status_question", "Kenapa task-nya belum jalan?", task.SessionStartingLaunchError, false},
		{"stranded_blocked_approved", "Gas", task.StrandedBlockedLaunchError, true},
		{"stranded_blocked_status_question", "Kenapa task-nya belum jalan?", task.StrandedBlockedLaunchError, false},
		{"unconfirmed_approved", "Gas", task.UnconfirmedExecutionLaunchError, true},
		{"unconfirmed_status_question", "Kenapa task-nya belum jalan?", task.UnconfirmedExecutionLaunchError, false},
		{"authorization_unrecorded_approved", "Gas", task.TaskAuthorizationRecordLaunchError, true},
		{"authorization_unrecorded_status_question", "Kenapa task-nya belum jalan?", task.TaskAuthorizationRecordLaunchError, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, scenario.userMessage)
			now := time.Now().UTC()
			item := &task.Task{
				ID: "task_concurrent_launch_" + scenario.name, ProjectID: "p1", SourceRoomID: room,
				SourceMessageID: q.MessageID, Title: "Original approved work", Instructions: "Complete the requested work and verify it.",
				Status: task.TaskStatusBlocked, CreatedAt: now, UpdatedAt: now,
			}
			if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			launch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
				TaskID: item.ID, ProjectID: item.ProjectID, RequestID: "source-run-" + scenario.name,
				OwnerID: ownerID, RoomID: room, SourceRequestID: q.RequestID, AgentID: "agent_cuan",
				InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now,
				AvailableAt: now, ExpiresAt: now.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := s.taskSvc.ClaimLaunch(ctx, time.Now().UTC(), "fixture-launch-worker", launch.ID)
			if err != nil || claimed == nil {
				t.Fatal("could not claim fixture launch", claimed, err)
			}
			if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", time.Now().UTC(), scenario.reason); err != nil {
				t.Fatal(err)
			}
			stopped, err := s.taskSvc.LatestLaunch(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.recoverUnstartedInboxTask(ctx, detail, *stopped); got != scenario.want {
				t.Fatalf("recovery=%v, want %v", got, scenario.want)
			}
		})
	}
}

func TestDuplicateTaskLaunchReportsExistingDurableLaunch(t *testing.T) {
	for _, state := range []string{"queued", "claimed", "started"} {
		t.Run(state, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			now := time.Now().UTC()
			item := &task.Task{ID: "task_duplicate_launch_" + state, ProjectID: "p1", Title: "Bound task", Instructions: "Run the approved work.", Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now}
			if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			launch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
				TaskID: item.ID, ProjectID: item.ProjectID, RequestID: "request-" + state,
				OwnerID: ownerID, RoomID: room, SourceRequestID: "approved-request", AgentID: "agent_cuan",
				InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now,
				AvailableAt: now, ExpiresAt: now.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			if state != "queued" {
				claimed, claimErr := s.taskSvc.ClaimLaunch(ctx, time.Now().UTC(), "fixture-launch-worker", launch.ID)
				if claimErr != nil || claimed == nil {
					t.Fatal("could not claim fixture launch", claimed, claimErr)
				}
				if state == "started" {
					if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", time.Now().UTC(), ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			w := httptest.NewRecorder()
			if !s.respondExistingTaskLaunch(w, ctx, item.ID, ownerID) || w.Code != 202 {
				t.Fatalf("existing %s launch was not reused: %d %s", state, w.Code, w.Body.String())
			}
			var response map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response["status"] != state || response["task_id"] != item.ID || response["launch_id"] != launch.ID || response["reused"] != true {
				t.Fatalf("incorrect existing launch receipt: %#v %v", response, err)
			}
		})
	}
}

func TestDuplicateTaskLaunchRecoversApprovedStrandedBlockedLaunch(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")
	now := time.Now().UTC()
	item := &task.Task{
		ID: "task_stranded_launch", ProjectID: "p1", SourceRoomID: room,
		SourceMessageID: q.MessageID, Title: "Approved work", Instructions: "Complete and verify the approved work.",
		Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	launch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: item.ID, ProjectID: item.ProjectID, RequestID: "request-stranded-launch",
		OwnerID: ownerID, RoomID: room, SourceRequestID: q.RequestID, AgentID: "agent_cuan",
		InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now,
		AvailableAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "fixture-launch-worker", launch.ID)
	if err != nil || claimed == nil {
		t.Fatal("could not claim fixture launch", claimed, err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", now, task.StrandedBlockedLaunchError); err != nil {
		t.Fatal(err)
	}
	blocked, err := s.taskSvc.Store().GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	blocked.Status = task.TaskStatusBlocked
	if err := s.taskSvc.Store().UpdateTask(ctx, blocked); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	if !s.respondExistingTaskLaunch(w, ctx, item.ID, ownerID) || w.Code != 202 {
		t.Fatalf("approved stranded launch was not recovered: %d %s", w.Code, w.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response["status"] != "queued" || response["launch_id"] != launch.ID || response["reused"] != true {
		t.Fatalf("duplicate request did not acknowledge the recovered launch: %#v %v", response, err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil || current.Status != task.TaskStatusQueued || len(current.Attempts) != 0 {
		t.Fatalf("recovery must queue the existing task without starting an attempt: status=%s attempts=%d err=%v", current.Status, len(current.Attempts), err)
	}
	latest, err := s.taskSvc.LatestLaunch(ctx, item.ID)
	if err != nil || latest.ID != launch.ID || latest.State != "queued" {
		t.Fatalf("recovery replaced or lost the approved launch: launch=%+v err=%v", latest, err)
	}
	activities, err := s.taskSvc.Store().ListActivities(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	recoveries := 0
	for _, activity := range activities {
		if activity.ActivityType == "execution_recovery" {
			recoveries++
		}
	}
	if recoveries != 1 {
		t.Fatalf("expected one auditable launch recovery, got %d", recoveries)
	}
}

func TestStartAuthorizedLaunchRecoversStoppedApprovedLaunch(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		reason string
	}{
		{name: "concurrent launch", reason: task.ConcurrentTaskLaunchError},
		{name: "session starting", reason: task.SessionStartingLaunchError},
		{name: "authorization unrecorded", reason: task.TaskAuthorizationRecordLaunchError},
		{name: "unconfirmed execution", reason: task.UnconfirmedExecutionLaunchError},
		{name: "stranded blocked launch", reason: task.StrandedBlockedLaunchError},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")
			now := time.Now().UTC()
			item := &task.Task{
				ID: "task_direct_stopped_launch", ProjectID: "p1", SourceRoomID: room,
				SourceMessageID: q.MessageID, Title: "Approved work", Instructions: "Complete and verify the approved work.",
				Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now,
			}
			if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			launch, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
				TaskID: item.ID, ProjectID: item.ProjectID, RequestID: q.RequestID,
				OwnerID: ownerID, RoomID: room, SourceRequestID: q.RequestID, AgentID: q.AgentID,
				InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now,
				AvailableAt: now, ExpiresAt: now.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "fixture-launch-worker", launch.ID)
			if err != nil || claimed == nil {
				t.Fatal("could not claim fixture launch", claimed, err)
			}
			if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", now, scenario.reason); err != nil {
				t.Fatal(err)
			}
			blocked, err := s.taskSvc.Store().GetTask(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			blocked.Status = task.TaskStatusBlocked
			if err := s.taskSvc.Store().UpdateTask(ctx, blocked); err != nil {
				t.Fatal(err)
			}
			// Keep another approved project task active so this test observes the
			// repaired launch in the durable queue without starting a real runner.
			busy := &task.Task{ID: "task_active_lane", ProjectID: "p1", Title: "Active work", Instructions: "Keep this lane busy.", Status: task.TaskStatusDoing, CreatedAt: now, UpdatedAt: now}
			if err := s.taskSvc.Store().CreateTask(ctx, busy); err != nil {
				t.Fatal(err)
			}
			if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "attempt_active_lane", TaskID: busy.ID, RunnerID: "fixture", AgentName: "agent_cuan", Status: task.AttemptStatusRunning, CreatedAt: now}); err != nil {
				t.Fatal(err)
			}

			detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			out := s.startAuthorizedLaunch(ctx, q, detail, q.RequestID, q.RequestID, "")
			if !strings.Contains(out, "Pekerjaan masuk dalam antrean") && !strings.Contains(out, "queued waiting for the active project task") {
				t.Fatalf("stopped approved launch was not resumed into the queue: %q", out)
			}
			current, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
			if err != nil || current.Status != task.TaskStatusQueued || len(current.Attempts) != 0 {
				t.Fatalf("recovery must retain the same task without starting an attempt: status=%s attempts=%d err=%v", current.Status, len(current.Attempts), err)
			}
			latest, err := s.taskSvc.LatestLaunch(ctx, item.ID)
			if err != nil || latest.ID != launch.ID || latest.State != "queued" {
				t.Fatalf("recovery replaced or lost the approved launch: launch=%+v err=%v", latest, err)
			}
		})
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
	if !strings.Contains(out, "fixture task storage offline") {
		t.Fatalf("the real persistence cause must reach the owner, not be swallowed: %q", out)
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

// Selecting a prompt-choice chip sends the option label verbatim as the owner
// message. That exact match against the stored choice card must be recognized
// deterministically so the lifecycle can repair a claim-without-action reply
// instead of telling the owner to resend an approval already given.
func TestInboxSelectedPromptChoiceMatchesStoredChipLabel(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	choices := InboxPromptChoices{
		Question:   "Mau yang mana?",
		Options:    []InboxPromptOption{{ID: "hapus", Label: "Hapus seluruh section Ekosistem", Variant: "primary"}, {ID: "biarkan", Label: "Biarkan saja"}},
		AllowOther: true,
	}
	raw, _ := json.Marshal(choices)
	seedAgent := func(content string) {
		t.Helper()
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     room,
			AuthorID:   "agent_lifecycle",
			AuthorType: "agent",
			Content:    content,
			CreatedAt:  time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedAgent("Section itu duplikat dengan logo di hero. Mau yang mana?\n```cuan-prompt\n" + string(raw) + "\n```")

	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Hapus seluruh section Ekosistem")
	label, selected := s.inboxSelectedPromptChoice(ctx, q)
	if !selected || label != "Hapus seluruh section Ekosistem" {
		t.Fatalf("chip selection not recognized: label=%q selected=%v", label, selected)
	}

	other := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "oke")
	if _, selected := s.inboxSelectedPromptChoice(ctx, other); selected {
		t.Fatal("ordinary acknowledgement misread as a chip selection")
	}

	// Once a plain agent reply intervenes, the older card no longer counts.
	seedAgent("Siap, ane catat.")
	stale := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Hapus seluruh section Ekosistem")
	if _, selected := s.inboxSelectedPromptChoice(ctx, stale); selected {
		t.Fatal("stale choice card recognized after an intervening agent reply")
	}
}

// PR #78 reproduction: the same delegation claim riding alongside another
// action fence (here a prompt-choice card) must not slip past the invariant
// just because the reply carries some other application action. No task is
// stored for this turn (there is no cuan-delegate block), so the claim may
// never reach the owner.
func TestInboxDelegationClaimWithPromptChoiceDoesNotLeak(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	choices, _ := json.Marshal(InboxPromptChoices{
		Question:   "Lanjut yang mana?",
		Options:    []InboxPromptOption{{ID: "a", Label: "Opsi A"}},
		AllowOther: true,
	})
	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.\n```cuan-prompt\n"+string(choices)+"\n```")
	if strings.Contains(out, "lempar") {
		t.Fatalf("delegation claim without a stored task leaked beside a prompt-choice fence: %q", out)
	}
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("expected an honest failure, got %q", out)
	}
	if tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room}); err != nil || len(tasks) != 0 {
		t.Fatalf("no task should exist after a rejected claim, got %d err=%v", len(tasks), err)
	}
}

// PR #78 reproduction at the lifecycle dispatch boundary: a reply claiming
// delegation while carrying a different action (project creation) was
// dispatched to that action's handler and never reached the delegation
// invariant at all, so the claim shipped next to the project's success line
// with no task behind it.
func TestInboxReplyActionsClaimWithProjectActionDoesNotLeak(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	out := s.applyInboxReplyActions(ctx, q, "Siap, ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.\n```cuan-project\n{\"action\":\"create\",\"name\":\"Proyek Claim\"}\n```", nil)
	if strings.Contains(out, "lempar") {
		t.Fatalf("delegation claim without a stored task leaked through project dispatch: %q", out)
	}
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("expected an honest failure, got %q", out)
	}
	if tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room}); err != nil || len(tasks) != 0 {
		t.Fatalf("no task should exist after a rejected claim, got %d err=%v", len(tasks), err)
	}
}

// A delegation claim riding beside a *valid* cuan-delegate block and yet
// another action fence must still be backed by a stored task: priority
// dispatch must not let the other action's handler ship the claim while the
// delegation instruction is silently dropped with zero tasks stored.
func TestInboxReplyActionsDelegationClaimWithProjectPersistsTask(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	raw, _ := json.Marshal(validInvariantDelegation(q))
	content := "Siap, ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.\n```cuan-delegate\n" + string(raw) + "\n```\n```cuan-project\n{\"action\":\"create\",\"name\":\"Proyek Claim\"}\n```"
	out := s.applyInboxReplyActions(ctx, q, content, nil)
	if strings.Contains(out, "could not start the work") {
		t.Fatalf("valid delegation beside a project action was rejected: %s", out)
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: room})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("delegating repair must store exactly one task, got %d (out=%q)", len(tasks), out)
	}
	if tasks[0].SourceMessageID != q.MessageID {
		t.Fatalf("task must be bound to the owner approval, got %q", tasks[0].SourceMessageID)
	}
	if !strings.Contains(out, "/tasks/"+tasks[0].ID) {
		t.Fatalf("claim may only ship naming the stored, openable task: %q", out)
	}
	if strings.Contains(out, "```cuan-") {
		t.Fatalf("raw machine-action fence leaked to the owner: %q", out)
	}
}

// The same delegate+other-action shape must fail honestly (with the real
// persistence cause) when the task cannot be stored: the other action's
// handler must not ship the delegation claim with zero tasks stored.
func TestInboxReplyActionsDelegationClaimWithProjectPersistenceFailure(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	base := task.NewMemoryStore()
	s.taskSvc = task.NewService(failingCreateTaskStore{Store: base}, nil)

	raw, _ := json.Marshal(validInvariantDelegation(q))
	content := "Siap, ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.\n```cuan-delegate\n" + string(raw) + "\n```\n```cuan-project\n{\"action\":\"create\",\"name\":\"Proyek Claim\"}\n```"
	out := s.applyInboxReplyActions(ctx, q, content, nil)
	if strings.Contains(out, "lempar") {
		t.Fatalf("delegation claim without a stored task leaked through project dispatch: %q", out)
	}
	if !strings.Contains(out, "could not start the work") || !strings.Contains(out, "fixture task storage offline") {
		t.Fatalf("expected an honest failure carrying the real cause, got %q", out)
	}
	if tasks, err := base.ListTasks(ctx, task.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("storage failure must not fabricate a task, got %d tasks err=%v", len(tasks), err)
	}
}

// A claim without any application action is exactly the shape the lifecycle
// repair must intercept before the invariant turns it into a resend request.
func TestInboxNeedsDelegationRepair(t *testing.T) {
	if !inboxNeedsDelegationRepair("Siap, ane lempar ke tim dev sekarang, task-nya langsung masuk antrean.") {
		t.Fatal("delegation claim without an action must need repair")
	}
	withAction := "Siap.\n```cuan-delegate\n{\"title\":\"x\"}\n```"
	if inboxNeedsDelegationRepair(withAction) {
		t.Fatal("reply carrying a delegation action must not need repair")
	}
	if !inboxNeedsDelegationRepair("Siap, ane lempar ke tim dev sekarang.\n```cuan-prompt\n{\"question\":\"x\"}\n```") {
		t.Fatal("delegation claim beside another action fence must still need repair")
	}
	if inboxNeedsDelegationRepair("Section itu bisa dihapus karena logonya sudah ada di hero.") {
		t.Fatal("ordinary discussion must not need repair")
	}
	if inboxNeedsDelegationRepair("") {
		t.Fatal("empty reply must not need repair")
	}
}
