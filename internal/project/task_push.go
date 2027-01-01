package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
)

var ErrGitHubConnectionRequired = errors.New("Connect GitHub in Settings to save this task branch")

// PushNativeTaskBranch uses the server-derived execution root and saved branch.
// It never prepares a second worktree or uses ambient developer credentials.
func (s *Service) PushNativeTaskBranch(ctx context.Context, taskID, projectID, instructions, workspace, branch string, publish bool, title string) (string, *git.PullRequestResult, error) {
	if executionpolicy.FromInstructions(instructions).DenyPush {
		return "", nil, errors.New("This task scope forbids pushing. Local work is preserved")
	}
	p, err := s.TaskContext(ctx, projectID, instructions)
	if err != nil {
		return "", nil, err
	}
	if isLocalRepositoryURL(p.RepoURL) {
		// Archive tasks commit into the project's local object store, so the
		// latest workspace commit is already the durable task result. There is
		// no GitHub remote to push to and no pull request to open.
		commit, err := s.gitClient.GetLatestCommitSHA(ctx, workspace)
		if err != nil {
			return "", nil, err
		}
		return commit, nil, nil
	}
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return "", nil, err
	}
	token, err := s.repositoryToken(ctx, current.EncryptedToken)
	if err != nil {
		return "", nil, err
	}
	if token == "" {
		return "", nil, ErrGitHubConnectionRequired
	}
	settings := SettingsFromMetadata(current.Metadata)
	policy := executionpolicy.FromInstructions(instructions)
	if publish && settings.AutoDeploy != nil && *settings.AutoDeploy && !policy.DenyDeploy && p.DefaultBranch != "" {
		head, headErr := s.gitClient.GetLatestCommitSHA(ctx, workspace)
		if headErr != nil || !git.IsCommitHash(head) {
			return "", nil, errors.New("Task commit is unavailable for direct default-branch push")
		}
		// Small-team no-PR workflow: fast-forward straight to defaultBranch.
		// If remote defaultBranch moved ahead, fetch + rebase cleanly and retry
		// (never force-push, never silently bury work in a forgotten PR).
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			directErr := s.gitClient.PushCommitToBranch(ctx, workspace, p.RepoURL, p.DefaultBranch, head, token)
			if directErr == nil {
				_, _ = s.gitClient.DeleteRemoteBranchIfMerged(ctx, workspace, p.RepoURL, branch, p.DefaultBranch, token)
				return head, nil, nil
			}
			if !errors.Is(directErr, git.ErrRemoteBranchDiverged) {
				return "", nil, directErr
			}
			lastErr = directErr
			rebased, rebaseErr := s.gitClient.FetchAndRebaseOntoRemoteBranch(ctx, workspace, p.RepoURL, p.DefaultBranch, token)
			if rebaseErr != nil {
				return "", nil, rebaseErr
			}
			head = rebased
		}
		return "", nil, lastErr
	}
	commit, err := s.gitClient.PushExecutionBranch(ctx, workspace, p.RepoURL, branch, p.DefaultBranch, token)
	if errors.Is(err, git.ErrRemoteBranchDiverged) {
		// Baseline reconciliation may rebase a retained checkpoint. Save its
		// exact source with the existing immutable-ref protocol; never overwrite
		// the old task branch or create a PR referring to that older source.
		source, sourceErr := s.gitClient.GetLatestCommitSHA(ctx, workspace)
		if sourceErr != nil {
			return "", nil, sourceErr
		}
		commit, sourceErr = s.gitClient.PushExecutionSource(ctx, workspace, p.RepoURL, branch, p.DefaultBranch, source, token)
		return commit, nil, sourceErr
	}
	if err != nil || !publish {
		return commit, nil, err
	}
	owner, repo, err := git.ParseGitHubURL(p.RepoURL)
	if err != nil {
		return commit, nil, err
	}
	// A PR is optional publication metadata; failure must not misreport a
	// confirmed push. Strip frozen project/environment snapshots from its body.
	pr, _ := s.gitClient.CreateOrUpdatePullRequest(ctx, git.PullRequestRequest{
		Owner: owner, Repo: repo, HeadBranch: branch, BaseBranch: p.DefaultBranch,
		Title: fmt.Sprintf("Task %s: %s", taskID, title), Description: TaskScopeInstructions(instructions), Token: token,
	})
	return commit, pr, nil
}

