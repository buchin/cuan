package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/release"
	"github.com/buchin/cuan/internal/task"
)

// ensureNativeReleasePreparation derives every publication input from saved
// approval/source/context. Unknown remote outcomes are reconciled by immutable
// read-first push/merge helpers before a repeated request can mutate them again.
type nativePreparationError struct {
	stage string
	cause error
}

func (e *nativePreparationError) Error() string { return "native preparation failed at " + e.stage }
func (e *nativePreparationError) Unwrap() error { return e.cause }

func nativePreparationDetail(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, item := range []struct {
		substr string
		detail string
	}{
		{"invalid object id", "invalid_object_id"},
		{"rev-parse HEAD failed", "rev_parse_head_failed"},
		{"head mismatch", "head_mismatch"},
		{"ancestry check failed", "ancestry_failed"},
		{"status check failed", "status_failed"},
		{"build output check failed", "build_output_invalid"},
		{"foreign worktree changes", "foreign_worktree_changes"},
		{"verification snapshot is cold", "cold_snapshot"},
		{"git metadata is invalid", "git_metadata_invalid"},
		{"sparse source tree", "sparse_checkout"},
	} {
		if strings.Contains(msg, item.substr) {
			return item.detail
		}
	}
	return ""
}

func (s *Server) ensureNativeReleasePreparation(ctx context.Context, taskID, attemptID, runnerID string) (result *project.PreparedNativeReleaseWorkspace, failure error) {
	stage := "authorization"
	defer func() {
		if failure != nil {
			log.Printf("[NativeRelease] task=%s attempt=%s stage=%s failed: %v", taskID, attemptID, stage, failure)
			failure = &nativePreparationError{stage: stage, cause: failure}
		}
	}()
	d, intent, err := s.authorizedNativeReleaseAttempt(ctx, taskID, attemptID, runnerID)
	if err != nil {
		return nil, err
	}
	reuse := func(current *task.TaskDetailResponse) (*project.PreparedNativeReleaseWorkspace, bool, error) {
		for _, event := range current.Activities {
			if event != nil && event.ID == "native-release-preparation:"+attemptID {
				saved, err := task.NativeReleasePreparationForAttempt(ctx, s.taskSvc.Store(), &current.Task, attemptID)
				if err != nil || saved == nil {
					return nil, true, errors.New("canonical native preparation invalid; existing record preserved")
				}
				prepared, err := s.prepareNativeReleaseWorkspace(ctx, taskID, attemptID, runnerID, saved.TargetCommit)
				return prepared, true, err
			}
		}
		return nil, false, nil
	}
	stage = "saved_preparation"
	if prepared, found, err := reuse(d); found {
		return prepared, err
	}
	stage = "source_workspace"
	if s.cfg == nil || s.cfg.WorkspacesDir == "" || s.projectSvc == nil || !filepath.IsLocal(taskID) || filepath.Base(taskID) != taskID || d.BranchName == "" {
		return nil, errors.New("native developer source workspace identity unavailable")
	}
	base, err := filepath.EvalSymlinks(s.cfg.WorkspacesDir)
	if err != nil {
		return nil, errors.New("native developer workspace unavailable")
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	sourcePath := filepath.Join(base, taskID)
	sourceMissing := false
	if _, statErr := os.Lstat(sourcePath); errors.Is(statErr, os.ErrNotExist) {
		sourceMissing = true
	}
	stage = "project_context"
	projectContext, projectErr := s.projectSvc.TaskContext(ctx, d.ProjectID, d.Instructions)
	if projectErr != nil || projectContext == nil {
		return nil, errors.New("saved source project unavailable")
	}
	if sourceMissing {
		stage = "source_workspace"
		existing, existingErr := s.projectSvc.ExistingTaskExecutionWorkspace(ctx, taskID, d.Instructions, projectContext)
		if existingErr != nil || existing == "" {
			return nil, errors.New("native developer source must be a private checkout")
		}
		sourcePath = existing
	}
	stage = "source_workspace"
	real, err := filepath.EvalSymlinks(sourcePath)
	if err != nil || real != sourcePath {
		return nil, errors.New("native developer source must be a private checkout")
	}
	info, err := os.Lstat(sourcePath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("native developer checkout unavailable")
	}
	stage = "project_context"
	cache, cacheErr := filepath.EvalSymlinks(projectContext.LocalPath)
	if cacheErr != nil || cache == sourcePath {
		return nil, errors.New("native developer checkout must be separate from project cache")
	}
	stage = "source_lease"
	lease, err := git.AcquireVerificationLease(ctx, sourcePath)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	fresh, current, err := s.authorizedNativeReleaseAttempt(ctx, taskID, attemptID, runnerID)
	if err != nil || current == nil || *current != *intent || fresh.ProjectID != d.ProjectID || fresh.BranchName != d.BranchName {
		return nil, errors.New("native source changed before publication")
	}
	if prepared, found, err := reuse(fresh); found {
		return prepared, err
	}
	stage = "source_identity"
	if err := git.NewClient().VerifySnapshotCommit(ctx, sourcePath, intent.SourceCommit, intent.SourceCommit); err != nil {
		return nil, err
	}
	stage = "release_manifest"
	plan, planErr := release.Load(ctx, sourcePath, intent.SourceCommit, d.BranchName)
	if planErr != nil || plan.Description().ManifestHash != intent.ManifestHash {
		return nil, errors.New("native source release descriptor differs from admission")
	}
	selected := project.ParseEnvironment(project.SettingsFromMetadata(projectContext.Metadata).Environment)
	path := selected["PATH"]
	if path == "" {
		path = "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"
	}
	stage = "runtime"
	if err := release.CheckRuntime(plan, []string{"PATH=" + path}); err != nil {
		return nil, err
	}
	stage = "source_push"
	pushed, err := s.projectSvc.PushNativeReleaseSource(ctx, d.ProjectID, d.Instructions, intent.Repository, sourcePath, d.BranchName, intent.SourceCommit)
	if err != nil || pushed != intent.SourceCommit {
		if err != nil {
			// Preserve the classified cause so a terminal authorization outcome
			// (e.g. a missing workflow scope) is not flattened into a generic retry.
			return nil, fmt.Errorf("native source push was not confirmed: %w", err)
		}
		return nil, errors.New("native source push was not confirmed; reconcile saved source before retrying")
	}
	stage = "authorization"
	fresh, current, err = s.authorizedNativeReleaseAttempt(ctx, taskID, attemptID, runnerID)
	if err != nil || current == nil || *current != *intent || fresh.ProjectID != d.ProjectID || fresh.BranchName != d.BranchName {
		return nil, errors.New("native source authorization changed after push")
	}
	stage = "merge"
	merged, err := s.projectSvc.ApplyNativeReleaseSource(ctx, d.ProjectID, d.Instructions, intent.Repository, intent.TargetBranch, intent.SourceCommit)
	if errors.Is(err, git.ErrMergeConflict) {
		return nil, err
	}
	if err != nil || merged == nil || !merged.Merged || !git.IsCommitHash(merged.SHA) {
		return nil, errors.New("native merge outcome not confirmed; reconcile remote branch before retrying")
	}
	if observed := s.runningProjectRelease(ctx, d); observed != nil && observed.Commit != "" && observed.Commit != merged.SHA {
		contained, checkErr := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, observed.Commit, merged.SHA)
		if checkErr == nil && !contained {
			stage = "reconcile_ancestry"
			reconciled, recErr := s.projectSvc.ReconcileNativeReleaseAncestry(ctx, d.ProjectID, d.Instructions, intent.Repository, intent.TargetBranch, observed.Commit, merged.SHA)
			if recErr == nil && git.IsCommitHash(reconciled) {
				merged.SHA = reconciled
			} else if recErr != nil {
				return nil, recErr
			}
		}
	}
	stage = "release_workspace"
	return s.prepareNativeReleaseWorkspace(ctx, taskID, attemptID, runnerID, merged.SHA)
}
