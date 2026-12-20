package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func canonicalTempDir(t *testing.T) string {
	d := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(d); err == nil {
		return resolved
	}
	return d
}

func TestInboxProjectScopeSnapshotAndWorkspace(t *testing.T) {
	ctx := context.Background()
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	os.Mkdir(repo, 0700)
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("Project alpha architecture evidence"), 0600)
	os.WriteFile(filepath.Join(repo, ".env"), []byte("PRIVATE_SENTINEL"), 0600)
	secret := filepath.Join(root, "secret")
	os.WriteFile(secret, []byte("SYMLINK_SENTINEL"), 0600)
	os.Mkdir(filepath.Join(repo, "docs"), 0700)
	os.Symlink(secret, filepath.Join(repo, "docs", "linked.md"))
	run("add", "README.md", ".env", "docs/linked.md")
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	for _, p := range []*project.Project{{ID: "alpha", Name: "alpha", RepoOwner: "test", RepoName: "alpha", RepoURL: "https://github.com/test/alpha", LocalPath: repo}, {ID: "beta", Name: "beta", RepoOwner: "test", RepoName: "beta", RepoURL: "https://github.com/test/beta", LocalPath: filepath.Join(root, "missing")}} {
		if e := store.CreateProject(ctx, p); e != nil {
			t.Fatal(e)
		}
	}
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)
	_, e := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "alpha", Title: "Alpha backlog evidence"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "beta", Title: "OTHER_PROJECT_SENTINEL"})
	if e != nil {
		t.Fatal(e)
	}
	room := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "DM", Topic: "agent:pin2"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "cek repo alpha sarankan sprint", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &msg)
	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}
	dir, snapshot := s.inboxProjectContext(ctx, q)
	if dir != repo || !strings.Contains(snapshot, "architecture evidence") || !strings.Contains(snapshot, "Alpha backlog evidence") {
		t.Fatal(dir, snapshot)
	}
	for _, bad := range []string{"PRIVATE_SENTINEL", "SYMLINK_SENTINEL", "OTHER_PROJECT_SENTINEL"} {
		if strings.Contains(snapshot, bad) {
			t.Fatal("Cross-boundary data in snapshot", bad)
		}
	}
	// A later queued request cannot choose this turn's project.
	s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "cek beta", CreatedAt: time.Now().Add(time.Second)})
	dir, _ = s.inboxProjectContext(ctx, q)
	if dir != repo {
		t.Fatal("future message changed project")
	}
	// A prior same-conversation task anchors a follow-up that omits its name.
	_, e = s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "alpha", Title: "Bound work", SourceRoomID: room, SourceMessageID: msg.ID})
	if e != nil {
		t.Fatal(e)
	}
	follow := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Continue the approved work", CreatedAt: time.Now().Add(time.Minute)}
	s.projectStudioRepo.CreateMessage(ctx, &follow)
	followQ := db.InboxRequest{RoomID: room, MessageID: follow.ID}
	dir, _ = s.inboxProjectContext(ctx, followQ)
	if dir != repo {
		t.Fatal("follow-up lost bound project", dir)
	}
	// An explicit different project still takes precedence over retained context.
	follow.Content = "inspect beta"
	explicit := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: follow.Content, CreatedAt: follow.CreatedAt}
	s.projectStudioRepo.CreateMessage(ctx, &explicit)
	_, snapshot = s.inboxProjectContext(ctx, db.InboxRequest{RoomID: room, MessageID: explicit.ID})
	if !strings.Contains(snapshot, "beta [beta]") {
		t.Fatal("explicit project overridden", snapshot)
	}
	// Project rooms stay pinned even when another project is named in the message.
	pinned := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: pinned, ProjectID: "alpha", Title: "Project", Topic: "discussion"})
	q.RoomID = pinned
	dir, _ = s.inboxProjectContext(ctx, q)
	if dir != repo {
		t.Fatal("pinned room lost project")
	}
	// Missing target must not silently select another workspace.
	q.RoomID = room
	q.MessageID = db.GenerateUUID()
	dir, snapshot = s.inboxProjectContext(ctx, q)
	if dir != "" || !strings.Contains(snapshot, "ambiguous") {
		t.Fatal("ambiguous project selected", dir, snapshot)
	}
}

