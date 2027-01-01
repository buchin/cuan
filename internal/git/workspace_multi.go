package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
)

const MultiRepoManifestFile = ".cuan-workspace.json"

var multiRepoSlugRe = regexp.MustCompile(`[^a-z0-9._-]+`)

var multiRepoManifestMu sync.Mutex
var worktreeBaseMu sync.Mutex

// RepoSpec describes a registered synced repository that can be opened lazily
// inside a task's multi-repo container workspace (<ws>/<slug>/).
type RepoSpec struct {
	ProjectID     string `json:"project_id"`
	Name          string `json:"name,omitempty"`
	RepoName      string `json:"repo_name,omitempty"`
	RepoURL       string `json:"repo_url,omitempty"`
	BaseRepoDir   string `json:"base_repo_dir"`
	DefaultBranch string `json:"default_branch,omitempty"`
	BranchName    string `json:"branch_name,omitempty"`
	AuthorName    string `json:"author_name,omitempty"`
	AuthorEmail   string `json:"author_email,omitempty"`
}

// WorkspaceRepo describes one repository directory currently present in a
// task workspace (either a legacy single-repo root or a subfolder in a
// multi-repo container).
type WorkspaceRepo struct {
	ProjectID     string `json:"project_id,omitempty"`
	Name          string `json:"name,omitempty"`
	RepoName      string `json:"repo_name,omitempty"`
	RepoURL       string `json:"repo_url,omitempty"`
	Slug          string `json:"slug"`
	Path          string `json:"path"`
	BaseRepoDir   string `json:"base_repo_dir,omitempty"`
	BranchName    string `json:"branch_name,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	BaseRef       string `json:"base_ref,omitempty"`
	BaseCommit    string `json:"base_commit,omitempty"`
	HeadCommit    string `json:"head_commit,omitempty"`
	Reused        bool   `json:"reused,omitempty"`
}

// MultiRepoManifest persists the list of repositories opened inside a
// multi-repo task container directory.
type MultiRepoManifest struct {
	Version   int             `json:"version"`
	TaskID    string          `json:"task_id,omitempty"`
	Repos     []WorkspaceRepo `json:"repos"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// MultiRepoChangeSummary describes observed changes for one opened repository
// subfolder inside a multi-repo container workspace.
type MultiRepoChangeSummary struct {
	Repo             WorkspaceRepo `json:"repo"`
	HasUncommitted   bool          `json:"has_uncommitted"`
	HasCommittedDiff bool          `json:"has_committed_diff"`
	ChangedPaths     []string      `json:"changed_paths,omitempty"`
	DiffSummary      string        `json:"diff_summary,omitempty"`
	CommitSHA        string        `json:"commit_sha,omitempty"`
	BranchName       string        `json:"branch_name,omitempty"`
}

// SafeRepoDirName derives a safe, human-readable directory name for a project
// repository inside a multi-repo task container (e.g. "termapi", "dojo",
// "dracin-api").
func SafeRepoDirName(repoName, name, projectID string) string {
	for _, raw := range []string{repoName, name, projectID} {
		s := strings.ToLower(strings.TrimSpace(raw))
		s = strings.TrimSuffix(s, ".git")
		if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
			s = s[idx+1:]
		}
		s = multiRepoSlugRe.ReplaceAllString(s, "-")
		s = strings.Trim(s, "-._")
		if s != "" && s != "." && s != ".." {
			return s
		}
	}
	return "repo"
}

// IsMultiRepoContainer reports whether wsDir uses the multi-repo container
// layout (<ws>/<repo>/) instead of a legacy single-repo checkout (<ws>/.git).
func IsMultiRepoContainer(wsDir string) bool {
	if strings.TrimSpace(wsDir) == "" {
		return false
	}
	if HasGitDir(wsDir) {
		return false
	}
	if _, err := os.Stat(filepath.Join(wsDir, MultiRepoManifestFile)); err == nil {
		return true
	}
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if HasGitDir(filepath.Join(wsDir, entry.Name())) {
			return true
		}
	}
	return false
}

// LoadMultiRepoManifest reads .cuan-workspace.json if present.
func LoadMultiRepoManifest(containerDir string) (*MultiRepoManifest, error) {
	raw, err := os.ReadFile(filepath.Join(containerDir, MultiRepoManifestFile))
	if err != nil {
		return nil, err
	}
	var m MultiRepoManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", MultiRepoManifestFile, err)
	}
	return &m, nil
}

