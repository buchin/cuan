package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	cuangit "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func TestStorageMaintenanceUsesExistingSchedulerAndCompletedEventBus(t *testing.T) {
	s := NewServer(&config.Config{Environment: "testing"}, nil)
	defer s.terminalManager.CloseAll()
	bus := runner.NewEventBus()
	s.runnerSvc.SetEventBus(bus)
	calls := 0
	s.registerStorageMaintenanceHandler(true, func(context.Context) error { calls++; return nil })
	before, _ := s.scheduler.GetJob(storageMaintenanceJob)
	bus.PublishCompleted(context.Background(), runner.AttemptCompletedEvent{Status: "failed"})
	deadline := time.Now().Add(time.Second)
	for {
		job, _ := s.scheduler.GetJob(storageMaintenanceJob)
		if job.NextRunAt.Before(*before.NextRunAt) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("completion event did not request maintenance")
		}
		time.Sleep(time.Millisecond)
	}
	scheduled, _ := s.scheduler.GetJob(storageMaintenanceJob)
	for i := 0; i < 100; i++ {
		s.requestStorageMaintenance()
	}
	after, _ := s.scheduler.GetJob(storageMaintenanceJob)
	if !after.NextRunAt.Equal(*scheduled.NextRunAt) || calls != 0 {
		t.Fatal("events started parallel cleanup or postponed request")
	}
	if err := s.scheduler.Trigger(context.Background(), storageMaintenanceJob); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("existing scheduler did not execute worker")
	}
	s.requestStorageMaintenance()
	after, _ = s.scheduler.GetJob(storageMaintenanceJob)
	if after.LastRunAt == nil || !after.NextRunAt.Equal(after.LastRunAt.Add(30*time.Minute)) {
		t.Fatal("completion after a manual run scheduled a redundant cleanup")
	}
	if after.Interval != 30*time.Minute || after.ScheduleType != scheduler.ScheduleInterval {
		t.Fatal("periodic recovery missing")
	}
}

func TestStorageMaintenancePressureShortensRequestCooldownNearAdmissionFloor(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resources ServerTelemetry
		interval  time.Duration
	}{
		{
			name:      "normal pressure keeps standard interval",
			resources: ServerTelemetry{DiskTotalBytes: 80 << 30, DiskFreeBytes: storageMaintenancePressureThreshold},
			interval:  storageMaintenanceInterval,
		},
		{
			name:      "low free space retries sooner",
			resources: ServerTelemetry{DiskTotalBytes: 80 << 30, DiskFreeBytes: storageMaintenancePressureThreshold - 1},
			interval:  storageMaintenancePressureInterval,
		},
		{
			name:      "unknown capacity keeps standard interval",
			resources: ServerTelemetry{DiskFreeBytes: 1 << 30},
			interval:  storageMaintenanceInterval,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewServer(&config.Config{Environment: "testing"}, nil)
			defer s.terminalManager.CloseAll()
			s.registerStorageMaintenanceHandler(true, func(context.Context) error { return nil })
			if err := s.scheduler.Trigger(context.Background(), storageMaintenanceJob); err != nil {
				t.Fatal(err)
			}
			afterRun, _ := s.scheduler.GetJob(storageMaintenanceJob)
			s.requestStorageMaintenanceForPressure(tc.resources)
			requested, _ := s.scheduler.GetJob(storageMaintenanceJob)
			want := afterRun.LastRunAt.Add(tc.interval)
			if !requested.NextRunAt.Equal(want) {
				t.Fatalf("next maintenance run = %s, want %s", requested.NextRunAt, want)
			}
		})
	}
}

func TestStorageWatchdogSchedulerOwnership(t *testing.T) {
	for _, tc := range []struct {
		name string
		role string
		owns bool
	}{
		{name: "api process owns scheduler", role: "api", owns: true},
		{name: "chat worker does not own scheduler", role: "worker", owns: false},
		{name: "unconfigured process owns scheduler", owns: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: &config.Config{InboxExecutionRole: tc.role}, scheduler: scheduler.New()}
			if got := s.ownsStorageMaintenanceScheduler(); got != tc.owns {
				t.Fatalf("ownsStorageMaintenanceScheduler() = %t, want %t", got, tc.owns)
			}
		})
	}
}

