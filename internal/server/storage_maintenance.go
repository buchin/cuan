package server

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
)

const (
	storageMaintenanceJob      = "storage_maintenance"
	storageMaintenanceInterval = 30 * time.Minute
)

var installedStorageMaintenanceMu sync.Mutex

func (s *Server) registerStorageMaintenance() {
	if s.scheduler == nil {
		return
	}
	if s.cfg != nil && (s.cfg.Environment == "testing" || s.cfg.Environment == "test") {
		s.registerStorageMaintenanceHandler(true, func(context.Context) error { return nil })
		return
	}
	// Native installation supplies this one fixed maintenance worker. Other hosts
	// retain their own maintenance setup rather than acquiring new privileges.
	_, err := os.Stat("/etc/systemd/system/cuan-runtime-cache-maintenance.service")
	if err == nil {
		s.registerStorageMaintenanceHandler(true, runInstalledStorageMaintenance)
	} else {
		// Repo-copy cleanup is native Go and available on ordinary OSS installs.
		// Privileged cache maintenance remains optional and installation-owned.
		s.registerStorageMaintenanceHandler(true, func(context.Context) error { return nil })
	}
}

func (s *Server) registerStorageMaintenanceHandler(enabled bool, handler scheduler.HandlerFunc) {
	workspaceCursor := 0
	idleWorkspaceCursor := 0
	_ = s.scheduler.Register(&scheduler.Job{ID: storageMaintenanceJob, Name: "Storage maintenance", Description: "Reclaim idle generated caches while preserving active work and saved results", ScheduleType: scheduler.ScheduleInterval, Interval: storageMaintenanceInterval, Timeout: 220 * time.Second, Enabled: enabled, ResetIntervalOnRun: true, Handler: func(ctx context.Context) error {
		if s.cfg != nil && s.cfg.Environment != "testing" && s.cfg.Environment != "test" {
			gate, err := admitStorageMaintenance(s.cfg.WorkspacesDir)
			if err != nil {
				return err
			}
			if gate != nil {
				defer gate.Close()
			}
		}
		storagePath := "/"
		if s.cfg != nil && s.cfg.WorkspacesDir != "" {
			storagePath = s.cfg.WorkspacesDir
		}
		if s.recoverTaskWorkspaceStorage(getSystemResources(storagePath)) {
			log.Printf("[storage] critically low disk space; ran age- and task-state-bounded workspace GC")
		}
		now := time.Now()
		s.markAcceptedVerificationSnapshots(ctx)
		workspaceCursor = s.runWorkspaceRetention(ctx, workspaceCursor, now)
		s.pruneIdleStorageArtifacts(now)
		_, idleWorkspaceCursor = s.pruneIdleTaskWorkspaceDependenciesPage(ctx, now, idleWorkspaceCursor)
		return handler(ctx)
	}})
	bus := runner.GlobalEventBus
	if s.runnerSvc != nil && s.runnerSvc.EventBus() != nil {
		bus = s.runnerSvc.EventBus()
	}
	if bus != nil {
		bus.SubscribeCompleted(func(_ context.Context, _ runner.AttemptCompletedEvent) error {
			s.requestStorageMaintenance()
			return nil
		})
	}
}

func (s *Server) requestStorageMaintenance() {
	if s.scheduler != nil {
		_ = s.scheduler.RequestAfterLastRun(storageMaintenanceJob, 10*time.Second, storageMaintenanceInterval)
	}
}

// Skip discretionary scans during sustained kernel stalls. The same free-space
// floor used for task admission takes precedence so cleanup can unblock work.
func admitStorageMaintenance(path string) (*os.File, error) {
	if path == "" {
		path = "/"
	}
	if taskStorageCritical(getSystemResources(path)) {
		return nil, nil
	}
	_, memory, _ := readMemoryPressure("/proc/pressure/memory")
	_, io, _ := readMemoryPressure("/proc/pressure/io")
	if memory >= 5 || io >= 10 {
		return nil, errors.New("Storage maintenance deferred until host memory and I/O pressure subside")
	}
	gate, err := taskprocess.TryGoBuildGate()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, errors.New("Storage maintenance deferred while a Go build is active")
	}
	return gate, err
}