func saveMultiRepoManifest(containerDir string, m *MultiRepoManifest) error {
	m.Version = 1
	m.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", MultiRepoManifestFile, err)
	}
	target := filepath.Join(containerDir, MultiRepoManifestFile)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("write %s: %w", MultiRepoManifestFile, err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit %s: %w", MultiRepoManifestFile, err)
	}
	return nil
}

// PrepareMultiRepoContainer ensures a task container directory exists at
// <workspacesBaseDir>/<taskID> (without a root .git checkout) and lazily opens
// only the provided initialRepos inside <container>/<slug>/. Passing an empty
// initialRepos slice yields a clean empty container ready for on-demand opens.
func (c *Client) PrepareMultiRepoContainer(ctx context.Context, workspacesBaseDir, taskID string, initialRepos []RepoSpec) (string, []WorkspaceRepo, error) {
	if strings.TrimSpace(taskID) == "" {
		return "", nil, errors.New("task ID is required to prepare multi-repo workspace")
	}
	if strings.TrimSpace(workspacesBaseDir) == "" {
		workspacesBaseDir = filepath.Join("data", "workspaces")
	}
	if err := os.MkdirAll(workspacesBaseDir, 0755); err != nil {
		return "", nil, fmt.Errorf("create workspaces base dir: %w", err)
	}
	if absBase, err := filepath.Abs(workspacesBaseDir); err == nil {
		workspacesBaseDir = absBase
	}
	containerDir := filepath.Join(workspacesBaseDir, taskID)
	if HasGitDir(containerDir) {
		// Never clobber an existing legacy single-repo workspace.
		repos, err := c.DiscoverWorkspaceRepos(ctx, containerDir)
		return containerDir, repos, err
	}
	if err := os.MkdirAll(containerDir, 0755); err != nil {
		return "", nil, fmt.Errorf("create task container dir: %w", err)
	}

	multiRepoManifestMu.Lock()
	m, err := LoadMultiRepoManifest(containerDir)
	if err != nil {
		m = &MultiRepoManifest{Version: 1, TaskID: taskID, Repos: []WorkspaceRepo{}}
		if saveErr := saveMultiRepoManifest(containerDir, m); saveErr != nil {
			multiRepoManifestMu.Unlock()
			return "", nil, saveErr
		}
	}
	multiRepoManifestMu.Unlock()

	opened := make([]WorkspaceRepo, 0, len(initialRepos))
	for _, spec := range initialRepos {
		repo, openErr := c.OpenRepoInContainer(ctx, containerDir, spec)
		if openErr != nil {
			return containerDir, opened, openErr
		}
		opened = append(opened, *repo)
	}
	return containerDir, opened, nil
}

