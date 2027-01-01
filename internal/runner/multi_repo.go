package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

func (r *Runner) shouldUseContainerWorkspace(t *task.Task, claim ClaimTaskResponse, baseRepoDir string) bool {
	if r.gitClient == nil || t == nil {
		return false
	}
	legacyPath := filepath.Join(r.cfg.WorkspacesDir, t.ID)
	if git.HasGitDir(legacyPath) {
		return false
	}
	if git.IsMultiRepoContainer(legacyPath) {
		return true
	}
	if claim.MultiRepoWorkspace {
		return true
	}
	if strings.TrimSpace(t.ProjectID) == "" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(t.ProjectID), "default") && (baseRepoDir == "" || !git.HasGitDir(baseRepoDir)) {
		return true
	}
	return false
}

func (r *Runner) prepareMultiRepoTaskWorkspace(ctx context.Context, t *task.Task, claim ClaimTaskResponse, baseRepoDir, branchName, defaultBranch string) (*git.TaskWorkspace, []git.WorkspaceRepo, error) {
	var initial []git.RepoSpec
	if strings.TrimSpace(baseRepoDir) != "" && git.HasGitDir(baseRepoDir) {
		initial = append(initial, git.RepoSpec{
			ProjectID:     t.ProjectID,
			Name:          firstNonEmptyRunner(claim.RepoName, t.ProjectID),
			RepoName:      claim.RepoName,
			RepoURL:       claim.RepoURL,
			BaseRepoDir:   baseRepoDir,
			DefaultBranch: defaultBranch,
			BranchName:    branchName,
			AuthorName:    r.cfg.GitAuthorName,
			AuthorEmail:   r.cfg.GitAuthorEmail,
		})
	}
	containerDir, opened, err := r.gitClient.PrepareMultiRepoContainer(ctx, r.cfg.WorkspacesDir, t.ID, initial)
	if err != nil {
		return nil, opened, err
	}
	ws := &git.TaskWorkspace{
		TaskID:        t.ID,
		ProjectID:     t.ProjectID,
		Path:          containerDir,
		BranchName:    branchName,
		DefaultBranch: defaultBranch,
		BaseRepoDir:   baseRepoDir,
		AuthorName:    r.cfg.GitAuthorName,
		AuthorEmail:   r.cfg.GitAuthorEmail,
	}
	if len(opened) == 1 {
		ws.BaseCommit = opened[0].BaseCommit
		ws.BaseRef = opened[0].BaseRef
	}
	return ws, opened, nil
}

func (r *Runner) detectMultiRepoCodeChanges(ctx context.Context, containerDir string) (bool, string, error) {
	if r.gitClient == nil || strings.TrimSpace(containerDir) == "" {
		return false, "", nil
	}
	changes, err := r.gitClient.InspectMultiRepoChanges(ctx, containerDir)
	if err != nil {
		return false, "", err
	}
	if len(changes) == 0 {
		return false, "", nil
	}
	hasRuntimeChanges := false
	parts := make([]string, 0, len(changes))
	for _, ch := range changes {
		base := firstNonEmptyRunner(ch.Repo.BaseCommit, ch.Repo.BaseRef, ch.Repo.DefaultBranch, "main")
		docOnly := false
		if doc := verifyDocumentationChanges(ctx, ch.Repo.Path, base); doc != nil && doc.Passed {
			docOnly = true
		}
		if !docOnly {
			hasRuntimeChanges = true
		}
		summary := strings.TrimSpace(ch.DiffSummary)
		if summary == "" && len(ch.ChangedPaths) > 0 {
			summary = strings.Join(ch.ChangedPaths, ", ")
		}
		parts = append(parts, fmt.Sprintf("[%s] %s", ch.Repo.Slug, summary))
	}
	return hasRuntimeChanges, strings.Join(parts, "\n"), nil
}

func (r *Runner) multiRepoHasDirtyWorktrees(ctx context.Context, containerDir string) (bool, error) {
	repos, err := r.gitClient.DiscoverWorkspaceRepos(ctx, containerDir)
	if err != nil {
		return false, err
	}
	for _, repo := range repos {
		dirty, dErr := r.gitClient.WorktreeHasForeignChanges(ctx, repo.Path)
		if dErr != nil {
			return false, dErr
		}
		if dirty {
			return true, nil
		}
	}
	return false, nil
}