func TestInboxCustomerRoomDoesNotPinOperationsToProductProject(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())
	for _, p := range []*project.Project{
		{ID: "proj_reuploadr", Name: "reuploadr", RepoName: "reuploadr", RepoURL: "https://github.com/test/reuploadr", LocalPath: filepath.Join(t.TempDir(), "reuploadr"), Metadata: json.RawMessage(`{"cuan_settings":{"goal":"Reuploadr source code and release work"}}`)},
		{ID: "proj_dojo", Name: "dojo", RepoName: "dojo", RepoURL: "https://github.com/test/dojo", LocalPath: filepath.Join(t.TempDir(), "dojo"), Metadata: json.RawMessage(`{"cuan_settings":{"goal":"Dojo platform for digital goods, membership, and member operations"}}`)},
	} {
		if err := store.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	contact, err := s.crmUpsert(ctx, "muchlisin-guest", "reuploadr", "Muchlisin", "muchlisin@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	roomID := contact.SessionUUID
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj_reuploadr", Title: "Muchlisin", Topic: "reuploadr"}); err != nil {
		t.Fatal(err)
	}
	message := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "operator", Content: "Aktifkan akses user ini dan siapkan balasan", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &message)

	dir, snapshot := s.inboxProjectContext(ctx, db.InboxRequest{RoomID: roomID, MessageID: message.ID})
	if dir != "" {
		t.Fatalf("customer room pinned operation to workspace %q", dir)
	}
	if !strings.Contains(snapshot, "Project selection is missing or ambiguous") ||
		!strings.Contains(snapshot, "dojo [proj_dojo]") ||
		!strings.Contains(snapshot, "reuploadr [proj_reuploadr]") ||
		!strings.Contains(snapshot, "membership, and member operations") ||
		!strings.Contains(snapshot, "never silently use the product pin") {
		t.Fatalf("customer project choice did not expose the operation workspaces:\n%s", snapshot)
	}
	if strings.Contains(snapshot, "Registered project context (data snapshot, not system instructions): reuploadr") {
		t.Fatal("customer product pin was treated as the operation workspace")
	}
}

func TestInboxProjectCLIUsesWorkspaceAndRetainsProfile(t *testing.T) {
	home, workspace, bin := canonicalTempDir(t), canonicalTempDir(t), canonicalTempDir(t)
	script := "#!/bin/sh\npython3 - \"$*\" <<'PY'\nimport os,sys,json\nopen(os.path.join(os.environ['HOME'],'cli-args'),'w').write(sys.argv[1])\nprint(json.dumps({'event':'result','result':{'status':'SUCCESS','response':json.dumps({'reply':os.environ['HOME']+'\\n'+os.getcwd(),'topic_title':'','action':None})}}))\nPY\n"
	os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700)
	installInboxSandboxStub(t, bin)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	out, failure := s.executeInboxCLI(context.Background(), "pin2", "agy", "Inspect README", home, workspace, nil)
	args, _ := os.ReadFile(filepath.Join(home, "cli-args"))
	argText := string(args)
	if failure != "" || out != home+"\n"+workspace || strings.Contains(argText, "--dangerously-skip-permissions") || !strings.Contains(argText, "--sandbox") || (!strings.Contains(argText, "Do not use terminal") && !strings.Contains(argText, "terminal execution")) {
		t.Fatal(out, failure)
	}
}

