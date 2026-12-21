package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// An Inbox-derived task must be launched under the request that authorized it.
// The candidate builder used to mint a random UUID when no matching request was
// found, which produced launches the executor could never authorize: it stopped
// with "The original user authorization is unavailable or cancelled" and left the
// task blocked. Thirteen such launches were recorded on one production task.
func TestLaunchCandidateRefusesUnauthorizedInboxTask(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := "88888888-8888-4888-8888-888888888888"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Unauthorized room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	// A task that claims an Inbox origin whose authorizing message does not exist.
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, "99999999-9999-4999-8999-999999999999", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Orphaned origin",
		SourceRoomID: room,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	_, cErr := s.ensureTaskLaunchCandidate(ctx, created.ID, "", ownerID, "", "")
	if cErr == nil {
		t.Fatal("a launch must not be created without the request that authorized it")
	}
	if cErr != errLaunchAuthorizationUnavailable {
		t.Fatalf("expected the authorization sentinel, got %v", cErr)
	}
}

// A task that is not Inbox-derived keeps the previous behaviour: a synthetic
// request id is legitimate because there is no owner authorization to match.
func TestLaunchCandidateAllowsNonInboxTask(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Scheduled work"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	candidate, cErr := s.ensureTaskLaunchCandidate(ctx, created.ID, "", ownerID, "", "")
	if cErr != nil || candidate == nil {
		t.Fatalf("a non-Inbox task may still be launched: %v", cErr)
	}
	if candidate.RequestID == "" || candidate.SourceRequestID == "" {
		t.Fatal("the candidate must carry a request identity")
	}
}

// The authorizing request is reused when it exists, so the executor can match it.
func TestLaunchCandidateUsesTheAuthorizingRequest(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := "77777777-7777-4777-8777-777777777777"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Authorized room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	msgID := "66666666-6666-4666-8666-666666666666"
	msg := &db.ProjectMessage{ID: msgID, RoomID: room, AuthorType: "user", AuthorID: "operator_user", AuthorName: "Owner", Content: "Do it"}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		t.Fatal("inbox repository unavailable")
	}
	request := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_cuan", RoomID: room, RequestID: "11111111-1111-4111-8111-111111111111", MessageID: msgID, ReplyID: "22222222-2222-4222-8222-222222222222", State: "queued"}
	if _, _, err := repo.AcceptInboxRequest(ctx, request, msg); err != nil {
		t.Fatalf("accept request: %v", err)
	}
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, msgID, task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Authorized work",
		SourceRoomID: room,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	candidate, cErr := s.ensureTaskLaunchCandidate(ctx, created.ID, "", ownerID, "", "")
	if cErr != nil || candidate == nil {
		t.Fatalf("candidate unavailable: %v", cErr)
	}
	if candidate.RequestID != request.RequestID || candidate.SourceRequestID != request.RequestID {
		t.Fatalf("launch must reuse the authorizing request: got %q / %q", candidate.RequestID, candidate.SourceRequestID)
	}
}

func TestLaunchCandidateKeepsFreshRequestSeparateFromInboxAuthorization(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := "55555555-5555-4555-8555-555555555555"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Authorized room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	msgID := "44444444-4444-4444-8444-444444444444"
	msg := &db.ProjectMessage{ID: msgID, RoomID: room, AuthorType: "user", AuthorID: "operator_user", AuthorName: "Owner", Content: "Do it"}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
		t.Fatalf("create message: %v", err)
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		t.Fatal("inbox repository unavailable")
	}
	approvedRequestID := "33333333-3333-4333-8333-333333333333"
	request := db.InboxRequest{OwnerID: ownerID, AgentID: "agent_cuan", RoomID: room, RequestID: approvedRequestID, MessageID: msgID, ReplyID: "22222222-2222-4222-8222-222222222222", State: "queued"}
	if _, _, err := repo.AcceptInboxRequest(ctx, request, msg); err != nil {
		t.Fatalf("accept request: %v", err)
	}
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, msgID, task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Authorized work with a new launch",
		SourceRoomID: room,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	freshRequestID := "11111111-1111-4111-8111-111111111111"
	candidate, err := s.ensureTaskLaunchCandidate(ctx, created.ID, freshRequestID, ownerID, "agent_cuan", "Continue the approved work")
	if err != nil || candidate == nil {
		t.Fatalf("candidate unavailable: %v", err)
	}
	if candidate.RequestID != freshRequestID || candidate.SourceRequestID != approvedRequestID {
		t.Fatalf("fresh launch id and original authorization were conflated: request=%q source=%q", candidate.RequestID, candidate.SourceRequestID)
	}
}
