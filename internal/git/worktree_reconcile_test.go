package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runReconcileGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestCommitExplicitChanges_OnlyCommitsRequestedPaths(t *testing.T) {
	tempDir := t.TempDir()
	baseRepoDir := filepath.Join(tempDir, "base_repo")
	workspacesDir := filepath.Join(tempDir, "workspaces")
	createTestBaseRepo(t, baseRepoDir)

	client := NewClient()
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            "task_explicit_paths",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_explicit_paths",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatalf("prepare workspace: %v", err)
	}

	// Create task file, unrelated untracked file, and modify README.md as unrelated edit.
	if err := os.WriteFile(filepath.Join(ws.Path, "task_only.txt"), []byte("task change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, "leftover.txt"), []byte("unrelated leftover\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, "README.md"), []byte("# unrelated edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Reject path traversal.
	if _, err := client.CommitExplicitChanges(ctx, ws.Path, []string{"../escape.txt"}, "bad", "Buchin", "buchin@dropsugar.com"); err == nil {
		t.Fatalf("expected path traversal error, got nil")
	}

	// Commit ONLY task_only.txt.
	sha, err := client.CommitExplicitChanges(ctx, ws.Path, []string{"task_only.txt"}, "feat: explicit file only", "Buchin", "buchin@dropsugar.com")
	if err != nil {
		t.Fatalf("CommitExplicitChanges failed: %v", err)
	}
	if !IsCommitHash(sha) {
		t.Fatalf("expected valid commit hash, got %q", sha)
	}

	committed := runReconcileGit(t, ws.Path, "show", "--name-only", "--pretty=format:", sha)
	if strings.TrimSpace(committed) != "task_only.txt" {
		t.Fatalf("expected only task_only.txt in commit, got:\n%s", committed)
	}

	// Unrelated files must still be present and unstaged.
	status := runReconcileGit(t, ws.Path, "status", "--porcelain")
	if !strings.Contains(status, "leftover.txt") || !strings.Contains(status, "README.md") {
		t.Fatalf("expected leftover.txt and README.md to remain dirty/untracked, got:\n%s", status)
	}
}

func TestCommitChanges_UsesExplicitPathsAndHandlesRenames(t *testing.T) {
	tempDir := t.TempDir()
	baseRepoDir := filepath.Join(tempDir, "base_repo")
	workspacesDir := filepath.Join(tempDir, "workspaces")
	createTestBaseRepo(t, baseRepoDir)

	if err := os.WriteFile(filepath.Join(baseRepoDir, "old_name.txt"), []byte("rename me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "old_name.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "add old_name.txt")

	client := NewClient()
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            "task_rename_paths",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_rename_paths",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatalf("prepare workspace: %v", err)
	}

	runReconcileGit(t, ws.Path, "mv", "old_name.txt", "new_name.txt")
	if err := os.WriteFile(filepath.Join(ws.Path, "added.txt"), []byte("new file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sha, err := client.CommitChanges(ctx, ws.Path, "feat: rename and add", "Buchin", "buchin@dropsugar.com")
	if err != nil {
		t.Fatalf("CommitChanges failed: %v", err)
	}

	files := runReconcileGit(t, ws.Path, "ls-tree", "-r", "--name-only", sha)
	if !strings.Contains(files, "new_name.txt") || !strings.Contains(files, "added.txt") {
		t.Fatalf("expected new_name.txt and added.txt in commit, got:\n%s", files)
	}
	if strings.Contains(files, "old_name.txt") {
		t.Fatalf("expected old_name.txt to be removed after rename, got:\n%s", files)
	}
}

func TestReconcileTaskWorktree_CleanRebaseAndMerge(t *testing.T) {
	for _, strategy := range []string{ReconcileStrategyRebase, ReconcileStrategyMerge} {
		t.Run(strategy, func(t *testing.T) {
			tempDir := t.TempDir()
			baseRepoDir := filepath.Join(tempDir, "base_repo")
			workspacesDir := filepath.Join(tempDir, "workspaces")
			createTestBaseRepo(t, baseRepoDir)

			client := NewClient()
			ctx := context.Background()
			ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
				TaskID:            "task_clean_" + strategy,
				BaseRepoDir:       baseRepoDir,
				WorkspacesBaseDir: workspacesDir,
				BranchName:        "task/task_clean_" + strategy,
				DefaultBranch:     "main",
				AuthorName:        "Buchin",
				AuthorEmail:       "buchin@dropsugar.com",
			})
			if err != nil {
				t.Fatalf("prepare workspace: %v", err)
			}

			// Task commits its own file in isolated workspace.
			if err := os.WriteFile(filepath.Join(ws.Path, "task.txt"), []byte("task work\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := client.CommitExplicitChanges(ctx, ws.Path, []string{"task.txt"}, "feat: task work", "Buchin", "buchin@dropsugar.com"); err != nil {
				t.Fatal(err)
			}

			// Target branch moves forward on a different file.
			if err := os.WriteFile(filepath.Join(baseRepoDir, "upstream.txt"), []byte("upstream change\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runReconcileGit(t, baseRepoDir, "add", "upstream.txt")
			runReconcileGit(t, baseRepoDir, "commit", "-m", "upstream commit")
			baseHead := runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD")

			res, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
				WorktreePath: ws.Path,
				BaseRepoDir:  baseRepoDir,
				TargetBranch: "main",
				Strategy:     strategy,
			})
			if err != nil {
				t.Fatalf("ReconcileTaskWorktree failed: %v", err)
			}
			if res.Status != ReconcileClean || res.NeedsBlockedEscalation {
				t.Fatalf("expected clean reconcile, got %+v", res)
			}
			if res.BaseCommit != baseHead || res.TargetCommitBefore != baseHead {
				t.Fatalf("unexpected base commits: %+v want %s", res, baseHead)
			}

			// Task worktree now contains both task.txt and upstream.txt.
			if _, err := os.Stat(filepath.Join(ws.Path, "upstream.txt")); err != nil {
				t.Fatalf("expected upstream.txt in reconciled worktree: %v", err)
			}
			// Base repo target branch must remain untouched (no task.txt).
			if runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
				t.Fatalf("target branch HEAD was mutated")
			}
			if _, err := os.Stat(filepath.Join(baseRepoDir, "task.txt")); !os.IsNotExist(err) {
				t.Fatalf("task.txt must not appear in target branch checkout")
			}
		})
	}
}

func TestReconcileTaskWorktree_ConflictAndBlockedEscalation(t *testing.T) {
	tempDir := t.TempDir()
	baseRepoDir := filepath.Join(tempDir, "base_repo")
	workspacesDir := filepath.Join(tempDir, "workspaces")
	createTestBaseRepo(t, baseRepoDir)

	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte("line 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "shared.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "add shared.txt")

	client := NewClient()
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            "task_conflict",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_conflict",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatalf("prepare workspace: %v", err)
	}

	// Conflicting edit in task worktree.
	if err := os.WriteFile(filepath.Join(ws.Path, "shared.txt"), []byte("task version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CommitExplicitChanges(ctx, ws.Path, []string{"shared.txt"}, "feat: task edit", "Buchin", "buchin@dropsugar.com"); err != nil {
		t.Fatal(err)
	}

	// Conflicting edit in base repo target branch.
	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte("upstream version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "shared.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "upstream edit")
	baseHead := runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD")

	// 1. Initial conflict: returns ReconcileConflict with conflicting files and preserves target branch.
	res, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
		WorktreePath:        ws.Path,
		BaseRepoDir:         baseRepoDir,
		TargetBranch:        "main",
		Strategy:            ReconcileStrategyRebase,
		ConflictAttempt:     0,
		MaxConflictAttempts: 1,
	})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict, got %v", err)
	}
	if res == nil || res.Status != ReconcileConflict || res.NeedsBlockedEscalation {
		t.Fatalf("expected ReconcileConflict without blocked escalation, got %+v", res)
	}
	if len(res.ConflictFiles) != 1 || res.ConflictFiles[0] != "shared.txt" {
		t.Fatalf("expected conflict on shared.txt, got %v", res.ConflictFiles)
	}
	if runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on conflict")
	}

	// Abort before testing retry escalation.
	client.abortReconcile(ctx, ws.Path, ReconcileStrategyRebase)

	// 2. Repeated/unresolved conflict after retry budget: escalates to ReconcileBlocked and aborts cleanly.
	blockedRes, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
		WorktreePath:        ws.Path,
		BaseRepoDir:         baseRepoDir,
		TargetBranch:        "main",
		Strategy:            ReconcileStrategyRebase,
		ConflictAttempt:     1,
		MaxConflictAttempts: 1,
		AbortOnBlocked:      true,
	})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict on blocked escalation, got %v", err)
	}
	if blockedRes == nil || blockedRes.Status != ReconcileBlocked || !blockedRes.NeedsBlockedEscalation {
		t.Fatalf("expected ReconcileBlocked with NeedsBlockedEscalation=true, got %+v", blockedRes)
	}
	if len(blockedRes.ConflictFiles) != 1 || blockedRes.ConflictFiles[0] != "shared.txt" {
		t.Fatalf("expected conflict on shared.txt, got %v", blockedRes.ConflictFiles)
	}
	if runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on blocked escalation")
	}
	// Worktree must be clean after AbortOnBlocked.
	if status := runReconcileGit(t, ws.Path, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean worktree after AbortOnBlocked, got:\n%s", status)
	}
}