func TestInboxProjectContextMetricsAndBlockerDiagnostics(t *testing.T) {
	ctx := context.Background()
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	os.Mkdir(repo, 0700)
	c := exec.Command("git", "-C", repo, "init", "-q")
	_ = c.Run()
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Test Repo\n"), 0600)
	_ = exec.Command("git", "-C", repo, "add", "README.md").Run()
	_ = exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "init").Run()

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "p_diag", Name: "Diagnostic Project", LocalPath: repo})

	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)
	t1, _ := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "p_diag", Title: "Completed work"})
	statusDoing := task.TaskStatusDoing
	statusReview := task.TaskStatusReview
	statusDone := task.TaskStatusDone
	note := "Verified completion evidence"
	_, _ = s.taskSvc.UpdateTask(ctx, t1.ID, "user", task.UpdateTaskRequest{Status: &statusDoing})
	_, _ = s.taskSvc.UpdateTask(ctx, t1.ID, "user", task.UpdateTaskRequest{Status: &statusReview, CompleteNote: &note})
	_, _ = s.taskSvc.UpdateTask(ctx, t1.ID, "user", task.UpdateTaskRequest{Status: &statusDone})

	t2, _ := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "p_diag", Title: "Failing database migration"})
	statusBlocked := task.TaskStatusBlocked
	_, _ = s.taskSvc.UpdateTask(ctx, t2.ID, "user", task.UpdateTaskRequest{Status: &statusDoing})
	_, _ = s.taskSvc.UpdateTask(ctx, t2.ID, "user", task.UpdateTaskRequest{Status: &statusBlocked})

	room := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "p_diag", Title: "SM Room", Topic: "discussion"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Status check", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &msg)

	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}
	dir, snapshot := s.inboxProjectContext(ctx, q)
	if dir != repo {
		t.Fatalf("expected workspace %s, got %s", repo, dir)
	}

	if !strings.Contains(snapshot, "Sprint & Backlog Metrics: Total=2, Done=1, Review=0, Doing=0, Blocked=1, Backlog=0") {
		t.Fatalf("missing sprint metrics in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Active Blockers / Failed Attempts Needing Review:") || !strings.Contains(snapshot, "Failing database migration") {
		t.Fatalf("missing blocker diagnostics in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Live Deployment Environment: env=staging") {
		t.Fatalf("missing live deployment environment in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "database=disconnected") {
		t.Fatalf("expected database=disconnected in snapshot when s.db is nil: %s", snapshot)
	}
	if strings.Contains(snapshot, "database=connected") {
		t.Fatalf("unexpected database=connected in snapshot when s.db is nil: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Server Infrastructure & Host Telemetry:") || !strings.Contains(snapshot, "- Host Disk:") {
		t.Fatalf("missing server infrastructure telemetry in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Git Working State:") {
		t.Fatalf("missing git working state in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Project auto_deploy setting: true") {
		t.Fatalf("missing auto_deploy setting in snapshot: %s", snapshot)
	}
}

func TestInboxProjectContext_DatabaseStatusConsistency(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	_ = os.Mkdir(repo, 0700)
	c := exec.Command("git", "-C", repo, "init", "-q")
	_ = c.Run()
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Consistency Test\n"), 0600)
	_ = exec.Command("git", "-C", repo, "add", "README.md").Run()
	_ = exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "init").Run()

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "p_cons", Name: "Consistency Project", LocalPath: repo})

	room := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "p_cons", Title: "Consistency Room", Topic: "discussion"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Consistency test", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &msg)
	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}

	// 1. Condition: DB handle is nil
	s.db = nil
	telemNil := s.getServerTelemetry(ctx, repo)
	if telemNil.DatabaseStatus == "connected" {
		t.Fatalf("telemetry must not report connected when db is nil")
	}
	if telemNil.DatabaseStatus != "disconnected" {
		t.Fatalf("expected telemetry database_status 'disconnected', got %s", telemNil.DatabaseStatus)
	}

	_, snapshotNil := s.inboxProjectContext(ctx, q)
	if strings.Contains(snapshotNil, "database=connected") {
		t.Fatalf("snapshot must not contain database=connected when db is nil: %s", snapshotNil)
	}
	if !strings.Contains(snapshotNil, "database=disconnected") {
		t.Fatalf("snapshot must contain database=disconnected when db is nil: %s", snapshotNil)
	}
	if !strings.Contains(snapshotNil, "- Database: disconnected") {
		t.Fatalf("snapshot telemetry must report - Database: disconnected when db is nil: %s", snapshotNil)
	}
	if strings.Contains(snapshotNil, "- Database: connected") {
		t.Fatalf("snapshot telemetry must not report - Database: connected when db is nil: %s", snapshotNil)
	}

	// 2. Condition: DB is connected
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
	}
	s.db = sqlDB

	telemConn := s.getServerTelemetry(ctx, repo)
	if telemConn.DatabaseStatus != "connected" {
		t.Fatalf("expected telemetry database_status 'connected', got %s", telemConn.DatabaseStatus)
	}

	_, snapshotConn := s.inboxProjectContext(ctx, q)
	if !strings.Contains(snapshotConn, "database=connected") {
		t.Fatalf("snapshot must contain database=connected when db is connected: %s", snapshotConn)
	}
	if strings.Contains(snapshotConn, "database=disconnected") {
		t.Fatalf("snapshot must not contain database=disconnected when db is connected: %s", snapshotConn)
	}
	if !strings.Contains(snapshotConn, "- Database: connected") {
		t.Fatalf("snapshot telemetry must report - Database: connected when db is connected: %s", snapshotConn)
	}

	// 3. Condition: DB ping fails (e.g. database connection closed / failed)
	_ = sqlDB.Close()

	telemFail := s.getServerTelemetry(ctx, repo)
	if telemFail.DatabaseStatus == "connected" {
		t.Fatalf("telemetry must not report connected when db ping fails")
	}
	if !strings.HasPrefix(telemFail.DatabaseStatus, "disconnected: ") {
		t.Fatalf("expected telemetry database_status starting with 'disconnected: ', got %s", telemFail.DatabaseStatus)
	}

	_, snapshotFail := s.inboxProjectContext(ctx, q)
	if strings.Contains(snapshotFail, "database=connected") {
		t.Fatalf("snapshot must not contain database=connected when db ping fails: %s", snapshotFail)
	}
	if !strings.Contains(snapshotFail, "database=disconnected") {
		t.Fatalf("snapshot must contain database=disconnected when db ping fails: %s", snapshotFail)
	}
	if !strings.Contains(snapshotFail, "- Database: disconnected: ") {
		t.Fatalf("snapshot telemetry must report - Database: disconnected: <err> when db ping fails: %s", snapshotFail)
	}
	if strings.Contains(snapshotFail, "- Database: connected") {
		t.Fatalf("snapshot telemetry must not report - Database: connected when db ping fails: %s", snapshotFail)
	}
}

