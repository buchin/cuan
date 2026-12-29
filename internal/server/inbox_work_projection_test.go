package server

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxWorkProjectionPreservesConversation(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Work", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Approved scope"})
	if err != nil {
		t.Fatal(err)
	}
	a := &task.TaskAttempt{ID: "attempt", TaskID: created.ID, RunnerID: "runner", Status: task.AttemptStatusSucceeded, AttemptNumber: 1, CreatedAt: now}
	if err = s.taskSvc.Store().CreateAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	input := db.ProjectMessage{ID: "input", RoomID: "room", AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review the current result [/tasks/" + created.ID + "]", CreatedAt: now, UpdatedAt: now}
	request := db.InboxRequest{RequestID: "request", OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: input.ID, ReplyID: "review-reply", PayloadHash: "hash", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err = s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, request, &input); err != nil {
		t.Fatal(err)
	}
	original := []db.ProjectMessage{
		input,
		{ID: "review-reply", RoomID: "room", AuthorType: "agent", Content: "Still checking saved work."},
		{ID: delegationMessageID("task-delivery:" + a.ID), RoomID: "room", AuthorType: "agent", ReplyToID: &created.SourceMessageID, Content: "Files from this work session"},
		{ID: "ordinary", RoomID: "room", AuthorType: "agent", Content: "Why the work needs these changes. [View work](/tasks/" + created.ID + ")"},
		{ID: "user", RoomID: "room", AuthorType: "user", Content: "[View work](/tasks/" + created.ID + ")"},
		{ID: "fake-files", RoomID: "room", AuthorType: "agent", ReplyToID: &created.SourceMessageID, Content: "Files from this work session"},
	}
	projection := s.inboxWorkUpdates(ctx, "room", original)
	if len(projection) != 2 || projection["review-reply"].Kind != "progress" || projection[original[2].ID].Kind != "files" {
		t.Fatal("wrong native work projection", projection)
	}
	for _, id := range []string{"ordinary", "user", "fake-files"} {
		if projection[id] != nil {
			t.Fatal("ordinary speech classified as background", id)
		}
	}
	if len(s.inboxWorkUpdates(ctx, "other-room", original)) != 0 {
		t.Fatal("foreign room work was exposed")
	}
	original[2].ReplyToID = nil
	if s.inboxWorkUpdates(ctx, "room", original)[original[2].ID] != nil {
		t.Fatal("unbound attachment hidden")
	}
	created.Status = task.TaskStatusDone
	if err = s.taskSvc.Store().UpdateTask(ctx, created); err != nil {
		t.Fatal(err)
	}

	if s.inboxWorkUpdates(ctx, "room", original)["review-reply"].Kind != "result" {
		t.Fatal("final outcome hidden")
	}
	// Projection must not rewrite source messages or weaken task acceptance.
	if original[1].Content != "Still checking saved work." {
		t.Fatal("history rewritten")
	}
}

