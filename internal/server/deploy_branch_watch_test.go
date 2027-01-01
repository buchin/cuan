package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.email=test@example.com", "-c", "user.name=Test"}, args...)
	cmd := exec.Command("git", full...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// deployWatchFixture creates a bare remote, a project checkout that tracks it,
// and a server wired to an in-memory deployment lane.
func deployWatchFixture(t *testing.T) (*Server, string, string, string) {
	t.Helper()
	return deployWatchFixtureWithMetadata(t, `{"cuan_settings":{"auto_deploy":true,"deploy_branch":"main"}}`)
}

func deployWatchFixtureWithMetadata(t *testing.T, metadata string) (*Server, string, string, string) {
	t.Helper()
	root := t.TempDir()

	// `git commit`/`fetch` may detach an automatic `gc --auto` that keeps
	// writing into .git after the command returns. The test then fails in
	// TempDir cleanup ("directory not empty") long after every assertion
	// passed. Disable auto maintenance for every git process this test starts.
	gitConfig := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(gitConfig, []byte("[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	remote := filepath.Join(root, "remote.git")
	gitRun(t, "", "init", "--bare", "-b", "main", remote)
	gitRun(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")

	// Commits are authored in a separate clone. The project checkout belongs to
	// the deployment pipeline, which fetches, resets and cleans in it.
	pusher := filepath.Join(root, "pusher")
	gitRun(t, "", "init", "-b", "main", pusher)
	if err := os.WriteFile(filepath.Join(pusher, "README.md"), []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, pusher, "add", ".")
	gitRun(t, pusher, "commit", "-m", "first commit")
	gitRun(t, pusher, "remote", "add", "origin", remote)
	gitRun(t, pusher, "push", "-u", "origin", "main")

	checkout := filepath.Join(root, "checkout")
	gitRun(t, "", "clone", remote, checkout)

	head := headSHA(t, pusher)

	cfg := &config.Config{ProjectsDir: root, AuthSecret: "test-secret-key-deployments-32byte"}
	pStore := project.NewMemoryStore()
	pSvc := project.NewService(pStore, git.NewClient(), cfg.AuthSecret, root)
	proj := &project.Project{
		ID:            "proj-deploy-watch",
		Name:          "Deploy Watch",
		DefaultBranch: "main",
		LocalPath:     checkout,
		ProjectType:   "custom",
		// Automatic deployment is opt-in; the watcher deploys only projects that
		// said so explicitly.
		Metadata:  json.RawMessage(metadata),
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := pStore.CreateProject(context.Background(), proj); err != nil {
		t.Fatalf("create project: %v", err)
	}

	s := &Server{
		cfg:                   cfg,
		projectSvc:            pSvc,
		projectDeploymentRepo: cuanDB.NewMemoryProjectDeploymentRepository(),
		// Run the pipeline inline: a background goroutine would still be writing
		// into the fixture repository when the test removes its temp directory.
		deployPipelineStarter: func(run func()) { run() },
	}
	return s, proj.ID, pusher, head
}

func headSHA(t *testing.T, dir string) string {
	t.Helper()
	return trimSHA(gitRun(t, dir, "rev-parse", "HEAD"))
}

func trimSHA(raw string) string {
	out := ""
	for _, r := range raw {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			break
		}
		out += string(r)
	}
	return out
}

func pushCommit(t *testing.T, pusher, message string) string {
	t.Helper()
	name := filepath.Join(pusher, "file.txt")
	if err := os.WriteFile(name, []byte(message+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, pusher, "add", ".")
	gitRun(t, pusher, "commit", "-m", message)
	gitRun(t, pusher, "push", "origin", "main")
	return headSHA(t, pusher)
}

func deploymentsFor(t *testing.T, s *Server, projectID string) []*cuanDB.ProjectDeployment {
	t.Helper()
	deps, err := s.projectDeploymentRepo.ListByProjectID(context.Background(), projectID, 50)
	if err != nil {
		t.Fatalf("list deployments: %v", err)
	}
	return deps
}

func environmentalFailureDep(sha string) *cuanDB.ProjectDeployment {
	// The activation lock message is the real evidence production recorded, and
	// it lives in the build step's log, not in the generic error message.
	return &cuanDB.ProjectDeployment{
		CommitSHA:    sha,
		Status:       cuanDB.DeploymentStatusFailed,
		ErrorMessage: "Build step failed",
		Steps: []cuanDB.ProjectDeploymentStep{{
			ID: "step-2", Name: "Compile & Build", Status: cuanDB.StepStatusFailed,
			Summary: "Build pipeline failed",
			Log:     "Another release holds the activation lock; waiting up to 5s for it to finish.\nERROR: the activation lock is still held after 5s; no release was switched.\n",
		}},
	}
}

func TestDeployBranchNeedsDeployment(t *testing.T) {
	const head = "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	const other = "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"

	dep := func(sha, status string) *cuanDB.ProjectDeployment {
		return &cuanDB.ProjectDeployment{CommitSHA: sha, Status: status}
	}
	environmentalFailure := environmentalFailureDep

	for _, tc := range []struct {
		name         string
		head         string
		deployments  []*cuanDB.ProjectDeployment
		liveSHA      string
		lastSuccess  string
		wantNeeds    bool
		wantReasonIn string
	}{
		{
			name: "head is the live release",
			head: head, liveSHA: head,
			wantNeeds: false, wantReasonIn: "live release",
		},
		{
			name: "head is the last successful deployment",
			head: head, lastSuccess: head,
			wantNeeds: false, wantReasonIn: "last successful",
		},
		{
			name: "deployment already in flight",
			head: head, deployments: []*cuanDB.ProjectDeployment{dep(head, cuanDB.DeploymentStatusBuilding)},
			wantNeeds: false, wantReasonIn: "in flight",
		},
		{
			name: "queued deployment covers the head",
			head: head, deployments: []*cuanDB.ProjectDeployment{dep(head, cuanDB.DeploymentStatusQueued)},
			wantNeeds: false, wantReasonIn: "in flight",
		},
		{
			name: "commit whose build genuinely failed is not retried",
			head: head, deployments: []*cuanDB.ProjectDeployment{dep(head, cuanDB.DeploymentStatusFailed)},
			wantNeeds: false, wantReasonIn: "not retried",
		},
		{
			name: "attempt interrupted by a restart is retried",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{{
				CommitSHA:    head,
				Status:       cuanDB.DeploymentStatusFailed,
				ErrorMessage: "Deployment timed out or interrupted by server restart",
			}},
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name: "two host failures still retry",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{
				environmentalFailure(head), environmentalFailure(head),
			},
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name: "three host failures stop automatic retries",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{
				environmentalFailure(head), environmentalFailure(head), environmentalFailure(head),
			},
			wantNeeds: false, wantReasonIn: "person must retry",
		},
		{
			name: "host failures on another commit do not spend this commit's budget",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{
				environmentalFailure(other), environmentalFailure(other), environmentalFailure(other),
			},
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name: "build that stalled on a busy host is retried",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{{
				CommitSHA:    head,
				Status:       cuanDB.DeploymentStatusFailed,
				ErrorMessage: "Build step failed",
				Steps: []cuanDB.ProjectDeploymentStep{{
					ID: "step-2", Name: "Compile & Build",
					Log: "build stalled: no output for 20m0s",
				}},
			}},
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name: "rollback to a previously deployed commit",
			head: head,
			deployments: []*cuanDB.ProjectDeployment{
				dep(head, cuanDB.DeploymentStatusSuccess),
				dep(other, cuanDB.DeploymentStatusSuccess),
			},
			liveSHA:   other,
			wantNeeds: true, wantReasonIn: "rolls back",
		},
		{
			name: "commit that was only superseded is free to deploy",
			head: head, deployments: []*cuanDB.ProjectDeployment{dep(head, cuanDB.DeploymentStatusCanceled)},
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name:      "commit with no deployment at all",
			head:      head,
			wantNeeds: true, wantReasonIn: "no deployment",
		},
		{
			name:      "empty head",
			head:      "",
			wantNeeds: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			needs, reason := deployBranchNeedsDeployment(tc.head, tc.deployments, tc.liveSHA, tc.lastSuccess)
			if needs != tc.wantNeeds {
				t.Fatalf("needs=%v (reason %q), want %v", needs, reason, tc.wantNeeds)
			}
			if tc.wantReasonIn != "" && !containsFold(reason, tc.wantReasonIn) {
				t.Fatalf("reason %q does not mention %q", reason, tc.wantReasonIn)
			}
		})
	}
}

func containsFold(haystack, needle string) bool {
	h := []rune(haystack)
	n := []rune(needle)
	if len(n) == 0 {
		return true
	}
	for i := 0; i+len(n) <= len(h); i++ {
		match := true
		for j := range n {
			a, b := h[i+j], n[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestGitRemoteBranchHeadReadsOrigin(t *testing.T) {
	s, _, checkout, head := deployWatchFixture(t)
	_ = s

	got, err := gitRemoteBranchHead(context.Background(), checkout, "main")
	if err != nil {
		t.Fatalf("read remote head: %v", err)
	}
	if got != head {
		t.Fatalf("remote head = %s, want %s", got, head)
	}

	if _, err := gitRemoteBranchHead(context.Background(), checkout, "missing-branch"); err == nil {
		t.Fatal("expected an error for a branch that does not exist on the remote")
	}
}

// A push that never produced a deployment must be deployed by the watcher, and
// the same head must not be deployed twice after that.
func TestReconcileDeployBranchesRecoversMissedPush(t *testing.T) {
	s, projectID, checkout, head := deployWatchFixture(t)
	ctx := context.Background()

	s.reconcileDeployBranches(ctx)

	deps := deploymentsFor(t, s, projectID)
	if len(deps) != 1 {
		t.Fatalf("expected exactly one deployment for the missed push, got %d", len(deps))
	}
	if deps[0].CommitSHA != head {
		t.Fatalf("deployment covers %s, want the branch head %s", deps[0].CommitSHA, head)
	}
	if deps[0].TriggerSource != cuanDB.TriggerSourceGitPush {
		t.Fatalf("trigger source = %s, want %s", deps[0].TriggerSource, cuanDB.TriggerSourceGitPush)
	}

	// Same head, second pass: nothing new.
	s.reconcileDeployBranches(ctx)
	if again := deploymentsFor(t, s, projectID); len(again) != 1 {
		t.Fatalf("watcher enqueued the same head twice: %d deployments", len(again))
	}

	// A genuinely new push is picked up.
	newHead := pushCommit(t, checkout, "second")
	s.reconcileDeployBranches(ctx)
	deps = deploymentsFor(t, s, projectID)
	if len(deps) != 2 {
		t.Fatalf("expected a deployment for the new push, got %d deployments", len(deps))
	}
	if deps[0].CommitSHA != newHead {
		t.Fatalf("newest deployment covers %s, want %s", deps[0].CommitSHA, newHead)
	}
}

// One push must never become two builds, however many automatic triggers see it.
func TestEnqueueProjectDeploymentDedupesAutomaticTriggers(t *testing.T) {
	s, projectID, checkout, head := deployWatchFixture(t)
	proj, _, err := s.resolveProjectDeployRepoDir(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	type result struct {
		id      string
		created bool
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func() {
			dep, created, err := s.enqueueProjectDeployment(ctx, proj, checkout, "main", head, "msg", "Git Webhook", cuanDB.TriggerSourceWebhook)
			if err != nil {
				results <- result{}
				return
			}
			results <- result{id: dep.ID, created: created}
		}()
	}

	createdCount := 0
	ids := map[string]bool{}
	for i := 0; i < 8; i++ {
		r := <-results
		if r.created {
			createdCount++
		}
		if r.id != "" {
			ids[r.id] = true
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected exactly one deployment to be created, got %d", createdCount)
	}
	if len(ids) != 1 {
		t.Fatalf("automatic triggers disagree about the deployment id: %v", ids)
	}
	if deps := deploymentsFor(t, s, projectID); len(deps) != 1 {
		t.Fatalf("expected one deployment row, got %d", len(deps))
	}

	// An explicit retry is an order, not a duplicate request.
	if _, created, err := s.enqueueProjectDeployment(ctx, proj, checkout, "main", head, "retry", "Workspace User", cuanDB.TriggerSourceManual); err != nil {
		t.Fatalf("manual retry: %v", err)
	} else if !created {
		t.Fatal("a manual retry of the same commit was treated as a duplicate")
	}
}

// A host that keeps failing (the production case was an activation lock that
// never cleared) must not make the watcher rebuild the same commit every cycle.
// The automatic budget is bounded; a person can still order a retry.
func TestAutomaticDeployHonorsSpentEnvironmentalRetryBudget(t *testing.T) {
	s, projectID, checkout, head := deployWatchFixture(t)
	ctx := context.Background()
	proj, _, err := s.resolveProjectDeployRepoDir(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < maxAutomaticEnvironmentalDeployRetries; i++ {
		dep := environmentalFailureDep(head)
		dep.ProjectID = projectID
		dep.Branch = "main"
		dep.TriggerSource = cuanDB.TriggerSourceGitPush
		dep.CreatedAt = time.Now().UTC()
		dep.UpdatedAt = time.Now().UTC()
		if err := s.projectDeploymentRepo.Create(ctx, dep); err != nil {
			t.Fatalf("record host failure %d: %v", i+1, err)
		}
	}

	deployments := deploymentsFor(t, s, projectID)
	if spent := deployEnvironmentalRetriesSpent(head, deployments); spent != maxAutomaticEnvironmentalDeployRetries {
		t.Fatalf("spent=%d, want %d", spent, maxAutomaticEnvironmentalDeployRetries)
	}
	if found, err := s.findDeploymentForCommit(ctx, projectID, head); err != nil {
		t.Fatal(err)
	} else if found == nil {
		t.Fatal("a commit that spent its automatic retries must be treated as covered")
	}

	// The watcher and a duplicate webhook delivery are automatic: neither may
	// start another build for a commit whose budget is gone.
	for _, source := range []string{cuanDB.TriggerSourceGitPush, cuanDB.TriggerSourceWebhook} {
		if _, created, err := s.enqueueProjectDeployment(ctx, proj, checkout, "main", head, "msg", "Deploy Watch", source); err != nil {
			t.Fatalf("%s enqueue: %v", source, err)
		} else if created {
			t.Fatalf("%s rebuilt a commit whose automatic retries were already spent", source)
		}
	}
	if deps := deploymentsFor(t, s, projectID); len(deps) != maxAutomaticEnvironmentalDeployRetries {
		t.Fatalf("expected no new deployment rows, got %d", len(deps))
	}

	// A human asking again is a deliberate order and must still deploy.
	if _, created, err := s.enqueueProjectDeployment(ctx, proj, checkout, "main", head, "retry", "Workspace User", cuanDB.TriggerSourceManual); err != nil {
		t.Fatalf("manual retry: %v", err)
	} else if !created {
		t.Fatal("a manual retry after the automatic budget was spent must still be allowed")
	}
}

func TestDeployBranchWatchInterval(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", defaultDeployBranchWatchInterval},
		{"45s", 45 * time.Second},
		{"10m", 10 * time.Minute},
		{"0", 0},
		{"off", 0},
		{"none", 0},
		{"nonsense", defaultDeployBranchWatchInterval},
	} {
		t.Setenv("CUAN_DEPLOY_BRANCH_WATCH_INTERVAL", tc.value)
		if got := DeployBranchWatchInterval(); got != tc.want {
			t.Errorf("CUAN_DEPLOY_BRANCH_WATCH_INTERVAL=%q: got %s, want %s", tc.value, got, tc.want)
		}
	}
}

// A project that never opted in is not deployed by the watcher, even though the
// webhook default would deploy a push it actually observed.
func TestReconcileDeployBranchesRequiresExplicitConsent(t *testing.T) {
	for _, metadata := range []string{
		`{"cuan_settings":{}}`,
		`{"cuan_settings":{"auto_deploy":false}}`,
	} {
		s, projectID, _, _ := deployWatchFixtureWithMetadata(t, metadata)
		s.reconcileDeployBranches(context.Background())
		if deps := deploymentsFor(t, s, projectID); len(deps) != 0 {
			t.Fatalf("metadata %s: watcher deployed %d time(s) without explicit auto deploy", metadata, len(deps))
		}
	}
}

// An unreadable remote is a broken deployment path and the log must say why,
// without copying a credential out of the remote URL.
func TestGitRemoteBranchHeadExplainsUnreadableRemote(t *testing.T) {
	dir := t.TempDir()
	gitRun(t, "", "init", "-b", "main", dir)
	gitRun(t, dir, "remote", "add", "origin", "https://x-access-token:ghp_secretvalue123@127.0.0.1:1/owner/repo.git")

	_, err := gitRemoteBranchHead(context.Background(), dir, "main")
	if err == nil {
		t.Fatal("expected an error for an unreachable remote")
	}
	msg := err.Error()
	if !strings.Contains(msg, "127.0.0.1") {
		t.Fatalf("error does not explain the failure: %q", msg)
	}
	if strings.Contains(msg, "ghp_secretvalue123") || strings.Contains(msg, "x-access-token") {
		t.Fatalf("error leaked the credential: %q", msg)
	}
}

func TestRedactGitCredentials(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"fatal: https://user:pass@github.com/o/r.git not found", "fatal: https://***@github.com/o/r.git not found"},
		{"https://x-access-token:ghp_abcdef123456@github.com/o/r.git", "https://***@github.com/o/r.git"},
		{"token ghp_abcdef123456 rejected", "token *** rejected"},
		{"https://github.com/o/r.git", "https://github.com/o/r.git"},
	} {
		if got := redactGitCredentials(tc.in); got != tc.want {
			t.Errorf("redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestGitRemoteBranchHeadWithTokenUsesGitHubHeaderEnv(t *testing.T) {
	binDir := t.TempDir()
	envOut := filepath.Join(t.TempDir(), "git-env.txt")
	wantSHA := strings.Repeat("a", 40)
	script := "#!/bin/sh\nenv > \"" + envOut + "\"\nprintf '%s\\trefs/heads/main\\n' '" + wantSHA + "'\n"
	gitShim := filepath.Join(binDir, "git")
	if err := os.WriteFile(gitShim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	got, err := gitRemoteBranchHeadWithToken(context.Background(), t.TempDir(), "main", "ghp_secret_fixture_token")
	if err != nil {
		t.Fatalf("gitRemoteBranchHeadWithToken failed: %v", err)
	}
	if got != wantSHA {
		t.Fatalf("got head %q, want %q", got, wantSHA)
	}
	captured, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(captured)
	if !strings.Contains(envText, "GIT_CONFIG_COUNT=1") ||
		!strings.Contains(envText, "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader") ||
		!strings.Contains(envText, "GIT_CONFIG_VALUE_0=Authorization: Basic ") {
		t.Fatalf("expected GitHub extraheader auth env vars, got:\n%s", envText)
	}
}

func TestDeploymentFailureIsEnvironmentalIgnoresPassingTestNamesAndRealTestFailures(t *testing.T) {
	// Production regression (e4ff7fb / c1a208b): passing tests whose names contain
	// "timeout" or "server restart" preceded a real failing assertion (`not ok` + `# fail 1`).
	// It must NOT be classified as environmental and retried endlessly.
	testFail := &cuanDB.ProjectDeployment{
		CommitSHA:    strings.Repeat("c", 40),
		Status:       cuanDB.DeploymentStatusFailed,
		ErrorMessage: "Build step failed",
		Steps: []cuanDB.ProjectDeploymentStep{{
			ID: "step-2", Name: "Compile & Build", Status: cuanDB.StepStatusFailed,
			Summary: "Build pipeline failed",
			Log: strings.Join([]string{
				"ok 10 - handles timeout cleanly",
				"ok 11 - survives server restart without losing state",
				"not ok 521 - 4. S61-T3: Progressive Disclosure SlideDrawer Integration",
				"AssertionError: InboxView.tsx must render SlideDrawer",
				"# fail 1",
				"Repository deploy script returned error: exit status 1",
			}, "\n"),
		}},
	}
	if deploymentFailureIsEnvironmental(testFail) {
		t.Fatal("deterministic test failure must not be retried as environmental")
	}

	// Genuine activation-lock failure in the tail must still be environmental.
	if !deploymentFailureIsEnvironmental(environmentalFailureDep(strings.Repeat("d", 40))) {
		t.Fatal("activation lock failure must remain environmental")
	}

	// Failure headline extracts the concrete failing test line instead of generic "Build step failed".
	if got := deploymentFailureHeadline(testFail); !strings.Contains(got, "not ok 521") {
		t.Fatalf("expected headline to include failing test line, got %q", got)
	}
}