// CleanupMergedRemoteTaskBranches deletes remote refs/heads/task/* branches on
// the project's configured repository ONLY when their tip commit is already an
// ancestor of the project's default branch.
func (s *Service) CleanupMergedRemoteTaskBranches(ctx context.Context, projectID string) ([]string, error) {
	if s.store == nil || s.gitClient == nil || strings.TrimSpace(projectID) == "" || IsSystemProjectID(projectID) {
		return nil, nil
	}
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil || current == nil || current.IsArchived || strings.TrimSpace(current.RepoURL) == "" || isLocalRepositoryURL(current.RepoURL) {
		return nil, nil
	}
	if strings.TrimSpace(current.LocalPath) == "" || !git.HasGitDir(current.LocalPath) {
		return nil, nil
	}
	token, err := s.repositoryToken(ctx, current.EncryptedToken)
	if err != nil || strings.TrimSpace(token) == "" {
		return nil, err
	}
	defaultBranch := strings.TrimSpace(current.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	return s.gitClient.DeleteMergedRemoteTaskBranches(ctx, current.LocalPath, current.RepoURL, defaultBranch, token)
}

// TaskPushResult describes the commit and destination ref pushed by PushTaskBranchWithDetails.
type TaskPushResult struct {
	CommitSHA string
	Branch    string
	RemoteRef string
	RepoURL   string
}

func (s *Service) PushTaskBranch(ctx context.Context, taskID, projectID, instructions string) (string, error) {
	res, err := s.PushTaskBranchWithDetails(ctx, taskID, projectID, instructions)
	return res.CommitSHA, err
}

// PushTaskBranchWithDetails pushes the bound task work (or initial default branch commit for a newly created blank repo) and returns the pushed commit SHA, branch, and canonical remote ref.
func (s *Service) PushTaskBranchWithDetails(ctx context.Context, taskID, projectID, instructions string) (TaskPushResult, error) {
	if executionpolicy.FromInstructions(instructions).DenyPush {
		return TaskPushResult{}, errors.New("This task scope forbids pushing. Local work is preserved")
	}
	p, err := s.TaskContext(ctx, projectID, instructions)
	if err != nil {
		return TaskPushResult{}, err
	}
	if p.RepoURL == "" {
		return TaskPushResult{}, errors.New("This task has no connected repository")
	}
	workspace, err := s.TaskExecutionWorkspace(ctx, taskID, instructions, p)
	if err != nil {
		return TaskPushResult{}, err
	}
	defaultBranch := strings.TrimSpace(p.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if isLocalRepositoryURL(p.RepoURL) {
		sha, shaErr := s.gitClient.GetLatestCommitSHA(ctx, workspace)
		if shaErr != nil {
			return TaskPushResult{}, shaErr
		}
		return TaskPushResult{CommitSHA: sha, Branch: defaultBranch, RemoteRef: "refs/heads/" + defaultBranch, RepoURL: p.RepoURL}, nil
	}
	source, err := filepath.EvalSymlinks(p.LocalPath)
	if err != nil {
		return TaskPushResult{}, err
	}
	branch := "cuan/task-" + func() string {
		sum := sha256.Sum256([]byte(taskID + "\x00" + source))
		return hex.EncodeToString(sum[:])
	}()
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return TaskPushResult{}, err
	}
	token, err := s.repositoryToken(ctx, current.EncryptedToken)
	if err != nil {
		return TaskPushResult{}, err
	}
	if token == "" {
		return TaskPushResult{}, ErrGitHubConnectionRequired
	}
	if workspace == p.LocalPath && p.DefaultBranch != "" {
		headBranch, bErr := exec.CommandContext(ctx, "git", "-C", workspace, "symbolic-ref", "--short", "HEAD").Output()
		if bErr == nil && strings.TrimSpace(string(headBranch)) == p.DefaultBranch {
			sha, pushErr := s.gitClient.PushInitialDefaultBranch(ctx, workspace, p.RepoURL, p.DefaultBranch, token)
			if pushErr != nil {
				return TaskPushResult{}, pushErr
			}
			return TaskPushResult{CommitSHA: sha, Branch: p.DefaultBranch, RemoteRef: "refs/heads/" + p.DefaultBranch, RepoURL: p.RepoURL}, nil
		}
	}
	sha, pushErr := s.gitClient.PushBoundBranch(ctx, workspace, p.RepoURL, branch, token)
	if pushErr != nil {
		return TaskPushResult{}, pushErr
	}
	return TaskPushResult{CommitSHA: sha, Branch: branch, RemoteRef: "refs/heads/" + branch, RepoURL: p.RepoURL}, nil
}

// ConnectEmptyRepository binds a newly created/empty GitHub repository to a
// blank project without changing its WorkspaceRevision so in-flight bound tasks
// immediately see the connected repository.
func (s *Service) ConnectEmptyRepository(ctx context.Context, projectID, repoURL, defaultBranch string) (*ProjectResponse, error) {
	owner, repo, err := git.ParseGitHubURL(repoURL)
	if err != nil {
		return nil, err
	}
	canonical := fmt.Sprintf("https://github.com/%s/%s", owner, repo)
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if existing := strings.TrimSuffix(strings.TrimSpace(current.RepoURL), ".git"); existing != "" && !strings.EqualFold(existing, canonical) {
		return nil, ErrProjectAlreadyExists
	}
	branch := strings.TrimSpace(defaultBranch)
	if branch == "" {
		branch = current.DefaultBranch
	}
	if branch == "" {
		branch = "main"
	}
	current.RepoURL = canonical
	current.RepoOwner = owner
	current.RepoName = repo
	current.DefaultBranch = branch
	current.CloneStatus = "connected"
	current.LastError = ""
	if err := s.store.UpdateProject(ctx, current); err != nil {
		return nil, err
	}
	if current.LocalPath != "" {
		_ = s.gitClient.BindReleaseOrigin(ctx, current.LocalPath, canonical)
	}
	return current.ToResponse(), nil
}

// PushProjectBranch pushes a branch from the project's local workspace
// using the server-stored GitHub connection token.
func (s *Service) PushProjectBranch(ctx context.Context, projectID, branch string, allowDefault bool) (string, string, error) {
	return s.pushProjectBranch(ctx, projectID, branch, "", "", allowDefault)
}

func terminalDestinationBranch(branch, defaultBranch string) (string, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = strings.TrimSpace(defaultBranch)
	}
	if branch == "" {
		return "", errors.New("The project has no configured default branch")
	}
	return branch, nil
}

