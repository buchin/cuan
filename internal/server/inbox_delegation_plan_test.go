package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestDelegationPlan_SurvivesClarifyingQA(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := inboxFixture(t)
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	owner := "owner"
	agent := "agent_lifecycle"
	base := time.Now().Add(-5 * time.Minute).UTC()

	proposal := db.InboxRequest{
		OwnerID:   owner,
		AgentID:   agent,
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: base.Add(-time.Second),
		Deadline:  base.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposal, &db.ProjectMessage{
		ID:         proposal.MessageID,
		RoomID:     room,
		AuthorType: "user",
		AuthorID:   owner,
		Content:    "Cek server",
		CreatedAt:  proposal.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	plan := inboxApprovalPlan{
		Title:             "Forensik futer-legacy",
		Description:       "Cek read-only",
		ProjectID:         "default",
		ExecutionCategory: "readonly",
	}
	planJSON, _ := json.Marshal(plan)
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         proposal.ReplyID,
		RoomID:     room,
		AuthorType: "agent",
		AuthorID:   agent,
		Content:    "Setuju lanjut?\n\n```cuan-approval\n" + string(planJSON) + "\n```",
		CreatedAt:  base,
	}); err != nil {
		t.Fatal(err)
	}

	// Clarifying Q&A between proposal card and "Gas".
	qMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room,
		AuthorType: "user",
		AuthorID:   owner,
		Content:    "Itu dulu atau pindah dulu?",
		CreatedAt:  base.Add(30 * time.Second),
	}
	aMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room,
		AuthorType: "agent",
		AuthorID:   agent,
		Content:    "Mending forensik dulu (yang di kartu atas), baru pindah.",
		CreatedAt:  base.Add(60 * time.Second),
	}
	gasMsg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room,
		AuthorType: "user",
		AuthorID:   owner,
		Content:    "Gas",
		CreatedAt:  base.Add(90 * time.Second),
	}
	for _, m := range []*db.ProjectMessage{qMsg, aMsg, gasMsg} {
		if err := s.projectStudioRepo.CreateMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.delegationPlan(ctx, gasMsg, owner, agent)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.MessageID != proposal.ReplyID {
		t.Fatalf("expected pending proposal %s across Q&A, got %+v", proposal.ReplyID, got)
	}

	// A prior task launched from an intermediate user message stops resurrection.
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:              "prior-task",
		ProjectID:       "default",
		Title:           "Forensik futer-legacy",
		Status:          task.TaskStatusDone,
		SourceRoomID:    room,
		SourceMessageID: qMsg.ID,
	}); err != nil {
		t.Fatal(err)
	}
	afterLaunch, err := s.delegationPlan(ctx, gasMsg, owner, agent)
	if err != nil {
		t.Fatalf("unexpected error after launch: %v", err)
	}
	if afterLaunch != nil {
		t.Fatalf("expected nil after prior task launch, got %+v", afterLaunch)
	}
}
