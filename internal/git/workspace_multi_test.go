package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T, dir, branch, fileName, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", branch)
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", fileName)
	run("commit", "-m", "initial commit")
	return run("rev-parse", "HEAD")
}

func TestSafeRepoDirName_SanitizesTraversalAndGitSuffix(t *testing.T) {
	cases := []struct {
		repoName, name, projectID, want string
	}{
		{"termapi.git", "Termapi", "proj_1", "termapi"},
		{"../evil/path/dojo", "Dojo", "proj_2", "dojo"},
		{"", "Dracin API", "proj_3", "dracin-api"},
		{"..", "..", "proj_safe", "proj_safe"},
	}
	for _, tc := range cases {
		if got := SafeRepoDirName(tc.repoName, tc.name, tc.projectID); got != tc.want {
			t.Fatalf("SafeRepoDirName(%q, %q, %q) = %q, want %q", tc.repoName, tc.name, tc.projectID, got, tc.want)
		}
	}
}

func TestMultiRepoContainer_CrossProjectEditCommitsOnlyChangedRepo(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dracinBase := initTestGitRepo(t, filepath.Join(root, "sources", "dracin-api"), "main", "README.md", "dracin\n")
	termapiBase := initTestGitRepo(t, filepath.Join(root, "sources", "termapi"), "main", "routes.php", "old register route\n")
	dojoBase := initTestGitRepo(t, filepath.Join(root, "sources", "dojo"), "main", "magic-link.php", "dojo magic link contract\n")

	client := NewClient()
	wsBase := filepath.Join(root, "task-workspaces")

	// Start container bound initially to dracin-api (like msg_f8e5e79f).
	containerDir, initial, err := client.PrepareMultiRepoContainer(ctx, wsBase, "task-cross-1", []RepoSpec{{
		ProjectID:     "proj_dracin",
		Name:          "dracin-api",
		RepoName:      "dracin-api",
		BaseRepoDir:   filepath.Join(root, "sources", "dracin-api"),
		DefaultBranch: "main",
	}})
	if err != nil {
		t.Fatalf("PrepareMultiRepoContainer failed: %v", err)
	}
	if len(initial) != 1 || initial[0].Slug != "dracin-api" {
		t.Fatalf("unexpected initial repos: %+v", initial)
	}
	if !IsMultiRepoContainer(containerDir) || HasGitDir(containerDir) {
		t.Fatalf("expected container layout without root .git at %s", containerDir)
	}

	// Lazily open termapi and dojo on demand into the same container.
	termapiRepo, err := client.OpenRepoInContainer(ctx, containerDir, RepoSpec{
		ProjectID:     "proj_termapi",
		Name:          "termapi",
		RepoName:      "termapi",
		BaseRepoDir:   filepath.Join(root, "sources", "termapi"),
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("open termapi failed: %v", err)
	}
	if fi, statErr := os.Lstat(filepath.Join(termapiRepo.Path, ".git")); statErr != nil || !fi.Mode().IsRegular() {
		t.Fatalf("expected real git worktree (.git file) for zero-duplication disk usage, got err=%v mode=%v", statErr, fi.Mode())
	}
	dojoRepo, err := client.OpenRepoInContainer(ctx, containerDir, RepoSpec{
		ProjectID:     "proj_dojo",
		Name:          "dojo",
		RepoName:      "dojo",
		BaseRepoDir:   filepath.Join(root, "sources", "dojo"),
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("open dojo failed: %v", err)
	}

	// Reopening termapi must be idempotent and preserve BaseCommit.
	reopened, err := client.OpenRepoInContainer(ctx, containerDir, RepoSpec{
		ProjectID:     "proj_termapi",
		Name:          "termapi",
		RepoName:      "termapi",
		BaseRepoDir:   filepath.Join(root, "sources", "termapi"),
		DefaultBranch: "main",
	})
	if err != nil || !reopened.Reused || reopened.BaseCommit != termapiBase {
		t.Fatalf("expected idempotent reuse with preserved base %s, got %+v err=%v", termapiBase, reopened, err)
	}

	// Read dojo contract and edit ONLY termapi.
	if raw, rErr := os.ReadFile(filepath.Join(dojoRepo.Path, "magic-link.php")); rErr != nil || !strings.Contains(string(raw), "dojo magic link") {
		t.Fatalf("expected readable dojo contract inside container, got %q err=%v", string(raw), rErr)
	}
	if err := os.WriteFile(filepath.Join(termapiRepo.Path, "routes.php"), []byte("magic link only, /register disabled\n"), 0644); err != nil {
		t.Fatal(err)
	}

	changes, err := client.InspectMultiRepoChanges(ctx, containerDir)
	if err != nil {
		t.Fatalf("InspectMultiRepoChanges failed: %v", err)
	}
	if len(changes) != 1 || changes[0].Repo.Slug != "termapi" || !changes[0].HasUncommitted {
		t.Fatalf("expected ONLY termapi changed, got %+v", changes)
	}

	committed, err := client.CommitChangedRepos(ctx, containerDir, "feat(termapi): local magic link", "Buchin", "buchin@dropsugar.com")
	if err != nil {
		t.Fatalf("CommitChangedRepos failed: %v", err)
	}
	if len(committed) != 1 || committed[0].Repo.Slug != "termapi" || committed[0].CommitSHA == "" || committed[0].CommitSHA == termapiBase {
		t.Fatalf("expected ONLY termapi committed with new SHA, got %+v", committed)
	}

	// dracin-api and dojo must stay completely untouched on their original HEAD.
	dracinHead, _ := client.GetLatestCommitSHA(ctx, filepath.Join(containerDir, "dracin-api"))
	dojoHead, _ := client.GetLatestCommitSHA(ctx, filepath.Join(containerDir, "dojo"))
	if dracinHead != dracinBase || dojoHead != dojoBase {
		t.Fatalf("sibling repos were unexpectedly modified: dracin=%s (want %s) dojo=%s (want %s)", dracinHead, dracinBase, dojoHead, dojoBase)
	}
}

func TestMultiRepoContainer_EmptyStartOpensRepoOnDemand(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	termapiBase := initTestGitRepo(t, filepath.Join(root, "sources", "termapi"), "main", "app.txt", "v1\n")

	client := NewClient()
	containerDir, initial, err := client.PrepareMultiRepoContainer(ctx, filepath.Join(root, "ws"), "task-no-project", nil)
	if err != nil {
		t.Fatalf("empty PrepareMultiRepoContainer failed: %v", err)
	}
	if len(initial) != 0 || !IsMultiRepoContainer(containerDir) {
		t.Fatalf("expected empty container workspace, got repos=%+v isContainer=%v", initial, IsMultiRepoContainer(containerDir))
	}

	repo, err := client.OpenRepoInContainer(ctx, containerDir, RepoSpec{
		ProjectID:     "proj_termapi",
		Name:          "termapi",
		RepoName:      "termapi",
		BaseRepoDir:   filepath.Join(root, "sources", "termapi"),
		DefaultBranch: "main",
	})
	if err != nil || repo.BaseCommit != termapiBase {
		t.Fatalf("expected termapi opened lazily on demand, got %+v err=%v", repo, err)
	}
	discovered, err := client.DiscoverWorkspaceRepos(ctx, containerDir)
	if err != nil || len(discovered) != 1 || discovered[0].Slug != "termapi" {
		t.Fatalf("expected 1 discovered repo (termapi), got %+v err=%v", discovered, err)
	}
}

func TestDiscoverWorkspaceRepos_LegacySingleRepoCompatible(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	repoDir := filepath.Join(root, "legacy-task")
	head := initTestGitRepo(t, repoDir, "dev", "file.txt", "hello\n")

	client := NewClient()
	if IsMultiRepoContainer(repoDir) {
		t.Fatalf("legacy single-repo workspace must NOT be classified as container")
	}
	repos, err := client.DiscoverWorkspaceRepos(ctx, repoDir)
	if err != nil || len(repos) != 1 || repos[0].Path != repoDir || repos[0].HeadCommit != head {
		t.Fatalf("unexpected legacy discovery: %+v err=%v", repos, err)
	}
}