func TestInboxWorkProjectionNativeLaunchNotices(t *testing.T) {
	for _, test := range []struct {
		name, reason         string
		continuation, hidden bool
	}{
		{"unresolved stale", staleInspectionLaunchReason, false, false},
		{"superseded inspection", staleInspectionLaunchReason, true, true},
		{"publication preparation", task.InspectionPublicationPreparationError, true, true},
		{"snapshot preparation", task.InspectionSnapshotPreparationError, true, true},
		{"legacy snapshot preparation", task.InspectionLegacySnapshotPreparationError, true, true},
		{"scope preparation", task.InspectionScopePreparationError, true, true},
		{"replaced recovery", supersededRecoveryLaunchReason, true, true},
		{"authorization failure", "The original user authorization is unavailable or cancelled.", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, _, _ := inboxFixture(t)
			ctx := context.Background()
			now := time.Now().UTC()
			d, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Work", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Scope"})
			if err != nil {
				t.Fatal(err)
			}
			store := s.taskSvc.Store().(task.LaunchStore)
			job := task.TaskLaunch{TaskID: d.ID, ProjectID: "project", RequestID: "inspection", OwnerID: "owner", RoomID: "room", SourceRequestID: "source-request", AgentID: "agent", InstructionsHash: "scope", CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)}
			saved, err := store.SaveLaunch(ctx, job)
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := store.ClaimLaunch(ctx, now, "worker")
			if err != nil || claimed == nil {
				t.Fatal(claimed, err)
			}
			if err = store.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", now, test.reason); err != nil {
				t.Fatal(err)
			}
			if test.continuation {
				job.RequestID = "continuation"
				job.CreatedAt = now.Add(time.Second)
				job.AvailableAt = job.CreatedAt
				if _, err = store.SaveLaunch(ctx, job); err != nil {
					t.Fatal(err)
				}
			}
			notice := db.ProjectMessage{ID: delegationMessageID(saved.RequestID + ":notice"), RoomID: "room", AuthorType: "system", Content: "Checking work"}
			outcome := db.ProjectMessage{ID: delegationMessageID("launch-outcome:" + saved.ID + ":stopped"), RoomID: "room", AuthorType: "agent", Content: test.reason}
			detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			s.projectInboxLaunchDiagnostics(ctx, detail)
			foundDiagnostic := false
			for _, a := range detail.Activities {
				if a.ID == "launch:"+saved.ID && strings.Contains(a.Message, test.reason) {
					foundDiagnostic = true
				}
			}
			if !foundDiagnostic {
				t.Fatal("launch evidence missing from Detail")
			}
			savedActivities, _ := s.taskSvc.Store().ListActivities(ctx, d.ID)
			for _, a := range savedActivities {
				if a.ActivityType == "launch_diagnostic" {
					t.Fatal("projection mutated history")
				}
			}
			ordinary := db.ProjectMessage{ID: "ordinary", RoomID: "room", AuthorType: "agent", Content: test.reason}
			got := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{notice, outcome, ordinary})
			if got[notice.ID] == nil || got[notice.ID].TaskID != d.ID {
				t.Fatal("native notice not projected without attempt", got)
			}
			if (got[outcome.ID] != nil) != test.hidden {
				t.Fatal("failure visibility", got, test)
			}
			if got[ordinary.ID] != nil {
				t.Fatal("ordinary speech hidden")
			}
			notice.AuthorType = "user"
			if s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{notice})[notice.ID] != nil {
				t.Fatal("user speech hidden")
			}
			if len(s.inboxWorkUpdates(ctx, "other-room", []db.ProjectMessage{outcome})) != 0 {
				t.Fatal("cross-room projection")
			}
		})
	}
}

func TestInboxLaunchProjectionPostgres(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) {
		s, _, _, child, _ := phaseLineageFixture(t, database)
		refs, err := s.taskSvc.Store().(task.InboxLaunchRefStore).InboxLaunchRefs(context.Background(), child.SourceRoomID)
		if err != nil || len(refs) == 0 {
			t.Fatal(refs, err)
		}
		found := false
		for _, ref := range refs {
			if ref.TaskID == child.ID {
				found = true
				if ref.ID == "" || ref.RequestID == "" || ref.SourceRequestID == "" || ref.CreatedAt.IsZero() {
					t.Fatal("incomplete ref", ref)
				}
			}
		}
		if !found {
			t.Fatal("missing child launch")
		}
		other, err := s.taskSvc.Store().(task.InboxLaunchRefStore).InboxLaunchRefs(context.Background(), "11111111-1111-4111-8111-111111111111")
		if err != nil || len(other) != 0 {
			t.Fatal("foreign room", other, err)
		}
	})
}

