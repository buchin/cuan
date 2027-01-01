package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestDelegationApprovedPlanHandlesProjectNameAndWhitespaceInPhasedRoom(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_cuan", Name: "Cuan"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID

	// Seed a completed Phase 1 task in the same room.
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           "msg_" + db.GenerateUUID(),
		SourceRoomID: room,
		ProjectID:    "proj_cuan",
		Title:        "Phase 1: Skills berbasis disk (LoadDiskSkills) otomatis dimuat saat startup",
		Status:       task.TaskStatusDone,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	proposalReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now.Add(-time.Minute),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposalReq, &db.ProjectMessage{
		ID:        proposalReq.MessageID,
		RoomID:    room,
		AuthorID:  "owner",
		AuthorType: "user",
		Content:   "Lanjut bahas tahap 2 devnull_post",
		CreatedAt: proposalReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	plan := inboxApprovalPlan{
		Title:       "Tahap 2: Adapter MCP devnull_post",
		Description: "Memindahkan publikasi devnull.sh (termasuk lampiran gambar) menjadi adapter MCP opsional (devnull_post).\nAcceptance:\n- Adapter MCP devnull_post terpasang.",
		ProjectID:   "proj_cuan",
	}
	planJSON, _ := json.Marshal(plan)
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         proposalReq.ReplyID,
		RoomID:     room,
		AuthorID:   "agent_lifecycle",
		AuthorType: "agent",
		Content:    "```cuan-approval\n" + string(planJSON) + "\n```",
		CreatedAt:  now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	approveReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, approveReq, &db.ProjectMessage{
		ID:         approveReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "setuju",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	// Verify unified coordinator schema accepts delegation with proposal_message_id + authorization_message_id.
	var schema map[string]any
	if err := json.Unmarshal([]byte(inboxCoordinatorSchema), &schema); err != nil {
		t.Fatalf("invalid inboxCoordinatorSchema: %v", err)
	}

	// 1. Model emits matching title/description/project_id PLUS project_name and CRLF/whitespace differences.
	raw, _ := json.Marshal(inboxDelegation{
		Title:           "  " + plan.Title + "  ",
		Description:     strings.ReplaceAll(plan.Description, "\n", "\r\n") + "\n",
		ProjectID:       plan.ProjectID,
		ProjectName:     "Cuan",
		AuthorizationID: approveReq.MessageID,
	})
	out := s.applyInboxDelegation(ctx, approveReq, "Siap, Tahap 2 langsung masuk antrean.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "differs from the approved plan") || strings.Contains(out, "I could not start the work") {
		t.Fatalf("expected valid approved plan delegation to succeed, got: %s", out)
	}
	created, err := s.taskSvc.GetTaskDetail(ctx, "msg_"+approveReq.MessageID)
	if err != nil || created == nil {
		t.Fatalf("expected Phase 2 task to be saved, err=%v out=%s", err, out)
	}
	if created.ProjectID != "proj_cuan" || created.Title != plan.Title {
		t.Fatalf("unexpected created task: %+v", created.Task)
	}

	// 2. Material scope mutation must still be rejected AND must not leak premature queueing prose.
	badReq := approveReq
	badReq.MessageID = db.GenerateUUID()
	badReq.RequestID = db.GenerateUUID()
	badReq.CreatedAt = now.Add(time.Second)
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, badReq, &db.ProjectMessage{
		ID:         badReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "setuju",
		CreatedAt:  badReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	// Re-link preceding proposal right before badReq by placing it after approveReq.
	proposal2Req := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now.Add(400 * time.Millisecond),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposal2Req, &db.ProjectMessage{
		ID:         proposal2Req.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Ulangi proposal tahap 2",
		CreatedAt:  proposal2Req.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         proposal2Req.ReplyID,
		RoomID:     room,
		AuthorID:   "agent_lifecycle",
		AuthorType: "agent",
		Content:    "```cuan-approval\n" + string(planJSON) + "\n```",
		CreatedAt:  now.Add(500 * time.Millisecond),
	}); err != nil {
		t.Fatal(err)
	}
	mutated, _ := json.Marshal(inboxDelegation{
		Title:           plan.Title,
		Description:     plan.Description + "\nInvented extra work",
		ProjectID:       plan.ProjectID,
		AuthorizationID: badReq.MessageID,
	})
	badOut := s.applyInboxDelegation(ctx, badReq, "Tahap 2 ini langsung masuk antrean berikutnya dan akan otomatis dijalankan.\n\n```cuan-delegate\n"+string(mutated)+"\n```")
	if !strings.Contains(badOut, "differs from the approved plan") {
		t.Fatalf("expected mutated scope to be rejected, got: %s", badOut)
	}
	if strings.Contains(badOut, "langsung masuk antrean") {
		t.Fatalf("rejected delegation leaked premature queueing claim: %s", badOut)
	}
}

func TestDirectDelegationSavesTaskWithLargeProjectGuidanceAndLongDoD(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	largeInstructions := strings.Repeat("Guideline line for project setup and conventions.\n", 180)
	meta, _ := json.Marshal(project.Settings{
		Goal:         strings.Repeat("Project goal statement. ", 40),
		Instructions: largeInstructions,
		Environment:  "TOKEN=" + strings.Repeat("x", 1500),
	})
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_large", Name: "Large Guidance Project", Metadata: meta}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID

	// Add 10 long conversation turns so historyContext reaches ~6000 runes.
	base := time.Now().UTC().Add(-15 * time.Minute)
	for i := 0; i < 10; i++ {
		msgID := db.GenerateUUID()
		turnReq := db.InboxRequest{
			OwnerID:   "owner",
			AgentID:   "agent_lifecycle",
			RoomID:    room,
			RequestID: db.GenerateUUID(),
			MessageID: msgID,
			ReplyID:   db.GenerateUUID(),
			State:     "completed",
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
			Deadline:  base.Add(time.Hour),
		}
		if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, turnReq, &db.ProjectMessage{
			ID:         msgID,
			RoomID:     room,
			AuthorID:   "owner",
			AuthorType: "user",
			Content:    strings.Repeat("Context detail from user turn. ", 45),
			CreatedAt:  turnReq.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Caritau akar masalahnya dan fix",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	longDoD := strings.Repeat("Verifikasi seluruh skenario delegasi tanpa kegagalan simpan. ", 15) // > 500 runes
	description := strings.Repeat("Detail investigasi dan perbaikan alur delegasi.\n", 260) + "\nAcceptance:\n- " + longDoD
	if len([]rune(description)) > 6000 {
		description = truncateRunes(description, 5900)
	}
	raw, _ := json.Marshal(inboxDelegation{
		Title:           "Investigasi dan perbaiki kegagalan delegasi",
		Description:     description,
		ProjectID:       "proj_large",
		AuthorizationID: q.MessageID,
	})
	out := s.applyInboxDelegation(ctx, q, "Baik, investigasi dimulai.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "the task could not be saved") || strings.Contains(out, "I could not start the work") {
		t.Fatalf("expected direct delegation with large guidance and long DoD to save, got: %s", out)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, "msg_"+q.MessageID)
	if err != nil || detail == nil {
		t.Fatalf("expected task to be saved, err=%v out=%s", err, out)
	}
	if len([]rune(detail.Instructions)) > 24000 {
		t.Fatalf("saved instructions exceeded 24000 runes: %d", len([]rune(detail.Instructions)))
	}
	for _, item := range detail.DoDChecklist {
		if len([]rune(item.Text)) > 500 {
			t.Fatalf("DoD item exceeded 500 runes: %d", len([]rune(item.Text)))
		}
	}
}

func TestDelegationFailureSuppressesPrematureQueueingClaim(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{
		ID:         q.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Kerjakan sekarang",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(inboxDelegation{
		Title:           "Test unavailable project",
		Description:     "Should fail cleanly without premature claim.",
		ProjectID:       "nonexistent_project_id",
		AuthorizationID: q.MessageID,
	})
	out := s.applyInboxDelegation(ctx, q, "Pekerjaan langsung masuk antrean berikutnya dan akan otomatis dijalankan.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if !strings.Contains(out, "I could not start the work:") {
		t.Fatalf("expected failure message, got: %s", out)
	}
	if strings.Contains(out, "langsung masuk antrean") || strings.Contains(out, "otomatis dijalankan") {
		t.Fatalf("failure reply still contains premature queueing claim: %s", out)
	}
}

func TestProposalFastPathPreservesPublicationPolicy(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_cuan", Name: "Cuan"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID

	now := time.Now().UTC()
	proposalReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now.Add(-time.Minute),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, proposalReq, &db.ProjectMessage{
		ID:         proposalReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Audit halaman projects tanpa ubah kode",
		CreatedAt:  proposalReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	allowFalse := false
	readOnlyTrue := true
	plan := inboxApprovalPlan{
		Title:              "Audit halaman Projects",
		Description:        "Audit read-only tanpa mengubah kode.",
		ProjectID:          "proj_cuan",
		ExecutionCategory:  "readonly",
		RequiredStages:     []string{},
		AllowPush:          &allowFalse,
		AllowDeploy:        &allowFalse,
		ReadOnlyRepository: &readOnlyTrue,
	}
	planJSON, _ := json.Marshal(plan)
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         proposalReq.ReplyID,
		RoomID:     room,
		AuthorID:   "agent_lifecycle",
		AuthorType: "agent",
		Content:    "```cuan-approval\n" + string(planJSON) + "\n```",
		CreatedAt:  now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	approveReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, approveReq, &db.ProjectMessage{
		ID:         approveReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "gas",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(inboxDelegation{
		ProposalID:      proposalReq.ReplyID,
		AuthorizationID: approveReq.MessageID,
	})
	out := s.applyInboxDelegation(ctx, approveReq, "Siap.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "I could not start the work") {
		t.Fatalf("unexpected delegation error: %s", out)
	}
	created, err := s.taskSvc.GetTaskDetail(ctx, "msg_"+approveReq.MessageID)
	if err != nil || created == nil {
		t.Fatalf("expected task to be saved, err=%v out=%s", err, out)
	}
	if !strings.Contains(created.Instructions, "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true") {
		t.Fatalf("proposal fast path lost publication contract: %s", created.Instructions)
	}
}

func TestOwnerRevisionUpdatesPublicationPolicyAndRequiredStages(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_cuan", Name: "Cuan"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID

	now := time.Now().UTC()
	origReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now.Add(-time.Minute),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origReq, &db.ProjectMessage{
		ID:         origReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Perbaiki form pencarian",
		CreatedAt:  origReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}

	taskID := "msg_" + origReq.MessageID
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		SourceRoomID:      room,
		SourceMessageID:   origReq.MessageID,
		ProjectID:         "proj_cuan",
		Title:             "Sederhanakan pencarian Projects",
		Instructions:      "Cuan managed delegation v1.\nApproved scope digest: digest123\nPublication policy contract: allow_push=false allow_deploy=false read_only_repository=false\nFix search form.",
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		RequiredStages:    []string{task.StageImplement, task.StageVerify},
	}); err != nil {
		t.Fatal(err)
	}

	revReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "completed",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, revReq, &db.ProjectMessage{
		ID:         revReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "kok allow_push=false dan allow_deploy=false? push dan deploy sekarang",
		CreatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}

	allowTrue := true
	readOnlyFalse := false
	raw, _ := json.Marshal(inboxDelegation{
		TaskID:             taskID,
		ProjectID:          "proj_cuan",
		AuthorizationID:    revReq.MessageID,
		Revision:           "Lanjutkan merge dan publish ke live.",
		RequiredStages:     []string{task.StageImplement, task.StageVerify, task.StagePublish},
		AllowPush:          &allowTrue,
		AllowDeploy:        &allowTrue,
		ReadOnlyRepository: &readOnlyFalse,
	})
	out := s.applyInboxDelegation(ctx, revReq, "Izin push dan deploy diaktifkan.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "I could not start the work") {
		t.Fatalf("unexpected revision delegation error: %s", out)
	}

	updated, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || updated == nil {
		t.Fatalf("failed to reload task: %v", err)
	}
	if !strings.Contains(updated.Instructions, "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false") {
		t.Fatalf("expected updated publication contract in task instructions, got: %s", updated.Instructions)
	}
	if strings.Contains(updated.Instructions, "allow_push=false") || strings.Contains(updated.Instructions, "allow_deploy=false") {
		t.Fatalf("stale false publication contract remained: %s", updated.Instructions)
	}
	if !task.RequiresPublish(updated.RequiredStages) {
		t.Fatalf("expected publish stage in RequiredStages, got: %v", updated.RequiredStages)
	}
}

func TestDelegationFailurePunctuationAndCrossProjectSupersedesStalePlan(t *testing.T) {
	if got := formatDelegationFailure("the delegation differs from the approved plan"); got != "I could not start the work: the delegation differs from the approved plan. No new execution was started." {
		t.Fatalf("unexpected formatted delegation failure: %q", got)
	}
	if got := formatDelegationFailure("already punctuated."); got != "I could not start the work: already punctuated. No new execution was started." {
		t.Fatalf("unexpected double punctuation: %q", got)
	}

	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_a", Name: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_b", Name: "Beta"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	now := time.Now().UTC()

	// Seed an undecided proposal for proj_a.
	pReq := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: room, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: now.Add(-time.Minute), Deadline: now.Add(time.Hour)}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, pReq, &db.ProjectMessage{ID: pReq.MessageID, RoomID: room, AuthorID: "owner", AuthorType: "user", Content: "Cek alpha", CreatedAt: pReq.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	planJSON, _ := json.Marshal(inboxApprovalPlan{Title: "Fix login", Description: "Fix alpha login", ProjectID: "proj_a"})
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: pReq.ReplyID, RoomID: room, AuthorID: "agent_lifecycle", AuthorType: "agent", Content: "```cuan-approval\n" + string(planJSON) + "\n```", CreatedAt: now.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}

	// Owner reports a bug on proj_b with the same title ("Fix login") without clicking the proj_a card.
	uReq := db.InboxRequest{OwnerID: "owner", AgentID: "agent_lifecycle", RoomID: room, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, uReq, &db.ProjectMessage{ID: uReq.MessageID, RoomID: room, AuthorID: "owner", AuthorType: "user", Content: "coba login disini juga ga ada response", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(inboxDelegation{Title: "Fix login", Description: "Fix beta login no response", ProjectID: "proj_b", AuthorizationID: uReq.MessageID})
	out := s.applyInboxDelegation(ctx, uReq, "Siap dicek.\n\n```cuan-delegate\n"+string(raw)+"\n```")
	if strings.Contains(out, "differs from the approved plan") || strings.Contains(out, "I could not start the work") {
		t.Fatalf("cross-project owner bug report must not be rejected against stale plan: %s", out)
	}
}