func (s *Service) PushProjectTerminalBranch(ctx context.Context, projectID, branch, commit, scope string, allowDefault bool) (string, string, error) {
	if !git.IsCommitHash(commit) {
		return "", "", errors.New("An exact terminal commit is required")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		current, err := s.store.GetProject(ctx, projectID)
		if err != nil {
			return "", "", err
		}
		if current == nil {
			return "", "", ErrProjectNotFound
		}
		branch = current.DefaultBranch
	}
	branch, err := terminalDestinationBranch(branch, "")
	if err != nil {
		return "", "", err
	}
	return s.pushProjectBranch(ctx, projectID, branch, commit, scope, allowDefault)
}

// PushProjectTerminalWorkspaceBranch publishes the exact HEAD from an
// authenticated Owner terminal task's execution workspace.
func (s *Service) PushProjectTerminalWorkspaceBranch(ctx context.Context, projectID, branch, commit, workspace string, allowDefault bool) (string, string, error) {
	if !git.IsCommitHash(commit) || strings.TrimSpace(workspace) == "" {
		return "", "", errors.New("An exact terminal commit and task workspace are required")
	}
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return "", "", err
	}
	if current == nil {
		return "", "", ErrProjectNotFound
	}
	if strings.TrimSpace(current.RepoURL) == "" {
		return "", "", errors.New("This project has no connected repository")
	}
	token, err := s.repositoryToken(ctx, current.EncryptedToken)
	if err != nil {
		return "", "", err
	}
	if token == "" {
		return "", "", ErrGitHubConnectionRequired
	}
	branch, err = terminalDestinationBranch(branch, current.DefaultBranch)
	if err != nil {
		return "", "", err
	}
	if err := s.gitClient.PushProjectTerminalHead(ctx, workspace, current.RepoURL, branch, current.DefaultBranch, commit, token, allowDefault); err != nil {
		return strings.TrimSpace(branch), commit, err
	}
	return strings.TrimSpace(branch), commit, nil
}