func TestReconcileTaskWorktree_MergeConflictAndBlockedEscalation(t *testing.T) {
	tempDir := t.TempDir()
	baseRepoDir := filepath.Join(tempDir, "base_repo")
	workspacesDir := filepath.Join(tempDir, "workspaces")
	createTestBaseRepo(t, baseRepoDir)

	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte("line 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "shared.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "add shared.txt")

	client := NewClient()
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            "task_merge_conflict",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_merge_conflict",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatalf("prepare workspace: %v", err)
	}

	if err := os.WriteFile(filepath.Join(ws.Path, "shared.txt"), []byte("task merge version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CommitExplicitChanges(ctx, ws.Path, []string{"shared.txt"}, "feat: task merge edit", "Buchin", "buchin@dropsugar.com"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte("upstream merge version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "shared.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "upstream merge edit")
	baseHead := runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD")

	// 1. Initial merge conflict: leaves conflict in worktree for agent resolution.
	res, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
		WorktreePath:        ws.Path,
		BaseRepoDir:         baseRepoDir,
		TargetBranch:        "main",
		Strategy:            ReconcileStrategyMerge,
		ConflictAttempt:     0,
		MaxConflictAttempts: 1,
	})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict, got %v", err)
	}
	if res == nil || res.Status != ReconcileConflict || res.NeedsBlockedEscalation {
		t.Fatalf("expected ReconcileConflict without escalation, got %+v", res)
	}
	if len(res.ConflictFiles) != 1 || res.ConflictFiles[0] != "shared.txt" {
		t.Fatalf("expected conflict on shared.txt, got %v", res.ConflictFiles)
	}
	if runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on merge conflict")
	}

	client.abortReconcile(ctx, ws.Path, ReconcileStrategyMerge)

	// 2. Repeated merge conflict: escalates to ReconcileBlocked and aborts cleanly.
	blockedRes, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
		WorktreePath:        ws.Path,
		BaseRepoDir:         baseRepoDir,
		TargetBranch:        "main",
		Strategy:            ReconcileStrategyMerge,
		ConflictAttempt:     1,
		MaxConflictAttempts: 1,
		AbortOnBlocked:      true,
	})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected ErrMergeConflict on blocked escalation, got %v", err)
	}
	if blockedRes == nil || blockedRes.Status != ReconcileBlocked || !blockedRes.NeedsBlockedEscalation {
		t.Fatalf("expected ReconcileBlocked with NeedsBlockedEscalation=true, got %+v", blockedRes)
	}
	if runReconcileGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on blocked escalation")
	}
	if status := runReconcileGit(t, ws.Path, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean worktree after AbortOnBlocked, got:\n%s", status)
	}
}

