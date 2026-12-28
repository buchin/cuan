package workspacegc

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskprocess"
)

// Runner prunes stale task, release, and agent workspaces.
type Runner struct {
	Cfg        *config.Config
	ProjectSvc *projectpkg.Service
	TaskSvc    *task.Service
}

func DiskUsedPercent(path string) (float64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Blocks == 0 {
		return 0, false
	}
	used := float64(stat.Blocks-stat.Bavail) / float64(stat.Blocks) * 100.0
	return used, true
}

// recoverTaskWorkspaceStorage runs the existing age- and task-state-bounded
// workspace GC when admission is blocked by critically low disk space. The
// hourly scheduler remains the normal path; this recovery path avoids making
// queued work wait for that next sweep.
func (r *Runner) RecoverTaskWorkspaceStorage(storageCritical bool) bool {
	if r == nil || r.Cfg == nil || !storageCritical {
		return false
	}
	r.RunTaskWorkspaceGC()
	return true
}

// runTaskWorkspaceGC prunes stale task workspaces, reconstructed workspaces,
// release workspaces, and merged cuan/* branch refs.
func (r *Runner) RunTaskWorkspaceGC() {
	base := filepath.Join("data", "projects")
	if r.Cfg.ProjectsDir != "" {
		base = r.Cfg.ProjectsDir
	}
	workspacesBase := filepath.Join(base, "task-workspaces")

	taskMaxAge := 48 * time.Hour
	reconstructedMaxAge := 7 * 24 * time.Hour
	verificationMaxAge := 24 * time.Hour
	batchLimit := 10
	releaseKeep := 5
	verificationKeep := 10
	if usedPct, ok := DiskUsedPercent(base); ok && usedPct > 80.0 {
		taskMaxAge = 6 * time.Hour
		reconstructedMaxAge = 24 * time.Hour
		verificationMaxAge = 6 * time.Hour
		batchLimit = 25
		releaseKeep = 3
		verificationKeep = 5
		log.Printf("[gc] disk usage %.1f%% > 80%%: activating aggressive workspace GC", usedPct)
	}

	gc := git.NewClient()
	pruned, err := gc.PruneStaleWorkspaces(workspacesBase, taskMaxAge, "", batchLimit)
	if err != nil {
		log.Printf("[gc] task workspace prune error: %v", err)
	} else if pruned > 0 {
		log.Printf("[gc] task workspace GC: pruned %d stale workspace(s)", pruned)
	}

	reconstructedBase := filepath.Join(base, "reconstructed-workspaces")
	if rPruned, rErr := gc.PruneReconstructedWorkspaces(reconstructedBase, reconstructedMaxAge, batchLimit); rErr != nil {
		log.Printf("[gc] reconstructed workspace prune error: %v", rErr)
	} else if rPruned > 0 {
		log.Printf("[gc] reconstructed workspace GC: pruned %d stale workspace(s)", rPruned)
	}

	r.pruneRotatedWorkspaces(filepath.Join(base, "release-workspaces"), releaseKeep, time.Hour, "release-workspaces")
	if r.Cfg.WorkspacesDir != "" {
		r.pruneRotatedWorkspaces(filepath.Join(r.Cfg.WorkspacesDir, "verification"), verificationKeep, verificationMaxAge, "verification-workspaces")
	}

	r.RunAgentWorkspaceGC(taskMaxAge)

	if r.ProjectSvc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if projects, pErr := r.ProjectSvc.List(ctx); pErr == nil {
			for _, p := range projects {
				// Managed workspaces without a repository URL can contain an empty
				// git init, but have no project branches to prune. Passing them to
				// branch GC asks `git branch --merged HEAD` to resolve an unborn HEAD
				// on every sweep and produces the same avoidable error indefinitely.
				if p == nil || strings.TrimSpace(p.LocalPath) == "" || strings.TrimSpace(p.RepoURL) == "" {
					continue
				}
				if bPruned, bErr := gc.PruneMergedCuanBranches(ctx, p.LocalPath, p.DefaultBranch); bErr != nil {
					log.Printf("[gc] branch prune error for %s: %v", p.ID, bErr)
				} else if bPruned > 0 {
					log.Printf("[gc] branch GC for %s: pruned %d merged cuan/* branch(es)", p.ID, bPruned)
				}
			}
		}
	}
}