// OpenRepoInContainer lazily clones/reuses a synced repository inside
// <containerDir>/<slug>/ without touching sibling repositories in containerDir.
func (c *Client) OpenRepoInContainer(ctx context.Context, containerDir string, spec RepoSpec) (*WorkspaceRepo, error) {
	if strings.TrimSpace(containerDir) == "" {
		return nil, errors.New("container directory is required")
	}
	if strings.TrimSpace(spec.BaseRepoDir) == "" {
		return nil, fmt.Errorf("base repository path is required for project %q", firstNonEmpty(spec.Name, spec.ProjectID))
	}
	absContainer, err := filepath.Abs(containerDir)
	if err != nil {
		return nil, fmt.Errorf("resolve container directory: %w", err)
	}
	absBase, err := filepath.Abs(spec.BaseRepoDir)
	if err != nil {
		return nil, fmt.Errorf("resolve base repository directory: %w", err)
	}
	if !c.isGitRepoRoot(ctx, absBase) {
		return nil, fmt.Errorf("base repository '%s' is not a synced git repository root", absBase)
	}
	if HasGitDir(absContainer) {
		return nil, fmt.Errorf("workspace '%s' is a legacy single-repo checkout; cannot nest another repository directly inside it", absContainer)
	}
	if err := os.MkdirAll(absContainer, 0755); err != nil {
		return nil, fmt.Errorf("create container dir: %w", err)
	}

	multiRepoManifestMu.Lock()
	manifest, err := LoadMultiRepoManifest(absContainer)
	if err != nil {
		manifest = &MultiRepoManifest{Version: 1, TaskID: filepath.Base(absContainer), Repos: []WorkspaceRepo{}}
	}
	slug := SafeRepoDirName(spec.RepoName, spec.Name, spec.ProjectID)
	// Reuse existing entry for same project or resolve slug collisions cleanly.
	for _, existing := range manifest.Repos {
		if existing.ProjectID != "" && spec.ProjectID != "" && existing.ProjectID == spec.ProjectID && existing.Slug != "" {
			slug = existing.Slug
			break
		}
		if existing.Slug == slug && existing.ProjectID != "" && spec.ProjectID != "" && existing.ProjectID != spec.ProjectID {
			slug = SafeRepoDirName(spec.ProjectID, slug, "repo")
		}
	}
	multiRepoManifestMu.Unlock()

	defaultBranch := strings.TrimSpace(spec.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	branchName := strings.TrimSpace(spec.BranchName)
	if branchName == "" {
		taskID := strings.TrimSpace(manifest.TaskID)
		if taskID == "" {
			taskID = filepath.Base(absContainer)
		}
		branchName = fmt.Sprintf("task/%s", taskID)
	}
	authorName := firstNonEmpty(spec.AuthorName, "Buchin")
	authorEmail := firstNonEmpty(spec.AuthorEmail, "buchin@dropsugar.com")

	targetDir := filepath.Join(absContainer, slug)
	reused := false

	if HasGitDir(targetDir) {
		reused = true
	} else {
		// Ensure target does not linger as an empty non-git dir.
		if entries, readErr := os.ReadDir(targetDir); readErr == nil && len(entries) == 0 {
			_ = os.Remove(targetDir)
		}
		if err := c.addRepoWorktree(ctx, absBase, targetDir, branchName, defaultBranch); err != nil {
			return nil, fmt.Errorf("create worktree for %s in workspace: %w", slug, err)
		}
	}

	ws := &TaskWorkspace{
		BaseRepoDir:   absBase,
		TaskID:        firstNonEmpty(manifest.TaskID, filepath.Base(absContainer)),
		ProjectID:     spec.ProjectID,
		Path:          targetDir,
		BranchName:    branchName,
		DefaultBranch: defaultBranch,
		AuthorName:    authorName,
		AuthorEmail:   authorEmail,
	}

	if isGitWorktreeCheckout(targetDir) {
		ws.BaseRef = c.worktreeBaseRef(ctx, absBase, defaultBranch)
		if c.hasCommits(ctx, targetDir) {
			if head, hErr := c.GetLatestCommitSHA(ctx, targetDir); hErr == nil {
				ws.BaseCommit = head
			}
		}
	} else {
		baseRef, err := c.bindWorkspaceBase(ctx, absBase, targetDir, defaultBranch)
		if err != nil {
			return nil, err
		}
		ws.BaseRef = baseRef
		if c.hasCommits(ctx, targetDir) {
			if !reused {
				if err := c.checkoutRetainedTaskBranch(ctx, targetDir, branchName, ""); err != nil {
					return nil, err
				}
				_ = c.pinWorkspaceBase(ctx, ws)
			} else {
				if err := c.pinWorkspaceBase(ctx, ws); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := c.configureWorkspaceGitIdentity(targetDir, authorName, authorEmail); err != nil {
		return nil, err
	}
	if err := c.installBranchProtectionHook(targetDir, defaultBranch); err != nil {
		return nil, err
	}
	_ = c.excludeHarnessWorkspaceFiles(ctx, targetDir)
	_ = c.isolateBuildOutput(ctx, targetDir, absBase)
	c.linkWorkspaceDependencies(targetDir, absBase)

	headCommit, _ := c.GetLatestCommitSHA(ctx, targetDir)
	entry := WorkspaceRepo{
		ProjectID:     spec.ProjectID,
		Name:          firstNonEmpty(spec.Name, slug),
		RepoName:      firstNonEmpty(spec.RepoName, slug),
		RepoURL:       spec.RepoURL,
		Slug:          slug,
		Path:          targetDir,
		BaseRepoDir:   absBase,
		BranchName:    branchName,
		DefaultBranch: defaultBranch,
		BaseRef:       ws.BaseRef,
		BaseCommit:    ws.BaseCommit,
		HeadCommit:    headCommit,
		Reused:        reused,
	}

	// Preserve original BaseCommit when reusing an already-opened repo so diff
	// comparison keeps measuring from the commit where the task started.
	multiRepoManifestMu.Lock()
	defer multiRepoManifestMu.Unlock()
	freshManifest, loadErr := LoadMultiRepoManifest(absContainer)
	if loadErr != nil {
		freshManifest = &MultiRepoManifest{Version: 1, TaskID: manifest.TaskID, Repos: []WorkspaceRepo{}}
	}
	updated := false
	for i := range freshManifest.Repos {
		if freshManifest.Repos[i].Slug == slug || (spec.ProjectID != "" && freshManifest.Repos[i].ProjectID == spec.ProjectID) {
			if reused && freshManifest.Repos[i].BaseCommit != "" {
				entry.BaseCommit = freshManifest.Repos[i].BaseCommit
			}
			if reused && freshManifest.Repos[i].BranchName != "" {
				entry.BranchName = freshManifest.Repos[i].BranchName
			}
			freshManifest.Repos[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		freshManifest.Repos = append(freshManifest.Repos, entry)
	}
	if err := saveMultiRepoManifest(absContainer, freshManifest); err != nil {
		return nil, err
	}
	return &entry, nil
}

// DiscoverWorkspaceRepos returns all git repositories inside wsDir. For a
// legacy single-repo checkout (wsDir/.git), it returns that single root repo.
// For a multi-repo container, it merges .cuan-workspace.json metadata with any
// direct child directories containing a .git repository.
func (c *Client) DiscoverWorkspaceRepos(ctx context.Context, wsDir string) ([]WorkspaceRepo, error) {
	absDir, err := filepath.Abs(wsDir)
	if err != nil {
		return nil, err
	}
	if HasGitDir(absDir) {
		head, _ := c.GetLatestCommitSHA(ctx, absDir)
		branch := currentBranchOrEmpty(ctx, c.gitBinary, absDir)
		return []WorkspaceRepo{{
			Slug:       filepath.Base(absDir),
			Path:       absDir,
			BranchName: branch,
			HeadCommit: head,
		}}, nil
	}

	bySlug := make(map[string]WorkspaceRepo)
	var order []string
	if m, mErr := LoadMultiRepoManifest(absDir); mErr == nil && m != nil {
		for _, r := range m.Repos {
			if r.Slug == "" || !HasGitDir(filepath.Join(absDir, r.Slug)) {
				continue
			}
			r.Path = filepath.Join(absDir, r.Slug)
			if head, hErr := c.GetLatestCommitSHA(ctx, r.Path); hErr == nil && head != "" {
				r.HeadCommit = head
			}
			if r.BranchName == "" {
				r.BranchName = currentBranchOrEmpty(ctx, c.gitBinary, r.Path)
			}
			bySlug[r.Slug] = r
			order = append(order, r.Slug)
		}
	}
	entries, readErr := os.ReadDir(absDir)
	if readErr != nil && !os.IsNotExist(readErr) {
		return nil, readErr
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, exists := bySlug[e.Name()]; exists {
			continue
		}
		subPath := filepath.Join(absDir, e.Name())
		if !HasGitDir(subPath) {
			continue
		}
		head, _ := c.GetLatestCommitSHA(ctx, subPath)
		branch := currentBranchOrEmpty(ctx, c.gitBinary, subPath)
		bySlug[e.Name()] = WorkspaceRepo{
			Slug:          e.Name(),
			Name:          e.Name(),
			RepoName:      e.Name(),
			Path:          subPath,
			BranchName:    branch,
			DefaultBranch: "main",
			HeadCommit:    head,
		}
		order = append(order, e.Name())
	}
	sort.Strings(order)
	out := make([]WorkspaceRepo, 0, len(order))
	for _, slug := range order {
		out = append(out, bySlug[slug])
	}
	return out, nil
}

// InspectMultiRepoChanges scans every repository subfolder inside containerDir
// and returns ONLY repositories that have uncommitted edits or commits ahead of
// their recorded baseline/default branch.
func (c *Client) InspectMultiRepoChanges(ctx context.Context, containerDir string) ([]MultiRepoChangeSummary, error) {
	repos, err := c.DiscoverWorkspaceRepos(ctx, containerDir)
	if err != nil {
		return nil, err
	}
	var changed []MultiRepoChangeSummary
	for _, repo := range repos {
		changedPaths, listErr := c.ListChangedPaths(ctx, repo.Path)
		if listErr != nil {
			return nil, fmt.Errorf("list changed paths for %s: %w", repo.Slug, listErr)
		}
		hasUncommitted := len(changedPaths) > 0
		base := firstNonEmpty(repo.BaseCommit, repo.BaseRef, repo.DefaultBranch, "main")
		diffSummary := ""
		hasCommittedDiff := false
		if c.hasCommits(ctx, repo.Path) {
			if ds, dsErr := c.GetDiffSummary(ctx, repo.Path, base); dsErr == nil {
				diffSummary = strings.TrimSpace(ds)
				hasCommittedDiff = diffSummary != ""
			}
		}
		if !hasUncommitted && !hasCommittedDiff {
			continue
		}
		head, _ := c.GetLatestCommitSHA(ctx, repo.Path)
		changed = append(changed, MultiRepoChangeSummary{
			Repo:             repo,
			HasUncommitted:   hasUncommitted,
			HasCommittedDiff: hasCommittedDiff,
			ChangedPaths:     changedPaths,
			DiffSummary:      diffSummary,
			CommitSHA:        head,
			BranchName:       firstNonEmpty(repo.BranchName, currentBranchOrEmpty(ctx, c.gitBinary, repo.Path)),
		})
	}
	return changed, nil
}

// CommitChangedRepos commits explicit changed paths strictly inside repository
// subfolders that have uncommitted edits, leaving untouched sibling repos clean.
func (c *Client) CommitChangedRepos(ctx context.Context, containerDir, message, authorName, authorEmail string) ([]MultiRepoChangeSummary, error) {
	changes, err := c.InspectMultiRepoChanges(ctx, containerDir)
	if err != nil {
		return nil, err
	}
	out := make([]MultiRepoChangeSummary, 0, len(changes))
	for _, item := range changes {
		if len(item.ChangedPaths) > 0 {
			sha, cErr := c.CommitExplicitChanges(ctx, item.Repo.Path, item.ChangedPaths, message, authorName, authorEmail)
			if cErr != nil {
				return nil, fmt.Errorf("commit changes in %s: %w", item.Repo.Slug, cErr)
			}
			item.CommitSHA = sha
			item.HasUncommitted = false
			item.HasCommittedDiff = true
		}
		if item.DiffSummary == "" && c.hasCommits(ctx, item.Repo.Path) {
			base := firstNonEmpty(item.Repo.BaseCommit, item.Repo.BaseRef, item.Repo.DefaultBranch, "main")
			if ds, dsErr := c.GetDiffSummary(ctx, item.Repo.Path, base); dsErr == nil {
				item.DiffSummary = strings.TrimSpace(ds)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func currentBranchOrEmpty(ctx context.Context, gitBin, dir string) string {
	cmd := exec.CommandContext(ctx, gitBin, "-C", dir, "symbolic-ref", "--short", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isGitWorktreeCheckout(dir string) bool {
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && fi.Mode().IsRegular()
}

func (c *Client) worktreeBaseRef(ctx context.Context, baseRepoDir, defaultBranch string) string {
	if defaultBranch != "" {
		remoteRef := "refs/remotes/origin/" + defaultBranch
		if exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "show-ref", "--verify", "--quiet", remoteRef).Run() == nil {
			return "origin/" + defaultBranch
		}
		if exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+defaultBranch).Run() == nil {
			return defaultBranch
		}
	}
	return "HEAD"
}

func (c *Client) addRepoWorktree(ctx context.Context, baseRepoDir, targetDir, branchName, defaultBranch string) error {
	worktreeBaseMu.Lock()
	defer worktreeBaseMu.Unlock()

	_ = exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "prune").Run()
	startPoint := c.worktreeBaseRef(ctx, baseRepoDir, defaultBranch)

	branchExists := exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branchName).Run() == nil
	var cmd *exec.Cmd
	if !branchExists {
		cmd = exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "add", "-b", branchName, targetDir, startPoint)
	} else {
		cmd = exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "add", targetDir, branchName)
	}
	if out, err := cmd.CombinedOutput(); err == nil {
		return nil
	} else if branchExists {
		// If the branch is already checked out in another active worktree,
		// create a unique task worktree branch rather than failing.
		fallbackBranch := fmt.Sprintf("%s-%d", branchName, time.Now().UnixNano()%1000000)
		retryCmd := exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "add", "-b", fallbackBranch, targetDir, startPoint)
		if retryOut, retryErr := retryCmd.CombinedOutput(); retryErr == nil {
			return nil
		} else {
			_ = os.RemoveAll(targetDir)
			return fmt.Errorf("%s (%w)", agent.MaskSecrets(strings.TrimSpace(string(retryOut)), nil), retryErr)
		}
	} else {
		_ = os.RemoveAll(targetDir)
		return fmt.Errorf("%s (%w)", agent.MaskSecrets(strings.TrimSpace(string(out)), nil), err)
	}
}

// RemoveRepoWorktree detaches a multi-repo container subfolder worktree and
// prunes stale metadata from the shared base repository.
func (c *Client) RemoveRepoWorktree(ctx context.Context, baseRepoDir, worktreePath string) error {
	worktreeBaseMu.Lock()
	defer worktreeBaseMu.Unlock()

	if baseRepoDir != "" && HasGitDir(baseRepoDir) {
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "remove", "--force", worktreePath).Run()
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", baseRepoDir, "worktree", "prune").Run()
	}
	return os.RemoveAll(worktreePath)
}