func TestReconcileTaskWorktree_AbortsOnNonConflictFailure(t *testing.T) {
	tempDir := t.TempDir()
	baseRepoDir := filepath.Join(tempDir, "base_repo")
	workspacesDir := filepath.Join(tempDir, "workspaces")
	createTestBaseRepo(t, baseRepoDir)

	client := NewClient()
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            "task_nonconflict_abort",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_nonconflict_abort",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatalf("prepare workspace: %v", err)
	}

	// Dirty tracked file in worktree causes rebase to fail with zero unmerged files.
	if err := os.WriteFile(filepath.Join(ws.Path, "README.md"), []byte("dirty local change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseRepoDir, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, baseRepoDir, "add", "upstream.txt")
	runReconcileGit(t, baseRepoDir, "commit", "-m", "upstream commit")

	res, err := client.ReconcileTaskWorktree(ctx, ReconcileRequest{
		WorktreePath: ws.Path,
		BaseRepoDir:  baseRepoDir,
		TargetBranch: "main",
		Strategy:     ReconcileStrategyRebase,
	})
	if err == nil || errors.Is(err, ErrMergeConflict) {
		t.Fatalf("expected non-conflict error, got res=%+v err=%v", res, err)
	}
	// Verify no rebase-merge or rebase-apply state was left behind.
	for _, stateDir := range []string{".git/rebase-merge", ".git/rebase-apply"} {
		if _, statErr := os.Stat(filepath.Join(ws.Path, stateDir)); statErr == nil {
			t.Fatalf("expected %s to be absent after non-conflict failure", stateDir)
		}
	}
}

func TestPruneMergedCuanBranches_IncludesMergedTaskBranches(t *testing.T) {
	tempDir := t.TempDir()
	repoDir := filepath.Join(tempDir, "repo")
	createTestBaseRepo(t, repoDir)

	// Create a merged task/<id> branch.
	runReconcileGit(t, repoDir, "checkout", "-b", "task/merged_task")
	if err := os.WriteFile(filepath.Join(repoDir, "merged.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, repoDir, "add", "merged.txt")
	runReconcileGit(t, repoDir, "commit", "-m", "merged task commit")
	runReconcileGit(t, repoDir, "checkout", "main")
	runReconcileGit(t, repoDir, "merge", "--no-ff", "task/merged_task", "-m", "merge task/merged_task")

	// Create an unmerged task/<id> branch (must be preserved).
	runReconcileGit(t, repoDir, "checkout", "-b", "task/unmerged_task")
	if err := os.WriteFile(filepath.Join(repoDir, "wip.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runReconcileGit(t, repoDir, "add", "wip.txt")
	runReconcileGit(t, repoDir, "commit", "-m", "wip commit")
	runReconcileGit(t, repoDir, "checkout", "main")

	pruned, err := NewClient().PruneMergedCuanBranches(context.Background(), repoDir, "main")
	if err != nil {
		t.Fatalf("PruneMergedCuanBranches failed: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned branch, got %d", pruned)
	}
	branches := runReconcileGit(t, repoDir, "branch", "--list")
	if strings.Contains(branches, "task/merged_task") {
		t.Fatalf("expected task/merged_task to be pruned, got:\n%s", branches)
	}
	if !strings.Contains(branches, "task/unmerged_task") {
		t.Fatalf("expected task/unmerged_task to be preserved, got:\n%s", branches)
	}
}
