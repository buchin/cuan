package server

import (
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxDelegationProjectNameOpsBindsSystemOps(t *testing.T) {
	s, ctx, _, ownerID := inboxInvariantFixture(t)
	now := time.Now().UTC()
	storageRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_bogus_ops",
		Title:     storageAlertRoomTitle,
		Topic:     storageAlertRoomTopic,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, storageRoom); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing bogus unarchived project named "ops" so we prove
	// system ops resolution takes precedence over duplicate name lookup.
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        "proj_bogus_ops",
		Name:      "ops",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	for _, rawName := range []string{"ops", "Server Ops", " OPS "} {
		q := acceptInboxInvariantMessage(t, s, ctx, storageRoom.ID, ownerID, "gas")
		d := inboxDelegation{
			Title:             "Inventarisasi Kandidat Pembersihan Disk",
			Description:       "Periksa penggunaan disk host Cuan tanpa menghapus file apa pun.",
			ProjectName:       rawName,
			ExecutionCategory: task.ExecutionCategoryReadOnly,
			AuthorizationID:   q.MessageID,
		}
		out := s.applyInboxDelegationRequest(ctx, q, "Gas.", &d)
		if !strings.Contains(out, "[View work](/projects/"+project.ProjectIDOps+"/tasks/") {
			t.Fatalf("delegation for project_name=%q did not bind to system ops task, got: %s", rawName, out)
		}
	}

	// Ensure no new blank user project was created.
	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range projects {
		if strings.HasPrefix(p.ID, "proj_") && p.ID != "proj_bogus_ops" {
			t.Fatalf("unexpected blank project materialized: %s (%q)", p.ID, p.Name)
		}
	}

	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: storageRoom.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks bound to system ops, got %d", len(tasks))
	}
	for _, item := range tasks {
		if item.ProjectID != project.ProjectIDOps {
			t.Fatalf("task %s bound to %q, want %q", item.ID, item.ProjectID, project.ProjectIDOps)
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(detail.Instructions, "Host scope: This task targets the local Cuan host installation itself") {
			t.Fatalf("task %s missing host scope note in instructions: %s", item.ID, detail.Instructions)
		}
	}

	// Room self-heals back to project.ProjectIDOps.
	updatedRoom, err := s.projectStudioRepo.GetRoomByID(ctx, storageRoom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedRoom.ProjectID != project.ProjectIDOps {
		t.Fatalf("storage alert room project_id = %q, want %q", updatedRoom.ProjectID, project.ProjectIDOps)
	}
}

func TestInboxProjectContextResolvesOpsStorageAlertRoom(t *testing.T) {
	s, ctx, _, ownerID := inboxInvariantFixture(t)
	now := time.Now().UTC()
	storageRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_bogus_ops",
		Title:     storageAlertRoomTitle,
		Topic:     storageAlertRoomTopic,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, storageRoom); err != nil {
		t.Fatal(err)
	}
	q := acceptInboxInvariantMessage(t, s, ctx, storageRoom.ID, ownerID, "aman ga?")

	_, projCtx := s.inboxProjectContext(ctx, q)
	if strings.Contains(projCtx, "Project selection is missing or ambiguous") {
		t.Fatalf("storage alert room should resolve directly to ops, got: %s", projCtx)
	}
	if !strings.Contains(projCtx, "Server Ops [ops]") {
		t.Fatalf("expected Server Ops [ops] context, got: %s", projCtx)
	}
	if !strings.Contains(projCtx, `"project_id":"ops"`) {
		t.Fatalf("expected explicit project_id ops guidance, got: %s", projCtx)
	}
	if strings.Contains(projCtx, "Repository not connected") {
		t.Fatalf("ops project context must not complain about missing repo: %s", projCtx)
	}

	boundCtx := s.inboxActiveProjectAndTaskContext(ctx, q)
	if !strings.Contains(boundCtx, "- Project: Server Ops (ID: ops)") {
		t.Fatalf("expected bound ops context, got: %s", boundCtx)
	}
	if !strings.Contains(boundCtx, `\"project_id\":\"ops\"`) && !strings.Contains(boundCtx, `"project_id":"ops"`) {
		t.Fatalf("expected project_id ops instruction in bound context, got: %s", boundCtx)
	}
	// Ensure default rooms stay excluded from bound context.
	defaultRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: project.ProjectIDDefault,
		Title:     "General",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, defaultRoom); err != nil {
		t.Fatal(err)
	}
	dq := acceptInboxInvariantMessage(t, s, ctx, defaultRoom.ID, ownerID, "halo")
	if got := s.inboxActiveProjectAndTaskContext(ctx, dq); strings.Contains(got, "## Bound Project Context") {
		t.Fatalf("default room must not emit Bound Project Context, got: %s", got)
	}
}