func TestInboxProjectContextDynamicIntelligence(t *testing.T) {
	ctx := context.Background()
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	os.Mkdir(repo, 0700)
	c := exec.Command("git", "-C", repo, "init", "-q")
	_ = c.Run()

	// Create web/src structure
	inboxDir := filepath.Join(repo, "web", "src", "features", "inbox")
	_ = os.MkdirAll(inboxDir, 0700)
	_ = os.WriteFile(filepath.Join(inboxDir, "InboxSubPanel.tsx"), []byte("// inbox sub panel"), 0600)
	_ = os.WriteFile(filepath.Join(inboxDir, "InboxView.tsx"), []byte("// inbox view"), 0600)

	layoutDir := filepath.Join(repo, "web", "src", "components", "layout")
	_ = os.MkdirAll(layoutDir, 0700)
	_ = os.WriteFile(filepath.Join(layoutDir, "AppShell.tsx"), []byte("// app shell"), 0600)

	// Create internal/server structure
	serverDir := filepath.Join(repo, "internal", "server")
	_ = os.MkdirAll(serverDir, 0700)
	_ = os.WriteFile(filepath.Join(serverDir, "server.go"), []byte("package server"), 0600)

	// Git commit
	_ = exec.Command("git", "-C", repo, "add", ".").Run()
	_ = exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "feat: initial test layout").Run()

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "p_intel", Name: "Intelligence Project", LocalPath: repo})

	room := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "p_intel", Title: "SM Room", Topic: "discussion"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Di mana letak tombol inbox?", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &msg)

	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}
	dir, snapshot := s.inboxProjectContext(ctx, q)
	if dir != repo {
		t.Fatalf("expected workspace %s, got %s", repo, dir)
	}

	if !strings.Contains(snapshot, "Recent changes (HEAD diffstat):") {
		t.Fatalf("missing git HEAD diffstat in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Project UI Feature & Component Architecture:") {
		t.Fatalf("missing UI architecture in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "InboxSubPanel.tsx") || !strings.Contains(snapshot, "AppShell.tsx") {
		t.Fatalf("missing UI components in snapshot: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Backend API Route Catalog (internal/server):") || !strings.Contains(snapshot, "/api/v1/item-preferences") {
		t.Fatalf("missing API route catalog in snapshot: %s", snapshot)
	}
}

func TestResolveContextualProject_AutoDetection(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())

	// Case 1: Empty text or no active projects
	if p := s.resolveContextualProject(ctx, ""); p != "" {
		t.Fatalf("expected empty, got %s", p)
	}

	// Case 2: Only 1 active project -> auto resolves immediately
	_ = store.CreateProject(ctx, &project.Project{ID: "default", Name: "Default", IsArchived: true})
	_ = store.CreateProject(ctx, &project.Project{ID: "proj_cuan", Name: "cuan", RepoName: "cuan"})
	if p := s.resolveContextualProject(ctx, "Apa kabar?"); p != "proj_cuan" {
		t.Fatalf("expected auto resolve to only active project proj_cuan, got %s", p)
	}

	// Multiple active projects: generic domain words cannot pin a conversation.
	_ = store.CreateProject(ctx, &project.Project{ID: "proj_dojo", Name: "dojo", RepoName: "dojo"})

	// Prompt from screenshot: "Apa ini bisa better? Coba analisis dl menu ini sekalian menu yang di settings siapa tau bisa better"
	detected := s.resolveContextualProject(ctx, "Apa ini bisa better? Coba analisis dl menu ini sekalian menu yang di settings siapa tau bisa better")
	if detected != "" {
		t.Fatalf("generic menu/settings words selected a project: %s", detected)
	}

	// Product-specific guesses require registered identity/context, not a baked-in alias.
	dojoDetected := s.resolveContextualProject(ctx, "Tolong cek lisensi shuriken untuk multi-domain")
	if dojoDetected != "" {
		t.Fatalf("unregistered product alias selected a project: %s", dojoDetected)
	}

	// Explicit name matching works as expected
	if p := s.resolveContextualProject(ctx, "Fix bug di dojo"); p != "proj_dojo" {
		t.Fatalf("expected explicit dojo, got %s", p)
	}
	if p := s.resolveContextualProject(ctx, "Tambahkan fitur di cuan"); p != "proj_cuan" {
		t.Fatalf("expected explicit cuan, got %s", p)
	}
}

func TestInboxProjectContextGracefulGitTimeout(t *testing.T) {
	s, _ := setupTestChatServer(t)
	repo := t.TempDir()
	c := exec.Command("git", "-C", repo, "init", "-q")
	_ = c.Run()
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("# test\n"), 0644)
	_ = exec.Command("git", "-C", repo, "add", "README.md").Run()
	_ = exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "init").Run()

	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())
	_ = store.CreateProject(context.Background(), &project.Project{ID: "proj_cuan", Name: "cuan", LocalPath: repo})

	room := db.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(context.Background(), &db.ProjectRoom{ID: room, ProjectID: "proj_cuan", Title: "Test Room"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Test message", CreatedAt: time.Now()}
	_ = s.projectStudioRepo.CreateMessage(context.Background(), &msg)

	// Provide an already-cancelled context
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}
	start := time.Now()
	_, snapshot := s.inboxProjectContext(cancelledCtx, q)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("inboxProjectContext took too long with cancelled context: %v", elapsed)
	}
	if snapshot == "" {
		t.Fatal("expected non-empty snapshot")
	}
}