func TestInboxLaunchFailureIsSupersededAfterSuccessfulRetry(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	item, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title: "Approved work", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Complete the approved work.",
	})
	if err != nil {
		t.Fatal(err)
	}
	store := s.taskSvc.Store().(task.LaunchStore)
	launch, err := store.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: item.ID, ProjectID: "project", RequestID: "first-request", OwnerID: "owner", RoomID: "room",
		SourceRequestID: "owner-approval", AgentID: "agent", InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	input := db.ProjectMessage{ID: "launch-input", RoomID: "room", AuthorType: "user", Content: "Start the approved work.", CreatedAt: now}
	directReply := db.ProjectMessage{ID: "launch-reply", RoomID: "room", AuthorType: "agent", Content: "The task launch is already being handled. Check the existing task run before trying again.", CreatedAt: now}
	request := db.InboxRequest{RequestID: launch.RequestID, OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: input.ID, ReplyID: directReply.ID, PayloadHash: "launch-reply-hash", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err = repo.AcceptInboxRequest(ctx, request, &input); err != nil {
		t.Fatal(err)
	}
	if err = repo.FinishInboxRequest(ctx, request, &directReply); err != nil {
		t.Fatal(err)
	}
	sourceInput := db.ProjectMessage{ID: item.SourceMessageID, RoomID: "room", AuthorType: "user", Content: "Original approved request.", CreatedAt: now}
	sourceReply := db.ProjectMessage{ID: "source-launch-reply", RoomID: "room", AuthorType: "agent", Content: "Execution could not be confirmed. [View work](/projects/project/tasks/" + item.ID + ")", CreatedAt: now}
	sourceRequest := db.InboxRequest{RequestID: "source-chat-request", OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: item.SourceMessageID, ReplyID: sourceReply.ID, PayloadHash: "source-reply-hash", State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err = repo.AcceptInboxRequest(ctx, sourceRequest, &sourceInput); err != nil {
		t.Fatal(err)
	}
	if err = repo.FinishInboxRequest(ctx, sourceRequest, &sourceReply); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimLaunch(ctx, now, "first-worker", launch.ID)
	if err != nil || claimed == nil {
		t.Fatal("could not claim failed launch", claimed, err)
	}
	if err := store.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", now, task.ConcurrentTaskLaunchError); err != nil {
		t.Fatal(err)
	}
	ref := task.InboxLaunchRef{ID: launch.ID, TaskID: item.ID, RequestID: launch.RequestID, State: "stopped", SafeError: task.ConcurrentTaskLaunchError, CreatedAt: now}
	initial, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !launchFailureSupersededByAttempt(ref, initial) {
		// With no later attempt, the launch failure is still current and visible.
		if initial.LatestAttempt != nil {
			t.Fatal("unexpected attempt before retry")
		}
	} else {
		t.Fatal("unresolved launch failure was treated as superseded")
	}
	outcome := db.ProjectMessage{ID: delegationMessageID("launch-outcome:" + launch.ID + ":stopped"), RoomID: "room", AuthorType: "agent", Content: task.ConcurrentTaskLaunchError}
	if projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{outcome}); projected[outcome.ID] != nil {
		t.Fatal("current launch failure was hidden before a replacement attempt existed", projected)
	}
	if projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{directReply}); projected[directReply.ID] != nil {
		t.Fatal("current direct launch failure was hidden before a replacement attempt existed", projected)
	}
	if projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{sourceReply}); projected[sourceReply.ID] != nil {
		t.Fatal("current source-linked launch reply was hidden before a replacement attempt existed", projected)
	}

	later := now.Add(time.Second)
	attempt := &task.TaskAttempt{
		ID: "successful-retry", TaskID: item.ID, RunnerID: "runner", AgentName: "agent",
		Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: later,
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	active, err := s.taskSvc.Store().GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	active.Status = task.TaskStatusDoing
	active.UpdatedAt = later
	if err := s.taskSvc.Store().UpdateTask(ctx, active); err != nil {
		t.Fatal(err)
	}

	projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{outcome})
	if update := projected[outcome.ID]; update == nil || update.TaskID != item.ID || update.Kind != "progress" {
		t.Fatal("superseded launch error remained visible while its replacement was running", projected)
	}
	if update := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{directReply})[directReply.ID]; update == nil || update.TaskID != item.ID || update.Kind != "progress" {
		t.Fatal("superseded direct launch reply remained visible while its replacement was running", update)
	}
	if update := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{sourceReply})[sourceReply.ID]; update == nil || update.TaskID != item.ID || update.Kind != "progress" {
		t.Fatal("superseded source-linked launch reply remained visible while its replacement was running", update)
	}

	finished := later.Add(time.Second)
	attempt.Status = task.AttemptStatusSucceeded
	attempt.FinishedAt = &finished
	if err := s.taskSvc.Store().UpdateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	completed, err := s.taskSvc.Store().GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed.Status = task.TaskStatusDone
	completed.UpdatedAt = finished
	if err := s.taskSvc.Store().UpdateTask(ctx, completed); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.projectInboxLaunchDiagnostics(ctx, detail)
	for _, activity := range detail.Activities {
		if activity.ID == "launch:"+launch.ID && strings.Contains(activity.Message, task.ConcurrentTaskLaunchError) {
			t.Fatal("superseded launch error remained in the user-facing task detail")
		}
	}

	projected = s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{outcome})
	if update := projected[outcome.ID]; update == nil || update.TaskID != item.ID {
		t.Fatal("superseded launch error remained as a chat failure bubble", projected)
	}
	if update := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{directReply})[directReply.ID]; update == nil || update.TaskID != item.ID {
		t.Fatal("superseded direct launch reply remained as a chat failure bubble", update)
	}
	if update := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{sourceReply})[sourceReply.ID]; update == nil || update.TaskID != item.ID {
		t.Fatal("superseded source-linked launch reply remained as a chat failure bubble", update)
	}
}

