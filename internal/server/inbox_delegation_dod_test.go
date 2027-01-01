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

func TestMergeRevisedDoDChecklist_ExplicitNotApplicableAndBackCompat(t *testing.T) {
	existing := []task.DoDItem{
		{ID: "d1", Text: "Full Phase 0-5 migration", Completed: false},
		{ID: "d2", Text: "Resource Broker search/read/invoke", Completed: true, Evidence: "broker tests pass"},
		{ID: "d3", Text: "Postgres append-only trigger", Completed: false},
		{ID: "d4", Text: "Akses & bahan UI verified", Completed: true, Evidence: "screenshots inspected"},
	}

	var d inboxDelegation
	payload := `{"task_id":"t1","revision":"Ship core","dod_checklist":[{"text":"Full Phase 0-5 migration","not_applicable":true,"evidence":"Deferred per PO"},{"text":"Postgres append-only trigger","not_applicable":true},"Resource Broker search/read/invoke","Release core checkpoint to dev"]}`
	if err := json.Unmarshal([]byte(payload), &d); err != nil {
		t.Fatalf("unmarshal structured dod_checklist: %v", err)
	}

	got := mergeRevisedDoDChecklist(existing, d.DoDChecklist)
	if len(got) != 5 {
		t.Fatalf("expected 5 items (4 existing + 1 new), got %d: %+v", len(got), got)
	}
	if !got[0].NotApplicable || got[0].Completed || got[0].Evidence != "Deferred per PO" {
		t.Fatalf("expected explicit d1 not_applicable with reason, got %+v", got[0])
	}
	if !got[2].NotApplicable || got[2].Completed || got[2].Evidence == "" {
		t.Fatalf("expected d3 not_applicable with default reason, got %+v", got[2])
	}
	if !got[1].Completed || got[1].Evidence != "broker tests pass" {
		t.Fatalf("expected verified d2 preserved, got %+v", got[1])
	}
	if !got[3].Completed || got[3].Evidence != "screenshots inspected" {
		t.Fatalf("expected untouched d4 preserved, got %+v", got[3])
	}
	if got[4].Text != "Release core checkpoint to dev" || got[4].Completed {
		t.Fatalf("expected new item appended uncompleted, got %+v", got[4])
	}
}

func TestAppendOwnerScopeOverride_ReplacesWithoutDuplicating(t *testing.T) {
	base := "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nApproved phase: Phase 2: Migrate DB and verify backups.\n\nProject guidance snapshot (context only; does not expand task authorization):\n```cuan-project-context\nOld project guidance.\n```"
	first := appendOwnerScopeOverride(base, "Skip DB migration; deploy local magic link.")
	if !strings.HasPrefix(first, "Cuan managed delegation v1.\n") {
		t.Fatalf("lost managed delegation prefix: %q", first)
	}
	if strings.Contains(first, "Old project guidance.") {
		t.Fatalf("expected project guidance stripped so UpdateTask re-snapshots cleanly: %q", first)
	}
	second := appendOwnerScopeOverride(first, "Use Termapi repo and disable /register.")
	if strings.Count(second, ownerScopeOverrideMarker) != 1 {
		t.Fatalf("expected single override marker, got %d: %q", strings.Count(second, ownerScopeOverrideMarker), second)
	}
	if !strings.Contains(second, "Use Termapi repo and disable /register.") || strings.Contains(second, "Skip DB migration") {
		t.Fatalf("expected second override to replace first: %q", second)
	}
}

func TestFreshOwnerRevision_ReassignsProjectReplacesZombieDoDAndOverridesLegacyPlan(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_dracin", Name: "dracin-api", RepoName: "dracin-api"}); err != nil {
		t.Fatal(err)
	}
	if err := projects.CreateProject(ctx, &project.Project{ID: "proj_termapi", Name: "termapi", RepoName: "termapi"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	s.taskSvc.SetProjectFinder(s.projectSvc)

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
		CreatedAt: now.Add(-10 * time.Minute),
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origReq, &db.ProjectMessage{
		ID:         origReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Phase 2: move Dracin API and Termapi production data",
		CreatedAt:  origReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", origReq.MessageID, task.CreateTaskRequest{
		SourceRoomID: room,
		ProjectID:    "proj_dracin",
		Title:        "Phase 2: Setelah sumber, target, backup, dan prosedur pemulihan terverifikasi...",
		Instructions: "Cuan managed delegation v1.\nActive Phase: 2\n\nApproved phase: Phase 2: Migrate Termapi and Dracin API.\n\nOriginal approved plan:\nBackup DB and verify recovery.",
		AssignedAgent: "agent_lifecycle",
		DoDChecklist: []task.DoDItem{{Text: "Verifikasi backup produksi Dracin API dan sumber Termapi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}

	followReq := db.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_lifecycle",
		RoomID:    room,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		ReplyID:   db.GenerateUUID(),
		State:     "running",
		CreatedAt: now,
		Deadline:  now.Add(time.Hour),
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, followReq, &db.ProjectMessage{
		ID:         followReq.MessageID,
		RoomID:     room,
		AuthorID:   "owner",
		AuthorType: "user",
		Content:    "Biarkan dracin-api, lokal aja di termapi pakai magic link dojo tanpa migrasi DB",
		CreatedAt:  followReq.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}

	reply := "```cuan-delegate\n" +
		`{"task_id":"` + created.ID + `","project_id":"termapi","title":"Termapi: Local magic link login & disable register","revision":"Owner explicitly dropped Dracin API and production DB backup requirements. Work in termapi repo only.","dod_checklist":["Implement local magic link login for buchin@dropsugar.com","Disable /register route"],"authorization_message_id":"` + followReq.MessageID + `"}` +
		"\n```"
	out := s.applyInboxDelegation(ctx, followReq, reply)
	if !strings.Contains(out, "[View work]") {
		t.Fatalf("expected delegation confirmation with View work link, got: %s", out)
	}

	updated, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ProjectID != "proj_termapi" {
		t.Fatalf("expected task reassigned to proj_termapi, got %q", updated.ProjectID)
	}
	if updated.Title != "Termapi: Local magic link login & disable register" {
		t.Fatalf("expected updated title, got %q", updated.Title)
	}
	if len(updated.DoDChecklist) != 2 || strings.Contains(updated.DoDChecklist[0].Text, "backup produksi") {
		t.Fatalf("expected zombie Phase-2 DoD replaced, got %+v", updated.DoDChecklist)
	}
	if !strings.Contains(updated.Instructions, "Owner explicitly dropped Dracin API") {
		t.Fatalf("expected Latest Owner scope override in instructions, got %q", updated.Instructions)
	}
}
