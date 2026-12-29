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

func TestReservedSystemProjectsExcludedFromInboxListsAndFallbackLookup(t *testing.T) {
	s, ctx, _, ownerID := inboxInvariantFixture(t)
	now := time.Now().UTC()

	// Seed system projects (even if unarchived) and bogus empty reserved-name rows.
	for _, p := range []*project.Project{
		{ID: project.ProjectIDOps, Name: "Server Ops", IsArchived: false, CreatedAt: now, UpdatedAt: now},
		{ID: project.ProjectIDDefault, Name: "Default", IsArchived: false, CreatedAt: now, UpdatedAt: now},
		{ID: "proj_bogus_ops_empty", Name: "ops", RepoURL: "", IsArchived: false, CreatedAt: now, UpdatedAt: now},
		{ID: "proj_bogus_srv_ops_empty", Name: "  Server   Ops  ", RepoURL: "", IsArchived: false, CreatedAt: now, UpdatedAt: now},
		{ID: "proj_bogus_default_empty", Name: "Default", RepoURL: "", IsArchived: false, CreatedAt: now, UpdatedAt: now},
		{ID: "proj_real_archived", Name: "Legacy App", RepoURL: "https://github.com/org/legacy", IsArchived: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := s.projectSvc.Store().CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: project.ProjectIDDefault,
		Title:     "General",
		Topic:     "agent-topic:general",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	q := acceptInboxInvariantMessage(t, s, ctx, room.ID, ownerID, "tolong cek ops dan default")

	// 1. Contextual resolution must ignore system and bogus empty reserved projects.
	if got := s.resolveContextualProject(ctx, "cek ops server ops default"); got == "proj_bogus_ops_empty" || got == "proj_bogus_srv_ops_empty" || got == "proj_bogus_default_empty" || project.IsSystemProjectID(got) {
		t.Fatalf("resolveContextualProject leaked reserved/system project %q", got)
	}

	// 2. inboxProjectContext active project list must exclude system & bogus empty rows.
	_, projCtx := s.inboxProjectContext(ctx, q)
	for _, forbidden := range []string{"proj_bogus_ops_empty", "proj_bogus_srv_ops_empty", "proj_bogus_default_empty"} {
		if strings.Contains(projCtx, forbidden) {
			t.Fatalf("inboxProjectContext leaked bogus reserved project %s: %s", forbidden, projCtx)
		}
	}

	// 3. inboxContext registered active project list must exclude system & bogus empty rows.
	fullCtx, err := s.inboxContext(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"proj_bogus_ops_empty", "proj_bogus_srv_ops_empty", "proj_bogus_default_empty", `"id":"ops"`, `"id":"default"`} {
		if strings.Contains(fullCtx, forbidden) {
			t.Fatalf("inboxContext leaked reserved/system project %s: %s", forbidden, fullCtx)
		}
	}

	// 4. Fallback lookup in inbox_delegation must not select archived or bogus empty reserved projects.
	for _, d := range []inboxDelegation{
		{Title: "T1", Description: "D1", ProjectID: "proj_bogus_ops_empty", ProjectName: "ops"},
		{Title: "T2", Description: "D2", ProjectID: "missing_id", ProjectName: "  Server   Ops  "},
		{Title: "T3", Description: "D3", ProjectID: "missing_id", ProjectName: "Legacy App"},
		{Title: "T4", Description: "D4", ProjectName: "  Default  "},
	} {
		dq := acceptInboxInvariantMessage(t, s, ctx, room.ID, ownerID, "gas")
		d.AuthorizationID = dq.MessageID
		out := s.applyInboxDelegationRequest(ctx, dq, "Gas.", &d)
		if d.ProjectName == "ops" {
			// Explicit bogus ID falls through to lookup only by name; it must not fail-open to another bogus row.
			continue
		}
		if d.ProjectName == "  Server   Ops  " && strings.Contains(out, "proj_bogus_srv_ops_empty") {
			t.Fatalf("fallback lookup selected bogus server ops project: %s", out)
		}
		if d.ProjectName == "Legacy App" && strings.Contains(out, "proj_real_archived") {
			t.Fatalf("fallback lookup selected archived project: %s", out)
		}
		if d.ProjectName == "  Default  " && strings.Contains(out, "proj_bogus_default_empty") {
			t.Fatalf("Default resolution selected bogus empty project: %s", out)
		}
	}
}

func TestParseInboxApprovalPlanNormalizesSystemNames(t *testing.T) {
	cases := []struct {
		raw      string
		wantID   string
		wantName string
	}{
		{
			raw:      `{"title":"Ops","description":"Desc","project_name":" ops "}`,
			wantID:   project.ProjectIDOps,
			wantName: "",
		},
		{
			raw:      `{"title":"Ops","description":"Desc","project_name":"  Server   Ops  "}`,
			wantID:   project.ProjectIDOps,
			wantName: "",
		},
		{
			raw:      `{"title":"Ops","description":"Desc","project_id":" OPS "}`,
			wantID:   project.ProjectIDOps,
			wantName: "",
		},
		{
			raw:      `{"title":"Ops","description":"Desc","project_id":"server ops"}`,
			wantID:   project.ProjectIDOps,
			wantName: "",
		},
		{
			raw:      `{"title":"Gen","description":"Desc","project_id":" DEFAULT "}`,
			wantID:   project.ProjectIDDefault,
			wantName: "",
		},
		{
			raw:      `{"title":"Gen","description":"Desc","project_name":"  Default  "}`,
			wantID:   "",
			wantName: project.ProjectIDDefault,
		},
	}

	for _, tc := range cases {
		plan := parseInboxApprovalPlan("```cuan-approval\n" + tc.raw + "\n```")
		if plan == nil {
			t.Fatalf("parseInboxApprovalPlan(%s) = nil", tc.raw)
		}
		if plan.ProjectID != tc.wantID || plan.ProjectName != tc.wantName {
			t.Fatalf("parseInboxApprovalPlan(%s) = (id=%q, name=%q), want (id=%q, name=%q)",
				tc.raw, plan.ProjectID, plan.ProjectName, tc.wantID, tc.wantName)
		}
	}
}
