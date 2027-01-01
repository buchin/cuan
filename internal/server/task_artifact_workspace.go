package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// Native code workers prepare a second isolated checkout after claim. The
// original grant points to the project clone; reports and publication must use
// the worker's actual task checkout, never an older project-clone file/commit.
// Paths derive only from server configuration and the authenticated task. Local
// sessions and independently bound inspection snapshots retain their own roots.
func (s *Server) taskExecutionRoot(ctx context.Context, grant taskAgentGrant, detail *task.TaskDetailResponse) (*os.Root, func(), error) {
	keep := func() {}
	if grant.ArtifactRoot == nil || s.cfg == nil || s.cfg.WorkspacesDir == "" || s.runnerSvc == nil || s.projectSvc == nil || detail == nil || detail.LatestAttempt == nil || detail.ExecutionCategory == task.ExecutionCategoryReadOnly {
		return grant.ArtifactRoot, keep, nil
	}
	attempt := detail.LatestAttempt
	if attempt.ID != grant.AttemptID || attempt.TaskID != grant.TaskID {
		return nil, keep, errors.New("The artifact report does not match its bound attempt")
	}
	if attempt.RunnerID == "local_terminal" {
		return grant.ArtifactRoot, keep, nil
	}
	registered, err := s.runnerSvc.GetRunner(ctx, attempt.RunnerID)
	if err != nil || registered == nil {
		return grant.ArtifactRoot, keep, nil
	}
	proof, proofErr := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
	if proofErr != nil {
		return nil, keep, errors.New("The verification source could not be validated")
	}
	if proof != nil && proof.IsolatedWorkspace {
		base, err := filepath.EvalSymlinks(s.cfg.WorkspacesDir)
		if err != nil {
			return nil, keep, errors.New("The bound verification workspace is unavailable")
		}
		path := git.VerificationWorkspacePath(base, detail.ID, proof.SourceCommit)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return nil, keep, errors.New("The bound verification snapshot path is invalid")
		}
		if err := git.NewClient().VerifySnapshotCommit(ctx, path, proof.SourceCommit, proof.SourceCommit); err != nil {
			return nil, keep, errors.New("The bound verification snapshot is unavailable or changed")
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			return nil, keep, errors.New("The bound verification snapshot could not be opened")
		}
		return root, func() { _ = root.Close() }, nil
	}
	project, err := s.projectSvc.TaskWorkspace(ctx, detail.ProjectID, detail.Instructions)
	if err != nil || project == nil {
		return nil, keep, errors.New("The saved task project workspace could not be verified")
	}
	bound, boundErr := filepath.EvalSymlinks(grant.ArtifactRoot.Name())
	original, originalErr := filepath.EvalSymlinks(project.LocalPath)
	if boundErr != nil || originalErr != nil {
		return nil, keep, errors.New("The bound task workspace is unavailable")
	}
	if bound != original {
		return grant.ArtifactRoot, keep, nil // Explicit local/inspection workspace.
	}
	if !filepath.IsLocal(grant.TaskID) || filepath.Base(grant.TaskID) != grant.TaskID {
		return nil, keep, errors.New("The bound task workspace identity is invalid")
	}
	base, err := filepath.EvalSymlinks(s.cfg.WorkspacesDir)
	if err != nil {
		if detail.ExecutionCategory == task.ExecutionCategoryOps {
			return grant.ArtifactRoot, keep, nil
		}
		return nil, keep, errors.New("The native task workspace is not available yet; saved files are preserved")
	}
	path := filepath.Join(base, grant.TaskID)
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		if detail.ExecutionCategory == task.ExecutionCategoryOps {
			return grant.ArtifactRoot, keep, nil
		}
		if s.isExternalCodeRunner(attempt.RunnerID) {
			return nil, keep, errors.New("Task workspace lives on remote runner '" + attempt.RunnerID + "' and is not present on the server host; commit locally and hand off for remote publication")
		}
		return nil, keep, errors.New("The native task workspace is not available yet; saved files are preserved")
	}
	gitInfo, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || gitInfo.Mode()&os.ModeSymlink != 0 || (!gitInfo.IsDir() && !git.HasGitDir(path)) {
		return nil, keep, errors.New("The native task repository could not be verified")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, keep, errors.New("The native task workspace could not be opened")
	}
	return root, func() { _ = root.Close() }, nil
}

// isVerifiedTaskWorktree reports whether rootPath resolves to the server-managed
// isolated git worktree created for detail.ID (never the project's base clone).
// Callers use this when handleRunnerClaim pre-binds a task grant directly to the
// prebuilt worktree so /publish recognizes it without relying on *os.Root pointer
// inequality.
func (s *Server) isVerifiedTaskWorktree(ctx context.Context, detail *task.TaskDetailResponse, rootPath string) bool {
	if s == nil || s.projectSvc == nil || detail == nil || detail.ProjectID == "" || rootPath == "" {
		return false
	}
	proj, err := s.projectSvc.TaskWorkspace(ctx, detail.ProjectID, detail.Instructions)
	if err != nil || proj == nil || proj.LocalPath == "" {
		return false
	}
	worktreeDir, ok := s.projectSvc.TaskWorkspaceDir(detail.ID, proj)
	if !ok || worktreeDir == "" {
		return false
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return false
	}
	resolvedWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		return false
	}
	resolvedProject, err := filepath.EvalSymlinks(proj.LocalPath)
	if err != nil {
		return false
	}
	return resolvedRoot == resolvedWT && resolvedRoot != resolvedProject
}

func taskWorktreeCleanHeadMatch(ctx context.Context, repoDir, branch, expectedCommit string) bool {
	if repoDir == "" || branch == "" || expectedCommit == "" || !git.IsCommitHash(expectedCommit) {
		return false
	}
	branchOut, err := exec.CommandContext(ctx, "git", "-C", repoDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(branchOut)) != branch {
		return false
	}
	headOut, err := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--verify", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(headOut)) != expectedCommit {
		return false
	}
	statusOut, err := exec.CommandContext(ctx, "git", "-C", repoDir, "status", "--porcelain=v1", "--untracked-files=all").Output()
	if err != nil || git.HasForeignWorktreeChanges(statusOut) {
		return false
	}
	return true
}

func taskWorktreeCheckedOutBranch(ctx context.Context, repoDir string) string {
	if repoDir == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(string(out))
	if strings.HasPrefix(branch, "cuan/task-") || strings.HasPrefix(branch, "cuan/recovered-") {
		return branch
	}
	return ""
}

func taskOpsCheckedOutBranch(ctx context.Context, repoDir, taskID string) string {
	if repoDir == "" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(string(out))
	if branch == "task/"+taskID || strings.HasPrefix(branch, "cuan/task-") || strings.HasPrefix(branch, "cuan/recovered-") {
		return branch
	}
	return ""
}

func repoHeadDiffersFromRemoteDefault(ctx context.Context, repoDir, defaultBranch string) bool {
	if repoDir == "" {
		return false
	}
	branch := strings.TrimSpace(defaultBranch)
	if branch == "" {
		branch = "main"
	}
	headOut, headErr := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--verify", "HEAD").Output()
	if headErr != nil {
		return false
	}
	remoteOut, remoteErr := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--verify", "refs/remotes/origin/"+branch+"^{commit}").Output()
	if remoteErr != nil {
		return false
	}
	return strings.TrimSpace(string(headOut)) != strings.TrimSpace(string(remoteOut))
}