// runAgentWorkspaceGC prunes per-task isolated agent workspaces under
// data/workspaces/<taskID>. These were never collected: task-workspaces had a
// GC but this sibling tree did not, so it grew to many gigabytes (13G observed)
// and, together with task-workspaces, drove the disk to 100% — which then broke
// deploys and slowed every task. A directory is removed only when the task it
// names is terminal (done/cancelled/canceled) and the directory is older than
// maxAge; queued, doing, review and blocked tasks keep their workspace, and the
// "verification" tree (shared snapshots) is skipped entirely.
func (r *Runner) RunAgentWorkspaceGC(maxAge time.Duration) {
	if r.Cfg == nil || r.TaskSvc == nil || r.Cfg.WorkspacesDir == "" {
		return
	}
	base := r.Cfg.WorkspacesDir
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}

	terminal := map[string]bool{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, status := range []string{"done", "cancelled", "canceled"} {
		items, listErr := r.TaskSvc.ListTasks(ctx, task.TaskFilter{Status: status})
		if listErr != nil {
			// Without the full terminal set we cannot prove a workspace is
			// disposable; skip this pass rather than guess.
			log.Printf("[gc] agent workspace GC: list %s failed: %v", status, listErr)
			return
		}
		for _, it := range items {
			if it != nil && it.ID != "" {
				terminal[it.ID] = true
			}
		}
	}

	cutoff := time.Now().Add(-maxAge)
	pruned := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "verification" {
			continue
		}
		if !terminal[name] {
			continue
		}
		info, statErr := e.Info()
		if statErr != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(base, name)); err != nil {
			log.Printf("[gc] agent workspace remove %s failed: %v", name, err)
			continue
		}
		pruned++
	}
	if pruned > 0 {
		log.Printf("[gc] agent workspace GC: pruned %d terminal task workspace(s)", pruned)
	}
}

// pruneRotatedWorkspaces removes old directories under dir beyond the newest
// `keep` entries, skipping any directory modified within `maxAge` or holding
// an active `.git/cuan-verification.lock`.
func (r *Runner) pruneRotatedWorkspaces(dir string, keep int, maxAge time.Duration, label string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type rwEntry struct {
		name    string
		path    string
		modTime time.Time
	}
	var dirs []rwEntry
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		dirs = append(dirs, rwEntry{
			name:    e.Name(),
			path:    filepath.Join(dir, e.Name()),
			modTime: info.ModTime(),
		})
	}
	if len(dirs) <= keep {
		return
	}
	sort.Slice(dirs, func(i, j int) bool {
		return dirs[i].modTime.After(dirs[j].modTime)
	})
	pruned := 0
	for _, d := range dirs[keep:] {
		if time.Since(d.modTime) < maxAge {
			continue
		}
		lockFile := filepath.Join(d.path, ".git", "cuan-verification.lock")
		if active, aErr := taskprocess.Active(lockFile); aErr == nil && active {
			continue
		}
		if err := os.RemoveAll(d.path); err == nil {
			pruned++
		}
	}
	if pruned > 0 {
		log.Printf("[gc] %s GC: pruned %d old workspace(s)", label, pruned)
	}
}

// runReleaseGC removes old release directories under /opt/cuan/releases, keeping
// the 3 most recently modified releases plus the currently active one.
func (r *Runner) RunReleaseGC() {
	releasesDir := "/opt/cuan/releases"
	if _, err := os.Stat(releasesDir); os.IsNotExist(err) {
		return // not a production deployment; skip
	}

	currentLink := "/opt/cuan/current"
	currentResolved := ""
	if resolved, err := filepath.EvalSymlinks(currentLink); err == nil {
		currentResolved = resolved
	}
	previousLink := "/opt/cuan/previous"
	previousResolved := ""
	if resolved, err := filepath.EvalSymlinks(previousLink); err == nil {
		previousResolved = resolved
	}

	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		log.Printf("[gc] release GC: cannot read releases dir: %v", err)
		return
	}

	type release struct {
		name    string
		path    string
		modTime time.Time
	}
	var releases []release
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(releasesDir, e.Name())
		// Never touch the active or previous release
		if p == currentResolved || p == previousResolved {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		releases = append(releases, release{name: e.Name(), path: p, modTime: info.ModTime()})
	}

	const keepCount = 3
	if len(releases) <= keepCount {
		return
	}

	// Sort newest first
	sort.Slice(releases, func(i, j int) bool {
		return releases[i].modTime.After(releases[j].modTime)
	})

	toDelete := releases[keepCount:]
	for _, r := range toDelete {
		if err := os.RemoveAll(r.path); err != nil {
			log.Printf("[gc] release GC: failed to remove %s: %v", r.name, err)
		} else {
			log.Printf("[gc] release GC: removed old release %s", r.name)
		}
	}
}

// runLogGC truncates oversized nginx and postgresql log files that exceed 200 MB.
// This is a last-resort safeguard; proper log rotation should be configured via logrotate.
const logGCMaxBytes = 200 * 1024 * 1024 // 200 MB

var logGCPaths = []string{
	"/var/log/nginx",
	"/var/log/postgresql",
}

func (r *Runner) RunLogGC() {
	for _, dir := range logGCPaths {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			// Only truncate active (non-rotated) log files
			if strings.Contains(name, ".gz") || strings.Contains(name, ".1") ||
				strings.Contains(name, ".2") || strings.Contains(name, ".3") {
				continue
			}
			p := filepath.Join(dir, name)
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.Size() > logGCMaxBytes {
				if err := os.Truncate(p, 0); err != nil {
					log.Printf("[gc] log GC: failed to truncate %s: %v", p, err)
				} else {
					log.Printf("[gc] log GC: truncated oversized log %s (was %.1f MB)", p, float64(info.Size())/(1024*1024))
				}
			}
		}
	}
}