func runInstalledStorageMaintenance(ctx context.Context) error {
	if !installedStorageMaintenanceMu.TryLock() {
		// A maintenance service start is already underway or active; skip duplicate trigger.
		return nil
	}
	defer installedStorageMaintenanceMu.Unlock()

	// Fixed argv only. The native installer grants precisely this service action;
	// no task/provider paths, environment, shell or agent prose enter the command.
	command := exec.CommandContext(ctx, "/usr/bin/sudo", "-n", "/usr/bin/systemctl", "start", "cuan-runtime-cache-maintenance.service")
	command.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	command.Dir = "/"
	if err := command.Run(); err != nil {
		return errors.New("Storage maintenance did not finish successfully; inspect the installed maintenance service")
	}
	return nil
}

func (s *Server) pruneIdleStorageArtifacts(now time.Time) {
	if s.cfg != nil {
		if s.cfg.WorkspacesDir != "" {
			pruneOldArtifactDirs(filepath.Join(s.cfg.WorkspacesDir, "verification"), 24*time.Hour, 5, now)
		}
		if s.cfg.ProjectsDir != "" {
			pruneOldArtifactDirs(filepath.Join(s.cfg.ProjectsDir, "verification-snapshots"), 24*time.Hour, 5, now)
			pruneOldArtifactDirs(filepath.Join(s.cfg.ProjectsDir, "release-workspaces"), 24*time.Hour, 3, now)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		pruneProviderAccountArtifacts(filepath.Join(home, ".local", "share", "cuan", "accounts"), 48*time.Hour, 5, now)
	}
}

func pruneOldArtifactDirs(root string, maxAge time.Duration, keepNewest int, now time.Time) int {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	type dirItem struct {
		path    string
		modTime time.Time
	}
	var items []dirItem
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, dirItem{path: filepath.Join(root, name), modTime: info.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].modTime.After(items[j].modTime)
	})
	removed := 0
	for i, item := range items {
		if i < keepNewest || now.Sub(item.modTime) < maxAge {
			continue
		}
		if os.RemoveAll(item.path) == nil {
			removed++
		}
	}
	return removed
}

func pruneProviderAccountArtifacts(accountsRoot string, maxAge time.Duration, keepNewest int, now time.Time) int {
	accounts, err := os.ReadDir(accountsRoot)
	if err != nil {
		return 0
	}
	removed := 0
	for _, acct := range accounts {
		if !acct.IsDir() || !strings.HasPrefix(acct.Name(), "acct_") {
			continue
		}
		cliRoot := filepath.Join(accountsRoot, acct.Name(), "home", ".gemini", "antigravity-cli")
		for _, sub := range []string{"conversations", "brain"} {
			removed += pruneOldArtifactDirs(filepath.Join(cliRoot, sub), maxAge, keepNewest, now)
		}
	}
	return removed
}

// pruneIdleTaskWorkspaceDependencies releases only regenerable, Git-ignored
// dependency trees from completed or cancelled task checkouts that have been
// idle for at least 24 hours. It runs on every scheduled maintenance pass, so
// safe artifacts are reclaimed before the 80% warning instead of waiting for
// the build-cache pressure floor. Source, Git metadata, reports, running
// workspaces, projects, account data, build caches and backups are untouched.
func (s *Server) pruneIdleTaskWorkspaceDependencies(ctx context.Context, now time.Time) int {
	removed, _ := s.pruneIdleTaskWorkspaceDependenciesPage(ctx, now, 0)
	return removed
}