func (s *Service) pushProjectBranch(ctx context.Context, projectID, branch, terminalCommit, scope string, allowDefault bool) (string, string, error) {
	current, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return "", "", err
	}
	if current == nil {
		return "", "", ErrProjectNotFound
	}
	if strings.TrimSpace(current.RepoURL) == "" {
		return "", "", errors.New("This project has no connected repository")
	}
	workDir := strings.TrimSpace(current.LocalPath)
	if workDir == "" || terminalCommit != "" {
		if wd, wdErr := s.projectTerminalWorkspace(ctx, projectID, current.ToResponse(), scope, scope == ""); wdErr == nil {
			workDir = strings.TrimSpace(wd)
		} else if scope != "" {
			return "", "", wdErr
		}
	}
	if workDir == "" {
		return "", "", errors.New("This project has no local workspace")
	}
	token, err := s.repositoryToken(ctx, current.EncryptedToken)
	if err != nil {
		return "", "", err
	}
	if token == "" {
		return "", "", ErrGitHubConnectionRequired
	}
	targetBranch := strings.TrimSpace(branch)
	if targetBranch == "" {
		out, symErr := exec.CommandContext(ctx, "git", "-C", workDir, "symbolic-ref", "--short", "HEAD").Output()
		if symErr != nil {
			return "", "", errors.New("Unable to determine current branch in project workspace")
		}
		targetBranch = strings.TrimSpace(string(out))
	}
	if terminalCommit != "" {
		err := s.gitClient.PushProjectTerminalHead(ctx, workDir, current.RepoURL, targetBranch, current.DefaultBranch, terminalCommit, token, allowDefault)
		return targetBranch, terminalCommit, err
	}
	commit, err := s.gitClient.PushProjectBranch(ctx, workDir, current.RepoURL, targetBranch, current.DefaultBranch, token, allowDefault)
	if err != nil {
		return targetBranch, "", err
	}
	return targetBranch, commit, nil
}

// FetchProjectTerminalBranch refreshes a remote tracking ref in the repository
// shared by the project's terminal worktrees.
func (s *Service) FetchProjectTerminalBranch(ctx context.Context, projectID, branch string) (string, string, error) {
	p, err := s.store.GetProject(ctx, projectID)
	if err != nil || p == nil || p.RepoURL == "" || s.gitClient == nil {
		return "", "", errors.New("Project repository connection is unavailable")
	}
	token, err := s.repositoryToken(ctx, p.EncryptedToken)
	if err != nil || token == "" {
		return "", "", ErrGitHubConnectionRequired
	}
	if branch == "" {
		branch = p.DefaultBranch
	}
	workDir, err := s.ensureRepositorySource(ctx, p.ToResponse())
	if err != nil {
		return "", "", err
	}
	if err := s.gitClient.FetchBoundBranch(ctx, workDir, p.RepoURL, branch, token); err != nil {
		return "", "", err
	}
	out, err := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "--verify", "refs/remotes/origin/"+branch).Output()
	if err != nil {
		return "", "", errors.New("Fetched branch has no readable commit")
	}
	return branch, strings.TrimSpace(string(out)), nil
}