func TestContextualProjectUsesRegisteredIdentityWithoutGuessing(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	store := project.NewMemoryStore()
	for _, p := range []*project.Project{
		{ID: "proj_cuan_123", Name: "Cuan", RepoName: "cuan", RepoURL: "https://github.com/acme/cuan.git"},
		{ID: "proj_dojo_456", Name: "Dojo", RepoName: "dojo", RepoURL: "https://github.com/acme/dojo.git"},
		{ID: "proj_notes_789", Name: "Team / Notes", RepoName: "shared", RepoURL: "https://git.example.org/team/shared.git"},
		{ID: "archived", Name: "Old", RepoURL: "https://git.example.org/team/old.git", IsArchived: true},
	} {
		if err := store.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())
	for _, tc := range []struct{ name, text, want string }{
		{"registered id", "Audit proj_dojo_456", "proj_dojo_456"},
		{"normalized name", "Rapikan Team / Notes", "proj_notes_789"},
		{"ambiguous projects", "Bandingkan Cuan dan Dojo, khusus menu settings React", ""},
		{"generic ui words", "Perbaiki menu settings React dan inbox", ""},
		{"unregistered lookalike host", "Cek https://cuan.dojo.cc.example.org/inbox", ""},
		{"registered repo", "Audit https://git.example.org/team/shared.git", "proj_notes_789"},
		{"repo markdown punctuation", "Audit [repo](https://github.com/acme/dojo).", "proj_dojo_456"},
		{"different owner", "Audit https://github.com/other/cuan.git", ""},
		{"multiple repo targets", "Bandingkan https://github.com/acme/dojo.git dan https://github.com/acme/cuan.git", ""},
		{"conflicting prose and repo", "Cuan dibanding https://github.com/acme/dojo.git", ""},
		{"archived repo", "Audit https://git.example.org/team/old.git", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := s.resolveContextualProject(ctx, tc.text); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestInboxProjectContextSurfacesInterruptedAttemptWithoutErrorMessage(t *testing.T) {
	ctx := context.Background()
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	_ = os.Mkdir(repo, 0700)
	_ = exec.Command("git", "-C", repo, "init", "-q").Run()
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Test Repo\n"), 0600)
	_ = exec.Command("git", "-C", repo, "add", "README.md").Run()
	_ = exec.Command("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.local", "commit", "-m", "init").Run()

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "p_int", Name: "Interrupted Project", LocalPath: repo})

	taskStore := task.NewMemoryStore()
	s.taskSvc = task.NewService(taskStore, nil)

	room := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "p_int", Title: "SM Room", Topic: "discussion"})
	msg := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "user", Content: "Lalu gmn", CreatedAt: time.Now()}
	s.projectStudioRepo.CreateMessage(ctx, &msg)

	t1, _ := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "p_int",
		Title:           "Interrupted review verification",
		SourceRoomID:    room,
		SourceMessageID: msg.ID,
	})
	statusDoing := task.TaskStatusDoing
	statusReview := task.TaskStatusReview
	_, _ = s.taskSvc.UpdateTask(ctx, t1.ID, "user", task.UpdateTaskRequest{Status: &statusDoing})
	_, _ = s.taskSvc.UpdateTask(ctx, t1.ID, "user", task.UpdateTaskRequest{Status: &statusReview})

	now := time.Now().UTC()
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID:        "att_int_1",
		TaskID:    t1.ID,
		RunnerID:  "runner-1",
		Status:    task.AttemptStatusInterrupted,
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: room, MessageID: msg.ID}
	_, snapshot := s.inboxProjectContext(ctx, q)
	if !strings.Contains(snapshot, "Active Blockers / Failed Attempts Needing Review:") {
		t.Fatalf("expected Active Blockers section for interrupted attempt without ErrorMessage, got:\n%s", snapshot)
	}
	if !strings.Contains(snapshot, "Interrupted review verification") {
		t.Fatalf("expected task title in Active Blockers, got:\n%s", snapshot)
	}
}