func (r *Runner) postExecutionMultiRepoGitFlow(ctx context.Context, ws *git.TaskWorkspace, t *task.Task, att *task.TaskAttempt, claim ClaimTaskResponse, compReq *CompleteAttemptRequest, lane string) {
	policy := executionpolicy.FromInstructions(t.Instructions).Restrict(claim.PublicationLimits)
	if policy.DenyPush {
		r.streamLogLine(ctx, att.ID, "system", "Task scope forbids publication; multi-repo local files retained without automatic commit, push or PR.")
		return
	}
	if lane != task.ExecutionCategoryCode || compReq.Status != task.AttemptStatusSucceeded || ws == nil || r.gitClient == nil {
		return
	}
	committed, err := r.gitClient.CommitChangedRepos(ctx, ws.Path, fmt.Sprintf("feat(%s): %s", t.ID, t.Title), r.cfg.GitAuthorName, r.cfg.GitAuthorEmail)
	if err != nil {
		compReq.Status = task.AttemptStatusFailed
		compReq.ErrorMessage = fmt.Sprintf("Failed to commit changed workspace repositories: %v", err)
		r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
		return
	}
	if len(committed) == 0 {
		r.streamLogLine(ctx, att.ID, "system", "Multi-repo workspace: no repository subfolders had changes to commit.")
		return
	}

	parts := make([]string, 0, len(committed))
	for i := range committed {
		item := &committed[i]
		if item.Repo.BaseRepoDir != "" && git.HasGitDir(item.Repo.BaseRepoDir) {
			defaultBranch := firstNonEmptyRunner(item.Repo.DefaultBranch, "main")
			conflictAttempt := att.AttemptNumber - 1
			if conflictAttempt < 0 {
				conflictAttempt = 0
			}
			reconcileRes, reconcileErr := r.gitClient.ReconcileTaskWorktree(ctx, git.ReconcileRequest{
				WorktreePath:        item.Repo.Path,
				BaseRepoDir:         item.Repo.BaseRepoDir,
				TargetBranch:        defaultBranch,
				Strategy:            git.ReconcileStrategyRebase,
				ConflictAttempt:     conflictAttempt,
				MaxConflictAttempts: 1,
				AbortOnBlocked:      true,
			})
			if reconcileErr != nil {
				if errors.Is(reconcileErr, git.ErrMergeConflict) && reconcileRes != nil {
					files := strings.Join(reconcileRes.ConflictFiles, ", ")
					if reconcileRes.NeedsBlockedEscalation {
						compReq.Status = task.AttemptStatusFailed
						compReq.ErrorMessage = fmt.Sprintf("Merge conflict unresolved after retry in %s (%s); escalate task to blocked for Owner decision (%s).", item.Repo.Slug, defaultBranch, files)
						r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
						return
					}
					compReq.Status = task.AttemptStatusFailed
					compReq.ErrorMessage = fmt.Sprintf("Reconcile conflict in %s (%s): %s; resolve in subfolder worktree and rerun tests before push.", item.Repo.Slug, defaultBranch, files)
					compReq.RequeueFeedback = fmt.Sprintf("Resolve merge conflict against %s inside subfolder '%s' for files: %s. Re-run relevant tests and commit before completing so Cuan can fast-forward push without a PR.", defaultBranch, item.Repo.Slug, files)
					r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
					return
				}
				compReq.Status = task.AttemptStatusFailed
				compReq.ErrorMessage = fmt.Sprintf("Pre-publish reconciliation failed in %s (%s): %v", item.Repo.Slug, defaultBranch, reconcileErr)
				r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
				return
			}
			if reconcileRes != nil && reconcileRes.HeadCommit != "" {
				item.CommitSHA = reconcileRes.HeadCommit
			}
		}
		summary := strings.TrimSpace(item.DiffSummary)
		if summary == "" && len(item.ChangedPaths) > 0 {
			summary = strings.Join(item.ChangedPaths, ", ")
		}
		parts = append(parts, fmt.Sprintf("[%s] %s (%s)\n%s", item.Repo.Slug, shortSHA(item.CommitSHA), item.BranchName, summary))
		r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Multi-repo commit ready in %s: %s (branch %s)", item.Repo.Slug, item.CommitSHA, item.BranchName))
	}

	compReq.DiffSummary = strings.Join(parts, "\n\n")
	compReq.CommitSHA = committed[0].CommitSHA
	compReq.BranchName = committed[0].BranchName
	if compReq.TestSummary == "" {
		compReq.TestSummary = task.NoProjectVerifierSummary
	}
	for i := range committed {
		item := committed[i]
		if len(committed) == 1 && claim.RepoOwner != "" && claim.RepoName != "" && strings.EqualFold(item.Repo.RepoName, claim.RepoName) {
			singleWS := *ws
			singleWS.Path = item.Repo.Path
			singleWS.BranchName = item.BranchName
			r.publishCleanTaskBranch(ctx, att, claim, compReq, &singleWS, item.Repo.DefaultBranch)
			continue
		}
		if err := r.publishCrossProjectRepo(ctx, claim.TaskAgent, item); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "conflict rebasing onto") {
				compReq.Status = task.AttemptStatusFailed
				compReq.ErrorMessage = fmt.Sprintf("Remote conflict pushing %s: %v", item.Repo.Slug, err)
				if att.AttemptNumber <= 1 {
					compReq.RequeueFeedback = fmt.Sprintf("Remote default branch moved ahead with a merge conflict while pushing '%s': %v. Fetch/rebase inside subfolder '%s', resolve the conflict cleanly, re-run relevant tests, commit, and finish so Cuan can fast-forward push without creating a PR.", item.Repo.Slug, err, item.Repo.Slug)
				}
				r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
				return
			}
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Cross-project publication for %s not confirmed: %v. Local commit %s is preserved.", item.Repo.Slug, err, shortSHA(item.CommitSHA)))
		} else {
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Cross-project publication confirmed for %s (%s on branch %s).", item.Repo.Slug, shortSHA(item.CommitSHA), item.BranchName))
		}
	}
}

func (r *Runner) publishCrossProjectRepo(ctx context.Context, capData *TaskAgentCapability, item git.MultiRepoChangeSummary) error {
	if capData == nil || strings.TrimSpace(capData.API) == "" || strings.TrimSpace(capData.Token) == "" {
		return fmt.Errorf("task capability unavailable for cross-project push")
	}
	projectRef := firstNonEmptyRunner(item.Repo.ProjectID, item.Repo.RepoName, item.Repo.Slug)
	if projectRef == "" {
		return fmt.Errorf("project identifier missing for %s", item.Repo.Slug)
	}
	payload, _ := json.Marshal(map[string]any{
		"branch":  item.BranchName,
		"slug":    item.Repo.Slug,
		"publish": true,
	})
	endpoint := strings.TrimRight(capData.API, "/") + "/workspace/projects/" + url.PathEscape(projectRef) + "/push"
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+capData.Token)
	req.Header.Set("Content-Type", "application/json")
	client := r.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func firstNonEmptyRunner(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