func TestInboxReplyForActiveLaunchIsProjectedAsProgress(t *testing.T) {
	for _, launchState := range []string{"queued", "claimed", "started"} {
		t.Run(launchState, func(t *testing.T) {
			s, _, _, _ := inboxFixture(t)
			ctx := context.Background()
			now := time.Now().UTC()
			item, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
				Title: "Approved work", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Complete the approved work.",
			})
			if err != nil {
				t.Fatal(err)
			}
			store := s.taskSvc.Store().(task.LaunchStore)
			launch, err := store.SaveLaunch(ctx, task.TaskLaunch{
				TaskID: item.ID, ProjectID: "project", RequestID: "durable-run", OwnerID: "owner", RoomID: "room",
				SourceRequestID: "owner-approval", AgentID: "agent", InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
				CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			if launchState != "queued" {
				claimed, claimErr := store.ClaimLaunch(ctx, now, "worker", launch.ID)
				if claimErr != nil || claimed == nil {
					t.Fatalf("claim active launch: launch=%+v err=%v", claimed, claimErr)
				}
				if launchState == "started" {
					if err := store.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", now, ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			input := db.ProjectMessage{ID: item.SourceMessageID, RoomID: "room", AuthorType: "user", Content: "Start the approved work.", CreatedAt: now}
			reply := db.ProjectMessage{ID: "launch-reply", RoomID: "room", AuthorType: "agent", Content: "The task launch is already being handled. Check the existing task run before trying again.", CreatedAt: now}
			request := db.InboxRequest{RequestID: "owner-approval", OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: input.ID, ReplyID: reply.ID, PayloadHash: "launch-reply-hash", State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
			repo := s.projectStudioRepo.(db.InboxRequestRepository)
			if _, _, err := repo.AcceptInboxRequest(ctx, request, &input); err != nil {
				t.Fatal(err)
			}
			if err := repo.FinishInboxRequest(ctx, request, &reply); err != nil {
				t.Fatal(err)
			}
			update := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{input, reply})[reply.ID]
			if update == nil || update.TaskID != item.ID || update.Kind != "progress" {
				t.Fatalf("reply to an active durable launch remained a failure bubble: %+v", update)
			}
		})
	}
}

func TestOlderActiveLaunchDoesNotHideCurrentStoppedFailure(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	item, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title: "Approved work", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Complete the approved work.",
	})
	if err != nil {
		t.Fatal(err)
	}
	store := s.taskSvc.Store().(task.LaunchStore)
	older, err := store.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: item.ID, ProjectID: "project", RequestID: "older-run", OwnerID: "owner", RoomID: "room",
		SourceRequestID: "owner-approval", AgentID: "agent", InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	current, err := store.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: item.ID, ProjectID: "project", RequestID: "current-run", OwnerID: "owner", RoomID: "room",
		SourceRequestID: "owner-approval", AgentID: "agent", InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		CreatedAt: now.Add(time.Second), AvailableAt: now.Add(time.Second), ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimLaunch(ctx, now.Add(time.Second), "worker", current.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim current launch: launch=%+v err=%v", claimed, err)
	}
	if err := store.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "stopped", now.Add(time.Second), task.ConcurrentTaskLaunchError); err != nil {
		t.Fatal(err)
	}
	input := db.ProjectMessage{ID: item.SourceMessageID, RoomID: "room", AuthorType: "user", Content: "Start the approved work.", CreatedAt: now}
	reply := db.ProjectMessage{ID: "launch-reply", RoomID: "room", AuthorType: "agent", Content: task.ConcurrentTaskLaunchError, CreatedAt: now}
	request := db.InboxRequest{RequestID: "owner-approval", OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: input.ID, ReplyID: reply.ID, PayloadHash: "launch-reply-hash", State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := repo.AcceptInboxRequest(ctx, request, &input); err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishInboxRequest(ctx, request, &reply); err != nil {
		t.Fatal(err)
	}
	projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{input, reply})
	if projected[reply.ID] != nil {
		t.Fatalf("older active launch hid the current stopped launch error: older=%s current=%s update=%+v", older.ID, current.ID, projected[reply.ID])
	}
}

