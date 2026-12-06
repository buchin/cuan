package server

import (
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// The invariant must not depend on the assistant's wording. An owner turn that
// authorizes execution is a structural property of the conversation record, and
// once it is present the application owns the outcome: a reply may only ship
// when a task is actually bound to that turn. Wording outside any memorized
// vocabulary - or deliberate nonsense - must be judged by the same rule.
func TestInboxDelegationParaphrasesOutsideVocabularyOnApprovalTurnFail(t *testing.T) {
	claims := []string{
		"Beres, tim dev pegang ini.",
		"Oke, sudah masuk ke backlog tim dev.",
		"Tenang, ini sudah diurus tim dev.",
		"Siap bos, ane kabarin tim devnya.",
		"Udah ane info ke tim developer.",
		"Sip, sudah tak oper ke squad sebelah.",
	}
	for _, claim := range claims {
		t.Run(claim, func(t *testing.T) {
			s, ctx, room, ownerID := inboxInvariantFixture(t)
			q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

			out := s.applyInboxDelegation(ctx, q, claim)
			if !strings.Contains(out, "could not start the work") {
				t.Fatalf("unbacked delegation claim shipped on an approval turn: %q", out)
			}
			for _, leaked := range []string{"tim dev", "backlog", "diurus", "kabarin", "developer", "squad"} {
				if strings.Contains(strings.ToLower(out), leaked) {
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

// A plain execution order with no stored task is the same failure, whatever the
// reply says. "Kerjakan sekarang" is an authorization by itself.
func TestInboxDelegationPlainExecutionOrderIsAuthorization(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Kerjakan sekarang sesuai rencana tadi ya")

	out := s.applyInboxDelegation(ctx, q, "Tenang, ini sudah diurus tim dev.")
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("unbacked claim on an execution order shipped: %q", out)
	}
}

// The structural gate must not swallow real work: when the turn genuinely stored
// a task, the same paraphrase is delivered.
func TestInboxDelegationAuthorizationWithStoredTaskIsDelivered(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")
	if _, err := s.taskSvc.CreateTaskFromMessage(ctx, ownerID, q.MessageID, task.CreateTaskRequest{
		SourceRoomID: room,
		ProjectID:    "p1",
		Title:        "Backed work",
		Instructions: "Cuan managed delegation v1.\nImplement the approved scope.",
	}); err != nil {
		t.Fatal(err)
	}

	out := s.applyInboxDelegation(ctx, q, "Beres, tim dev pegang ini.")
	if !strings.Contains(out, "tim dev pegang ini") {
		t.Fatalf("a claim backed by a stored task must still be delivered, got %q", out)
	}
}

// Ordinary discussion is not an authorization. A chat answer that shares an
// action card (for example a fresh proposal) must survive untouched.
func TestInboxDelegationDiscussionAndProposalStillDelivered(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Rencana ini sudah oke?")

	out := s.applyInboxDelegation(ctx, q, "Halo! Ada yang bisa saya bantu?")
	if !strings.Contains(out, "Ada yang bisa saya bantu") {
		t.Fatalf("ordinary discussion was suppressed: %q", out)
	}

	proposal := "Rencana perbaikan sudah saya susun.\n```cuan-approval\n{\"title\":\"Perbaikan tab Inbox\",\"description\":\"Hapus dropdown Semua dari baris tab\",\"project_id\":\"p1\"}\n```"
	out = s.applyInboxDelegation(ctx, q, proposal)
	if !strings.Contains(out, "cuan-approval") {
		t.Fatalf("a proposal action must not be treated as an unbacked claim: %q", out)
	}
}

// A conversational approval of a recorded plan card is also structural: the
// proposal is a persisted, provenance-checked reply, so the turn is an
// authorization even when the owner message carries no decision envelope.
func TestInboxDelegationConversationalApprovalOfPlanIsAuthorization(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	now := time.Now().UTC()
	proposalReq := db.InboxRequest{
		OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room,
		RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		State: "completed", CreatedAt: now.Add(-2 * time.Minute), Deadline: now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposalReq, &db.ProjectMessage{
		ID: proposalReq.MessageID, RoomID: room, AuthorID: ownerID, AuthorType: "user", Content: "Susun rencana perbaikan tab Inbox", CreatedAt: proposalReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         proposalReq.ReplyID,
		RoomID:     room,
		AuthorID:   "agent_lifecycle",
		AuthorName: "Scrum Master",
		AuthorType: "agent",
		Content:    "Rencana sudah siap.\n```cuan-approval\n{\"title\":\"Perbaikan tab Inbox\",\"description\":\"Hapus dropdown Semua dari baris tab\",\"project_id\":\"p1\"}\n```",
		CreatedAt:  now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Oke")

	out := s.applyInboxDelegation(ctx, q, "Oke, sudah masuk ke backlog tim dev.")
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("conversational approval with no stored task must fail, got %q", out)
	}
}

// The exact production shape from room 17be90a3: the agent asks in prose
// whether to create the task, and the owner answers "Gas" with no approval card.
// That is an authorization, so a handoff reply without a stored task must fail
// even when it uses wording outside any memorized phrase list.
func TestInboxDelegationProseProposalThenGasFailsWithoutTask(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	now := time.Now().UTC()
	proposalReq := db.InboxRequest{
		OwnerID: ownerID, AgentID: "agent_lifecycle", RoomID: room,
		RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		State: "completed", CreatedAt: now.Add(-2 * time.Minute), Deadline: now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposalReq, &db.ProjectMessage{
		ID: proposalReq.MessageID, RoomID: room, AuthorID: ownerID, AuthorType: "user", Content: "Inbox tab-nya kepenuhan dropdown", CreatedAt: proposalReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: proposalReq.ReplyID, RoomID: room, AuthorID: "agent_lifecycle", AuthorName: "Scrum Master", AuthorType: "agent",
		Content: "Mau ane langsung buatkan task dan lempar ke tim dev untuk rapihin baris tab-nya?", CreatedAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	out := s.applyInboxDelegation(ctx, q, "Siap, ane lempar ke tim dev sekarang…")
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("production-shape prose approval leaked a handoff claim: %q", out)
	}
}

// A bare acknowledgment with no pending plan and no execution wording is chat,
// not authorization: the coordinator may answer conversationally without a task.
func TestInboxDelegationBareAcknowledgmentIsNotAuthorization(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Oke")

	out := s.applyInboxDelegation(ctx, q, "Sama-sama! Kalau ada yang lain bilang saja.")
	if !strings.Contains(out, "Sama-sama") {
		t.Fatalf("casual acknowledgment reply was wrongly suppressed: %q", out)
	}
}

// Every model-output path funnels through applyInboxDelegation, including the
// prose salvaged from a rejected coordinator envelope. That recovered prose must
// be judged by the same structural rule, so a validation failure cannot fall
// back to shipping a raw delegation claim.
func TestInboxDelegationRecoveredProseOnApprovalTurnFails(t *testing.T) {
	s, ctx, room, ownerID := inboxInvariantFixture(t)
	q := acceptInboxInvariantMessage(t, s, ctx, room, ownerID, "Gas")

	// This is what recoverCoordinatorReply returns for prose that fails the
	// strict transport contract.
	recovered, failure := recoverCoordinatorReply("Beres, tim dev pegang ini.", false)
	if failure != "" {
		t.Fatalf("prose should be salvaged for the gate to judge, got failure %q", failure)
	}
	out := s.applyInboxDelegation(ctx, q, recovered)
	if !strings.Contains(out, "could not start the work") {
		t.Fatalf("recovered delegation prose shipped on an approval turn: %q", out)
	}
}