func TestPruneIdleStorageArtifacts_PreservesRecentAndKeepNewest(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	oldTime := now.Add(-72 * time.Hour)
	recentTime := now.Add(-2 * time.Hour)

	// Create 4 old dirs and 1 recent dir; keepNewest=2 keeps [recent, newest-old] -> 3 old dirs removed.
	for _, name := range []string{"old-1", "old-2", "old-3", "old-4"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	recentDir := filepath.Join(root, "recent")
	if err := os.MkdirAll(recentDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(recentDir, recentTime, recentTime); err != nil {
		t.Fatal(err)
	}

	removed := pruneOldArtifactDirs(root, 24*time.Hour, 2, now)
	if removed != 3 {
		t.Fatalf("expected 3 old dirs removed, got %d", removed)
	}
	if _, err := os.Stat(recentDir); err != nil {
		t.Fatalf("expected recent dir preserved, got %v", err)
	}

	// Test provider account session pruning (conversations + brain).
	accountsRoot := t.TempDir()
	convOld := filepath.Join(accountsRoot, "acct_123", "home", ".gemini", "antigravity-cli", "conversations", "old-conv.pb")
	convKeep := filepath.Join(accountsRoot, "acct_123", "home", ".gemini", "antigravity-cli", "conversations", "new-conv.pb")
	brainOld := filepath.Join(accountsRoot, "acct_123", "home", ".gemini", "antigravity-cli", "brain", "old-brain")
	if err := os.MkdirAll(filepath.Dir(convOld), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(convOld, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(convKeep, []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brainOld, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(convOld, oldTime, oldTime)
	_ = os.Chtimes(convKeep, recentTime, recentTime)
	_ = os.Chtimes(brainOld, oldTime, oldTime)

	acctRemoved := pruneProviderAccountArtifacts(accountsRoot, 48*time.Hour, 0, now)
	if acctRemoved != 2 {
		t.Fatalf("expected 2 old account artifacts removed, got %d", acctRemoved)
	}
	if _, err := os.Stat(convKeep); err != nil {
		t.Fatalf("expected recent conversation kept, got %v", err)
	}
}

func TestReleaseTaskWorkspaceDependenciesOnlyIdleIgnoredTrees(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", workspace}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(workspace, ".gitignore"), []byte("node_modules/\nweb/node_modules/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "app.go"), []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitignore", "app.go")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture")

	old := filepath.Join(workspace, "node_modules")
	recent := filepath.Join(workspace, "web", "node_modules")
	for _, dir := range []string{old, recent, filepath.Join(workspace, "vendor")} {
		if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pkg", "index.js"), []byte("module"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	oldTime := now.Add(-48 * time.Hour)
	for _, dir := range []string{old, filepath.Join(workspace, "vendor")} {
		if err := os.Chtimes(dir, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := releaseTaskWorkspaceDependencies(context.Background(), workspace, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("expected only the idle ignored tree removed, got %d", removed)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("idle ignored node_modules should be released")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatal("recent node_modules must be kept")
	}
	if _, err := os.Stat(filepath.Join(workspace, "vendor")); err != nil {
		t.Fatal("untracked non-dependency tree must be kept")
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "app.go")); err != nil || string(data) != "package main" {
		t.Fatal("source must be preserved")
	}

	// A tracked file inside node_modules makes the tree non-disposable.
	manual := filepath.Join(workspace, "node_modules")
	if err := os.MkdirAll(manual, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manual, "keep.txt"), []byte("tracked"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "-f", "node_modules/keep.txt")
	_ = os.Chtimes(manual, oldTime, oldTime)
	if removed, err = releaseTaskWorkspaceDependencies(context.Background(), workspace, now); err != nil || removed != 0 {
		t.Fatalf("tracked dependency tree must be kept, removed=%d err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(manual, "keep.txt")); err != nil {
		t.Fatal("tracked file was removed")
	}
}

// The runner's code lane checks out into cfg.WorkspacesDir/<taskID>, not the
// project service's task-workspaces/<sha256> root. This exercises the real
// layout the maintenance pass must reach: safe dependency trees from a
// finished task are released, while running tasks, recent work, symlinked
// dependency roots and source stay intact.
func TestPruneIdleTaskWorkspaceDependenciesReachesRunnerWorkspaceRoot(t *testing.T) {
	ctx := context.Background()
	wsRoot := t.TempDir()
	manager := terminal.NewManager(terminal.ManagerConfig{WorkspacesDir: wsRoot})
	defer manager.CloseAll()

	source := t.TempDir()
	mustGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	mustGit(source, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(source, "app.go"), []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	mustGit(source, "add", "app.go")
	mustGit(source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture")

	projects := project.NewMemoryStore()
	p := &project.Project{ID: "project_idle_sweep", Name: "Fixture", RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "main", UpdatedAt: time.Now()}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	projectSvc := project.NewService(projects, cuangit.NewClient(), "fixture-secret", t.TempDir())
	tasks := task.NewMemoryStore()
	now := time.Now()
	idleAt := now.Add(-48 * time.Hour)

	// A real runner code-lane checkout at the actual WorkspacesDir/<taskID> path.
	makeRunnerWorkspace := func(taskID string) (string, string, string) {
		dir := filepath.Join(wsRoot, taskID)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		mustGit(dir, "init", "--initial-branch=main")
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\nweb/node_modules/\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main"), 0600); err != nil {
			t.Fatal(err)
		}
		mustGit(dir, "add", ".gitignore", "app.go")
		mustGit(dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture")
		nested := filepath.Join(dir, "web", "node_modules", "pkg")
		if err := os.MkdirAll(nested, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "index.js"), []byte("module"), 0600); err != nil {
			t.Fatal(err)
		}
		return dir, filepath.Join(dir, "web", "node_modules"), filepath.Join(dir, "app.go")
	}

	doneDir, doneModules, doneSource := makeRunnerWorkspace("task_done_idle")
	for _, target := range []string{doneModules, filepath.Join(doneDir, "web")} {
		if err := os.Chtimes(target, idleAt, idleAt); err != nil {
			t.Fatal(err)
		}
	}
	recentDir, recentModules, _ := makeRunnerWorkspace("task_done_recent")

	_, symlinkModules, _ := makeRunnerWorkspace("task_symlinked")
	realTarget := t.TempDir()
	if err := os.RemoveAll(symlinkModules); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, symlinkModules); err != nil {
		t.Fatal(err)
	}

	for _, item := range []*task.Task{
		{ID: "task_done_idle", ProjectID: p.ID, Title: "Done idle", Status: "done", CreatedAt: idleAt},
		{ID: "task_done_recent", ProjectID: p.ID, Title: "Done recent", Status: "done", CreatedAt: now.Add(-time.Hour)},
		{ID: "task_symlinked", ProjectID: p.ID, Title: "Symlinked", Status: "cancelled", CreatedAt: idleAt},
		// Finished and idle, but a provider execution still holds its lease.
		{ID: "task_running", ProjectID: p.ID, Title: "Running", Status: "done", CreatedAt: idleAt},
	} {
		if err := tasks.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: &config.Config{Environment: "testing", WorkspacesDir: wsRoot}, projectSvc: projectSvc, taskSvc: task.NewService(tasks, projectSvc), terminalManager: manager}

	_, runningModules, _ := makeRunnerWorkspace("task_running")
	_ = os.Chtimes(runningModules, idleAt, idleAt)
	lease, err := manager.AcquireTaskExecutionLease("task_running")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	if removed := s.pruneIdleTaskWorkspaceDependencies(ctx, now); removed != 1 {
		t.Fatalf("expected only the idle finished task dependency tree released, got %d", removed)
	}
	if _, err := os.Stat(doneModules); !os.IsNotExist(err) {
		t.Fatal("idle finished task node_modules must be released from the runner workspace root")
	}
	if data, err := os.ReadFile(doneSource); err != nil || string(data) != "package main" {
		t.Fatalf("source must be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(doneDir, ".git")); err != nil {
		t.Fatal("git metadata must be preserved")
	}
	if _, err := os.Stat(recentModules); err != nil {
		t.Fatal("recent finished task must keep its dependencies")
	}
	if info, err := os.Lstat(symlinkModules); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlinked dependency root must not be removed")
	}
	if _, err := os.Stat(realTarget); err != nil {
		t.Fatal("symlinked dependency target must be preserved")
	}
	if _, err := os.Stat(runningModules); err != nil {
		t.Fatal("running task dependencies must be preserved")
	}
	if _, err := os.Stat(recentDir); err != nil {
		t.Fatal("recent workspace must be preserved")
	}
}