func (s *Server) pruneIdleTaskWorkspaceDependenciesPage(ctx context.Context, now time.Time, cursor int) (int, int) {
	if s.taskSvc == nil || s.projectSvc == nil || s.terminalManager == nil {
		return 0, cursor
	}
	var rows []*task.Task
	var err error
	var nextCursor = cursor
	if reader, ok := s.taskSvc.Store().(task.IdleWorkspaceTaskReader); ok {
		var total int
		if nextCursor < 0 {
			nextCursor = 0
		}
		rows, total, err = reader.IdleWorkspaceTasks(ctx, now.Add(-24*time.Hour), nextCursor, 10)
		if err == nil && nextCursor >= total && total > 0 {
			nextCursor = 0
			rows, total, err = reader.IdleWorkspaceTasks(ctx, now.Add(-24*time.Hour), nextCursor, 10)
		}
		if err != nil {
			return 0, cursor
		}
		if total == 0 {
			return 0, 0
		}
	} else {
		rows, err = s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{})
	}
	if err != nil {
		return 0, cursor
	}
	removed := 0
	for _, row := range rows {
		if row == nil {
			continue
		}
		status := row.Status
		if status != "done" && status != "cancelled" && status != "canceled" {
			continue
		}
		if row.ProjectID == "" || now.Sub(row.UpdatedAt) < 24*time.Hour {
			continue
		}
		// The runner's code lane checks out into WorkspacesDir/<taskID>; the
		// project service may additionally retain a task-workspaces checkout.
		// Sweep both roots, de-duplicated, so the real task checkout is reached
		// even when its project lookup is unavailable. Standalone artifact
		// workspaces have no .git and are skipped by the per-tree guards.
		var dirs []string
		seen := map[string]bool{}
		addDir := func(dir string) {
			if dir == "" {
				return
			}
			clean := filepath.Clean(dir)
			if seen[clean] {
				return
			}
			seen[clean] = true
			dirs = append(dirs, clean)
		}
		if s.cfg != nil && s.cfg.WorkspacesDir != "" && row.ID != "." && row.ID != ".." && filepath.IsLocal(row.ID) && filepath.Base(row.ID) == row.ID {
			addDir(filepath.Join(s.cfg.WorkspacesDir, row.ID))
		}
		if p, pErr := s.projectSvc.TaskWorkspace(ctx, row.ProjectID, row.Instructions); pErr == nil && p != nil {
			if dir, ok := s.projectSvc.TaskWorkspaceDir(row.ID, p); ok {
				addDir(dir)
			}
		}
		if len(dirs) == 0 {
			continue
		}
		lease, err := s.terminalManager.AcquireTaskExecutionLease(row.ID)
		if err != nil {
			continue
		}
		for _, dir := range dirs {
			count, _ := releaseTaskWorkspaceDependencies(ctx, dir, now)
			removed += count
		}
		lease.Close()
	}
	if _, paged := s.taskSvc.Store().(task.IdleWorkspaceTaskReader); paged {
		nextCursor += len(rows)
	}
	if removed > 0 {
		log.Printf("[storage] released %d idle task workspace dependency tree(s)", removed)
	}
	return removed, nextCursor
}

// releaseTaskWorkspaceDependencies removes only node_modules trees that are
// Git-ignored, contain no tracked files, are not symlinks and have been idle
// for at least 24 hours. It never removes the checkout, its Git metadata,
// reports or any other source file.
func releaseTaskWorkspaceDependencies(ctx context.Context, dir string, now time.Time) (int, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0, nil
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return 0, nil
	}
	removed := 0
	for _, relative := range []string{"node_modules", "web/node_modules"} {
		modules := filepath.Join(dir, relative)
		moduleInfo, err := os.Lstat(modules)
		if err != nil || !moduleInfo.IsDir() || moduleInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if now.Sub(moduleInfo.ModTime()) < 24*time.Hour {
			continue
		}
		if !workspaceDependencyIgnored(ctx, dir, relative) {
			continue
		}
		if os.RemoveAll(modules) == nil {
			removed++
		}
	}
	return removed, nil
}

func workspaceDependencyIgnored(ctx context.Context, dir, relative string) bool {
	ignored := exec.CommandContext(ctx, "git", "-C", dir, "check-ignore", "--quiet", "--", relative+"/")
	if ignored.Run() != nil {
		return false
	}
	tracked, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z", "--", relative).Output()
	return err == nil && len(tracked) == 0
}