func TestInboxConversationalReplyForActiveLaunchStaysVisible(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	item, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title: "Cek Read-Only Ruang Disk & Log GC Terbaru", SourceRoomID: "room", SourceMessageID: "source", Instructions: "Inspect disk usage read-only.",
	})
	if err != nil {
		t.Fatal(err)
	}
	store := s.taskSvc.Store().(task.LaunchStore)
	launch, err := store.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: item.ID, ProjectID: "ops", RequestID: "durable-run", OwnerID: "owner", RoomID: "room",
		SourceRequestID: "owner-request", AgentID: "agent", InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimLaunch(ctx, now, "worker", launch.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim active launch: launch=%+v err=%v", claimed, err)
	}
	if err := store.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", now, ""); err != nil {
		t.Fatal(err)
	}
	input := db.ProjectMessage{ID: item.SourceMessageID, RoomID: "room", AuthorType: "user", Content: "Tolong cek kondisi disk.", CreatedAt: now}
	reply := db.ProjectMessage{ID: "coord-reply", RoomID: "room", AuthorType: "agent", Content: "Siap, disk / saat ini di 85,6% terpakai (sisa 11,4 GiB).\n\n[View work](/projects/ops/tasks/" + item.ID + ")", CreatedAt: now}
	request := db.InboxRequest{RequestID: "owner-request", OwnerID: "owner", AgentID: "agent", RoomID: "room", MessageID: input.ID, ReplyID: reply.ID, PayloadHash: "coord-reply-hash", State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	if _, _, err := repo.AcceptInboxRequest(ctx, request, &input); err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishInboxRequest(ctx, request, &reply); err != nil {
		t.Fatal(err)
	}
	// Production always creates the first attempt a second or two after q.CreatedAt.
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att-after-reply", TaskID: item.ID, RunnerID: "runner", AgentName: "agent",
		Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	projected := s.inboxWorkUpdates(ctx, "room", []db.ProjectMessage{input, reply})
	if projected[reply.ID] != nil {
		t.Fatalf("conversational reply for active launch was hidden as work_update: %+v", projected[reply.ID])
	}
}
