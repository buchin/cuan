package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestAcceptedCustomerReplyDelivery(t *testing.T) { customerReplyDeliveryContract(t, nil) }
func TestAcceptedCustomerReplyDeliveryPostgres(t *testing.T) {
	withPhasePostgres(t, func(database *sql.DB) { customerReplyDeliveryContract(t, database) })
}

func TestAcceptedCustomerReplyReusesSavedDraft(t *testing.T) {
	customerReplyDeliveryContract(t, nil, true)
}

func customerReplyDeliveryContract(t *testing.T, database *sql.DB, reuse ...bool) {
	t.Helper()
	ctx := context.Background()
	var s *Server
	var origin db.InboxRequest
	var d *task.TaskDetailResponse
	if database == nil {
		s, origin, d = phaseLineageSetup(t)
	} else {
		s, origin, d = phaseLineageSetup(t, database)
	}
	s.inboxStopping.Store(true)
	room, err := s.projectStudioRepo.GetRoomByID(ctx, origin.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	room.Topic = "customer:fixture"
	if err := s.projectStudioRepo.UpdateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	d.Instructions = "Cuan managed delegation v1.\nInvestigate the customer's CLI failure and explain safe next steps; no repairs performed."
	d.Summary = "The package requires a supported PHP runtime; no production repair was published."
	d.CompleteNote = "Inspecting the release confirmed a runtime mismatch. Recommend the supported runtime; do not bypass vendor checks."
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	assessment := inboxReviewEvaluation{Decision: "pass", Finding: "Investigation verified", Explanation: "Investigation verified", RemainingWork: "none"}
	if len(reuse) > 0 && reuse[0] {
		assessment.CustomerReplyDraft = "Halo, kendala yang dilaporkan terkait versi runtime. Gunakan versi PHP yang didukung paket. Investigasi sudah selesai; perbaikan paket belum dirilis."
	}
	if _, err := s.saveReviewAssessment(ctx, d, origin, assessment); err != nil {
		t.Fatal(err)
	}
	before := len(d.Attempts)
	s.queueAcceptedCustomerReplies(ctx)
	s.queueAcceptedCustomerReplies(ctx)
	requests := reviewRequests(t, s, origin.RoomID)
	var queued *db.InboxRequest
	count := 0
	for i := range requests {
		if isCustomerReplyDelivery(requests[i], d) {
			count++
			queued = &requests[i]
		}
	}
	if count != 1 || queued == nil || queued.State != "queued" {
		t.Fatal("missing or duplicated customer draft delivery", count)
	}
	prompt, ok := s.inboxTaskReviewPrompt(ctx, *queued)
	if !ok || !strings.Contains(prompt, customerReplyDeliveryInstruction) || !strings.Contains(prompt, "no production repair") {
		t.Fatal("delivery lost accepted findings or tool-free boundary")
	}
	raw := `{"decision":"pass","finding":"Investigation verified","explanation":"Draft ready","remaining_work":"none","revision":"","customer_reply_draft":"Halo, kendala yang dilaporkan terkait versi runtime. Gunakan versi PHP yang didukung paket. Investigasi sudah selesai; perbaikan paket belum dirilis."}`

	if saved, ok := s.acceptedCustomerReplyResult(ctx, *queued, d); len(reuse) > 0 && reuse[0] {
		if !ok {
			t.Fatal("accepted draft required another provider turn")
		}
		result, err := parseInboxReviewEvaluation(saved)
		if err != nil || result.CustomerReplyDraft != assessment.CustomerReplyDraft {
			t.Fatal("saved accepted draft changed", err)
		}
		raw = saved
	} else if ok {
		t.Fatal("absent accepted draft bypassed generation")
	}
	foreign := *queued
	foreign.OwnerID = "other-owner"
	if _, ok := s.acceptedCustomerReplyResult(ctx, foreign, d); ok {
		t.Fatal("saved draft exposed to foreign owner")
	}
	if len(reuse) > 0 && reuse[0] {
		// No provider profile is configured by this fixture. Delivery must use
		// the accepted result before provider setup or inference is attempted.
		s.cfg.InboxExecutionRole = "worker"
		repo := s.projectStudioRepo.(db.InboxLifecycleRepository)
		claimed, ok, err := repo.ClaimInboxRequest(ctx, queued.RoomID, queued.RequestID)
		if err != nil || !ok {
			t.Fatal("draft delivery not claimable", err)
		}
		s.runInboxRequest(repo, claimed)
		rows, err := repo.ListInboxRequests(ctx, queued.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.RequestID != queued.RequestID {
				continue
			}
			if row.State != "completed" || row.SafeError != "" {
				t.Fatal("saved draft waited for an unavailable provider", row.State, row.SafeError)
			}
			for _, step := range row.Steps {
				if step.Kind == "provider" || step.Kind == "provider_result" {
					t.Fatal("accepted draft invoked another provider")
				}
			}
		}
		message, err := s.projectStudioRepo.GetMessageByID(ctx, queued.ReplyID)
		if err != nil || message == nil || extractCustomerReplyDraft(message.Content) != assessment.CustomerReplyDraft {
			t.Fatal("accepted draft not persisted through Inbox lifecycle", err)
		}
	}

	if _, draft := splitCustomerReplyDraft(s.applyInboxReviewEvaluation(ctx, foreign, raw)); draft != "" {
		t.Fatal("foreign owner received a customer draft")
	}
	out := s.applyInboxReviewEvaluation(ctx, *queued, raw)
	_, draft := splitCustomerReplyDraft(out)
	if !strings.Contains(draft, "perbaikan paket belum dirilis") || strings.Contains(draft, "/tasks/") {
		t.Fatal("missing usable draft or leaked internal link", out)
	}
	if database != nil {
		ids, err := s.taskSvc.Store().(task.CustomerReplyCandidateStore).CustomerReplyTaskIDs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, id := range ids {
			if id == d.ID {
				found = true
			}
		}
		if !found {
			t.Fatal("prepared draft incorrectly treated as persisted Inbox delivery")
		}
	}
	if again := s.applyInboxReviewEvaluation(ctx, *queued, strings.ReplaceAll(raw, "Halo, kendala", "DIFFERENT, kendala")); again != out {
		t.Fatal("uncertain persistence regenerated prepared text", again)
	}
	queued.State = "completed"
	if err := s.projectStudioRepo.(db.InboxRequestRepository).FinishInboxRequest(ctx, *queued, &db.ProjectMessage{ID: queued.ReplyID, RoomID: queued.RoomID, AuthorType: "agent", AuthorID: origin.AgentID, AuthorName: "Cuan", Content: out, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	formatted := s.getFormattedMessages(ctx, origin.RoomID, "")
	found := false
	for _, m := range formatted {
		if m.ReplyDraft == draft {
			found = true
			if !m.IsInternal || strings.Contains(m.Content, "Customer reply draft") {
				t.Fatal("draft not separated from internal report")
			}
		}
	}
	if !found {
		t.Fatal("ready-to-use draft missing from owner API")
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || after.Status != task.TaskStatusDone || len(after.Attempts) != before || after.Summary != d.Summary || after.CompleteNote != d.CompleteNote {
		t.Fatal("reply delivery altered accepted work", err)
	}
	s.queueAcceptedCustomerReplies(ctx)
	if len(reviewRequests(t, s, origin.RoomID)) != len(requests) {
		t.Fatal("prepared draft queued twice")
	}
	after.Status = "cancelled"
	if err := s.taskSvc.Store().UpdateTask(ctx, &after.Task); err != nil {
		t.Fatal(err)
	}
	if _, draft := splitCustomerReplyDraft(s.applyInboxReviewEvaluation(ctx, *queued, raw)); draft != "" {
		t.Fatal("canceled source authorization produced a draft")
	}
}

func TestBlockedCustomerReviewKeepsClarificationWithoutSecondAssessment(t *testing.T) {
	ctx := context.Background()
	s, origin, d := phaseLineageSetup(t)
	s.inboxStopping.Store(true)
	room, err := s.projectStudioRepo.GetRoomByID(ctx, origin.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	room.Topic = "customer:fixture"
	if err := s.projectStudioRepo.UpdateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Fixture", RepoURL: "https://github.com/example/fixture"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	d.Status = task.TaskStatusReview
	d.ExecutionCategory = task.ExecutionCategoryCode
	d.ResultKind = "implementation"
	d.CommitSHA = strings.Repeat("a", 40)
	d.Instructions = "Cuan managed delegation v1.\nInvestigate and fix the customer's stage 3 installer failure."
	d.Summary = "The fresh installation could not be reproduced."
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if !s.independentCodeReviewMissing(ctx, d) || task.VerificationSourceSettled(d) {
		t.Fatal("fixture must require independent verification with unsettled source checks")
	}
	key := "task-review:" + d.LatestAttempt.ID
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: origin.RoomID,
		RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"),
		ReplyID: delegationMessageID(key + ":reply"), State: "queued", CreatedAt: now,
		Deadline: now.Add(time.Hour),
	}
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	input := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review [/tasks/" + d.ID + "]", CreatedAt: now}
	if _, _, err := repo.AcceptInboxRequest(ctx, q, input); err != nil {
		t.Fatal(err)
	}
	const draft = "Halo, boleh kirim versi paket dan pesan error di tahap 3? Hapus informasi sensitif sebelum mengirim."
	decision := inboxReviewEvaluation{
		Decision: "revise", RemainingWork: "verification", Finding: "Instalasi tahap 3 belum terverifikasi.",
		Explanation: "Bukti instalasi bersih masih kurang.", Revision: "Verify the exact installer on a supported runtime.",
		ManagerAction: "replan", ManagerReason: "The supported runtime and the reported package version are required.",
		CustomerClarificationDraft: draft,
	}
	raw, err := json.Marshal(decision)
	if err != nil {
		t.Fatal(err)
	}
	out := s.applyInboxReviewEvaluation(ctx, q, string(raw))
	if len(reviewRequests(t, s, origin.RoomID)) != 1 {
		t.Fatal("refused verifier admission spent another coordinator assessment")
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || current.Status != task.TaskStatusBlocked || len(current.Attempts) != len(d.Attempts) {
		t.Fatal("the blocked review accepted the result or started another attempt", err)
	}
	if got := extractCustomerReplyDraft(s.addCustomerClarificationDraft(ctx, q, out)); got != draft {
		t.Fatalf("owner clarification draft = %q", got)
	}
	foreign := q
	foreign.OwnerID = "another-owner"
	if got := s.addCustomerClarificationDraft(ctx, foreign, out); got != out {
		t.Fatal("foreign owner received private draft")
	}
	q.State = "completed"
	reply := newInternalAgentMessage(q.RoomID, q.AgentID, s.addCustomerClarificationDraft(ctx, q, out))
	reply.ID = q.ReplyID
	if err := repo.FinishInboxRequest(ctx, q, reply); err != nil {
		t.Fatal(err)
	}
	for _, m := range s.getFormattedMessages(ctx, q.RoomID, "") {
		if m.ReplyDraft == draft && m.IsInternal {
			return
		}
	}
	t.Fatal("clarification was not projected as a private draft")
}
