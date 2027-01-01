package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const (
	// defaultDeployBranchWatchInterval is how often the branch head of each
	// deploy-enabled project is compared with what has actually been deployed.
	defaultDeployBranchWatchInterval = 3 * time.Minute

	// deployBranchWatchTimeout bounds one remote query. A slow or unreachable
	// remote must not hold the whole cycle.
	deployBranchWatchTimeout = 25 * time.Second

	// deployWatchErrorLogInterval throttles per-project failures so a private
	// repository with an expired credential cannot fill the log every cycle.
	deployWatchErrorLogInterval = 30 * time.Minute

	// maxAutomaticEnvironmentalDeployRetries bounds how many times an automatic
	// trigger may rebuild one commit whose deployments failed for host reasons
	// (interrupted, timed out, stalled, release lock held). Those failures say
	// nothing about the commit, so one retry is honest. Endless retries are not:
	// a host that never releases its lock must be repaired by a person, and a
	// watcher that keeps rebuilding would deploy forever every interval.
	maxAutomaticEnvironmentalDeployRetries = 3

	// deployRetriesExhaustedReason is both the log line and the machine-readable
	// decision for a commit that spent its automatic retry budget. Callers match
	// on it to log once instead of every watch cycle.
	deployRetriesExhaustedReason = "this commit already used its automatic retries after host failures; a person must retry it"
)

// DeployBranchWatchInterval reads CUAN_DEPLOY_BRANCH_WATCH_INTERVAL. "0", "off"
// or "none" disables the watcher, which is only appropriate where pushes always
// deliver a webhook and losing one is acceptable.
func DeployBranchWatchInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CUAN_DEPLOY_BRANCH_WATCH_INTERVAL"))
	if raw == "" {
		return defaultDeployBranchWatchInterval
	}
	switch strings.ToLower(raw) {
	case "0", "0s", "off", "none", "never":
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return defaultDeployBranchWatchInterval
}

// isAutomaticDeployTrigger reports whether a trigger describes a push rather
// than a person asking for one deployment. Only automatic triggers are deduped
// by commit: an explicit retry of the same commit is a deliberate order.
func isAutomaticDeployTrigger(triggerSource string) bool {
	switch triggerSource {
	case cuanDB.TriggerSourceWebhook, cuanDB.TriggerSourceGitPush:
		return true
	}
	return false
}

// lockDeployEnqueue serializes admission and queue promotion for a project.
func (s *Server) lockDeployEnqueue(projectID string) func() {
	value, _ := s.deployEnqueueLocks.LoadOrStore(projectID, make(chan struct{}, 1))
	mu := value.(chan struct{})
	mu <- struct{}{}
	return func() { <-mu }
}

// findDeploymentForCommit returns the deployment that already covers a commit,
// ignoring canceled ones: a canceled deployment was superseded, so that commit
// is free to deploy again (a rollback, for example).
//
// An environmental failure normally does not cover the commit, because another
// attempt is exactly what it needs. Once that commit has spent its automatic
// retries, however, the failures are the only evidence there is and rebuilding
// would repeat the same host problem forever. Returning the last one lets an
// automatic trigger acknowledge the commit without creating a new deployment.
// hasActiveNativeRelease reports whether this project already has a queued or
// running native_release attempt or launch. Automatic triggers (webhook and
// branch watcher) yield to it instead of starting a second build that collides
// during service activation. Any newer commit pushed during the release is
// picked up automatically by the branch watcher once the release finishes.
func (s *Server) hasActiveNativeRelease(ctx context.Context, projectID string) bool {
	if s.taskSvc == nil || strings.TrimSpace(projectID) == "" {
		return false
	}
	items, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{
		ProjectID: projectID,
		Status:    task.TaskStatusDoing,
		Limit:     20,
	})
	if err != nil {
		return false
	}
	for _, item := range items {
		if item == nil {
			continue
		}
		if item.LatestAttempt != nil &&
			item.LatestAttempt.Kind == "native_release" &&
			(item.LatestAttempt.Status == task.AttemptStatusRunning || item.LatestAttempt.Status == task.AttemptStatusQueued) {
			return true
		}
		if item.Launch != nil &&
			item.Launch.Kind == "native_release" &&
			(item.Launch.State == "queued" || item.Launch.State == "claimed" || item.Launch.State == "started") {
			return true
		}
	}
	return false
}

func (s *Server) findDeploymentForCommit(ctx context.Context, projectID, commitSHA string) (*cuanDB.ProjectDeployment, error) {
	if s.projectDeploymentRepo == nil || strings.TrimSpace(commitSHA) == "" {
		return nil, nil
	}
	deployments, err := s.projectDeploymentRepo.ListByProjectID(ctx, projectID, 100)
	if err != nil {
		return nil, err
	}
	budgetSpent := deployEnvironmentalRetriesSpent(commitSHA, deployments) >= maxAutomaticEnvironmentalDeployRetries
	for _, d := range deployments {
		if d == nil || d.Status == cuanDB.DeploymentStatusCanceled {
			// Superseded work is free to run again.
			continue
		}
		if deploymentFailureIsEnvironmental(d) {
			if budgetSpent && strings.EqualFold(d.CommitSHA, commitSHA) {
				// The automatic retry budget for this commit is gone; treat the
				// recorded failure as its deployment so no new build starts.
				return d, nil
			}
			// An interrupted attempt says nothing about the commit.
			continue
		}
		if strings.EqualFold(d.CommitSHA, commitSHA) {
			return d, nil
		}
	}
	return nil, nil
}

// findSucceededDeploymentForCommit returns an already-succeeded deployment for
// (projectID, commitSHA), ignoring excludeDepID so an active automatic run
// never matches itself. Shared by DeployCoordinator and the webhook pipeline
// so neither re-builds a commit the other already deployed.
func (s *Server) findSucceededDeploymentForCommit(ctx context.Context, projectID, commitSHA, excludeDepID string) (*cuanDB.ProjectDeployment, error) {
	if s.projectDeploymentRepo == nil || strings.TrimSpace(projectID) == "" || strings.TrimSpace(commitSHA) == "" {
		return nil, nil
	}
	deployments, err := s.projectDeploymentRepo.ListByProjectID(ctx, projectID, 100)
	if err != nil {
		return nil, err
	}
	for _, d := range deployments {
		if d == nil || d.ID == excludeDepID {
			continue
		}
		if d.Status == cuanDB.DeploymentStatusSuccess && strings.EqualFold(d.CommitSHA, commitSHA) {
			return d, nil
		}
	}
	return nil, nil
}

// deployEnvironmentalRetriesSpent counts the automatic attempts already burned
// on one commit by host-side failures. Canceled rows are ignored: a superseded
// deployment never ran, so it spent nothing.
func deployEnvironmentalRetriesSpent(commitSHA string, deployments []*cuanDB.ProjectDeployment) int {
	commitSHA = strings.TrimSpace(commitSHA)
	if commitSHA == "" {
		return 0
	}
	spent := 0
	for _, d := range deployments {
		if d == nil || d.Status == cuanDB.DeploymentStatusCanceled || !strings.EqualFold(d.CommitSHA, commitSHA) {
			continue
		}
		if deploymentFailureIsEnvironmental(d) {
			spent++
		}
	}
	return spent
}

// deploymentFailureIsEnvironmental reports whether a failed deployment is
// evidence about the host rather than about the commit: it was interrupted by a
// restart, timed out, lost the release lock, or its build stalled because the
// machine was busy. Those commits deserve another attempt; a genuine compile
// or test error does not, and retrying it would rebuild the same broken tree forever.
func deploymentFailureIsEnvironmental(d *cuanDB.ProjectDeployment) bool {
	if d == nil || d.Status != cuanDB.DeploymentStatusFailed {
		return false
	}
	// evidence names conditions the host caused, not the code under test. The
	// activation lock strings are what activate-release.py actually prints; a
	// commit that never got the lock was not judged on its build.
	evidence := []string{"interrupted", "timed out", "timeout", "stalled", "activation lock", "release lock", "server restart", "no output for"}
	if containsAnyFold(d.ErrorMessage, evidence) {
		return true
	}
	for _, step := range d.Steps {
		if containsAnyFold(step.Summary, evidence) {
			return true
		}
		if step.Status != "" && step.Status != cuanDB.StepStatusFailed {
			continue
		}
		// Never classify a deterministic test/build failure as environmental just
		// because an unrelated passing test name earlier in the suite mentioned
		// "timeout" or "server restart" (production: e4ff7fb & c1a208b retried).
		if stepLogHasTestFailure(step.Log) {
			continue
		}
		// Real host aborts appear at the end of the step log where it stopped.
		if containsAnyFold(logTailLines(step.Log, 30), evidence) {
			return true
		}
	}
	return false
}

func stepLogHasTestFailure(logText string) bool {
	for _, raw := range strings.Split(logText, "\n") {
		line := strings.TrimSpace(raw)
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "not ok ") || strings.HasPrefix(lower, "fail\t") || strings.Contains(lower, "assertionerror") {
			return true
		}
		if strings.HasPrefix(lower, "# fail ") && lower != "# fail 0" {
			return true
		}
	}
	return false
}

func logTailLines(logText string, maxLines int) string {
	lines := strings.Split(logText, "\n")
	if len(lines) <= maxLines {
		return logText
	}
	return strings.Join(lines[len(lines)-maxLines:], "\n")
}

func containsAnyFold(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(strings.ToLower(text), needle) {
			return true
		}
	}
	return false
}

// gitRemoteBranchHead asks origin where a branch points right now. It reads the
// remote, not the local checkout: a checkout can be behind by an arbitrary
// number of pushes.
func gitRemoteBranchHead(ctx context.Context, repoDir, branch string) (string, error) {
	return gitRemoteBranchHeadWithToken(ctx, repoDir, branch, "")
}

func gitRemoteBranchHeadWithToken(ctx context.Context, repoDir, branch, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, deployBranchWatchTimeout)
	defer cancel()

	ref := "refs/heads/" + branch
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "origin", ref)
	cmd.Dir = repoDir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if token = strings.TrimSpace(token); token != "" {
		cmd.Env = append(
			cmd.Env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)),
		)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// The reason matters to the operator: an unreadable remote is a broken
		// deployment path, not a transient git hiccup. Never leak a credential
		// from the remote URL into the log while saying so.
		detail := redactGitCredentials(strings.TrimSpace(stderr.String()))
		if len(detail) > 200 {
			detail = detail[:200]
		}
		if detail == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, detail)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("origin has no branch %s", branch)
}

var (
	gitURLCredentialPattern = regexp.MustCompile(`://[^/@\s]*@`)
	gitTokenPattern         = regexp.MustCompile(`(ghp_|github_pat_|gho_|glpat-)[A-Za-z0-9_]+`)
)

// redactGitCredentials removes user:password pairs and bearer tokens from git
// output before it reaches a log line.
func redactGitCredentials(text string) string {
	text = gitURLCredentialPattern.ReplaceAllString(text, "://***@")
	return gitTokenPattern.ReplaceAllString(text, "***")
}

// deployBranchNeedsDeployment decides whether a branch head still needs a
// deployment. It is deliberately conservative:
//
//   - the live release, the last successful deployment and any in-flight
//     deployment mean the head is already covered;
//   - a commit whose build genuinely failed is not retried automatically,
//     because a broken build would otherwise be rebuilt every cycle forever,
//     while an attempt interrupted by restart, timeout or a stalled host is;
//     those automatic retries are bounded, so a host that never recovers stops
//     consuming the lane and asks for a person instead;
//   - a rollback to an older commit that was deployed successfully before is
//     deployed again, since the live release no longer matches the branch.
func deployBranchNeedsDeployment(head string, deployments []*cuanDB.ProjectDeployment, liveSHA, lastSuccessSHA string) (bool, string) {
	head = strings.ToLower(strings.TrimSpace(head))
	if head == "" {
		return false, ""
	}
	if liveSHA != "" && head == strings.ToLower(strings.TrimSpace(liveSHA)) {
		return false, "branch head is already the live release"
	}
	if lastSuccessSHA != "" && head == strings.ToLower(strings.TrimSpace(lastSuccessSHA)) {
		return false, "branch head is already the last successful deployment"
	}

	sawSuccess := false
	environmentalFailures := 0
	for _, d := range deployments {
		if d == nil || !strings.EqualFold(d.CommitSHA, head) {
			continue
		}
		switch d.Status {
		case cuanDB.DeploymentStatusBuilding, cuanDB.DeploymentStatusQueued:
			return false, "a deployment for this commit is in flight"
		case cuanDB.DeploymentStatusFailed:
			if deploymentFailureIsEnvironmental(d) {
				// An interrupted or stalled attempt is not a verdict on the commit,
				// but a host that keeps interrupting is: the budget makes sure a
				// broken host stops consuming the lane instead of retrying forever.
				environmentalFailures++
				continue
			}
			return false, "this commit failed to build and is not retried automatically"
		case cuanDB.DeploymentStatusSuccess:
			sawSuccess = true
		}
	}
	if environmentalFailures >= maxAutomaticEnvironmentalDeployRetries {
		return false, deployRetriesExhaustedReason
	}
	if sawSuccess {
		return true, "branch head rolls back to a previously deployed commit"
	}
	return true, "branch head has no deployment"
}

// deployWatchCommitDetails describes the commit for the deployment record. When
// the object is not in the local checkout yet it falls back to a factual
// description instead of borrowing the message of whatever HEAD happens to be.
func deployWatchCommitDetails(ctx context.Context, repoDir, branch, sha string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "log", "-n", "1", "--format=%s%x1f%an", sha)
	cmd.Dir = repoDir
	if out, err := cmd.Output(); err == nil {
		parts := strings.Split(strings.TrimSpace(string(out)), "\x1f")
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			return parts[0], parts[1]
		}
	}
	return fmt.Sprintf("Deployed origin/%s by the deploy watcher", branch), "Deploy Watch"
}

// noteDeployWatchError logs a per-project failure at most once per interval.
func (s *Server) noteDeployWatchError(projectID string, err error, now time.Time) {
	if last, ok := s.deployWatchLastErr.Load(projectID); ok {
		if at, ok := last.(time.Time); ok && now.Sub(at) < deployWatchErrorLogInterval {
			return
		}
	}
	s.deployWatchLastErr.Store(projectID, now)
	log.Printf("[DeployWatch] Project %s: cannot read deploy branch head: %v", projectID, err)
}

// noteDeployRetriesExhausted tells the operator once that a commit has stopped
// retrying automatically. Logging it every watch cycle would be the same noise
// as the retry storm itself, so the last announced commit is remembered per
// project; a new head or a later success naturally replaces the entry.
func (s *Server) noteDeployRetriesExhausted(projectID, commitSHA string) {
	if last, ok := s.deployWatchRetryLogged.Load(projectID); ok {
		if sha, ok := last.(string); ok && sha == commitSHA {
			return
		}
	}
	s.deployWatchRetryLogged.Store(projectID, commitSHA)
	short := commitSHA
	if len(short) > 7 {
		short = short[:7]
	}
	log.Printf("[DeployWatch] Project %s: %s already spent its %d automatic retries after host failures; a person must retry it", projectID, short, maxAutomaticEnvironmentalDeployRetries)
}

// StartDeployBranchWatch keeps deployment independent of webhook delivery.
//
// A push is only a request to deploy, and GitHub delivers that request in a
// single best-effort HTTP call to this host. Two deliveries in one afternoon
// never reached the application at all: nginx logged one as 408 because the
// request body stalled, another as 499 because the client went away, and GitHub
// recorded "giving up after 1 attempt". Both pushes were real commits on the
// deploy branch; neither produced a deployment, and nothing said so.
//
// The branch head is therefore the source of truth. Each cycle compares it with
// what is actually deployed and enqueues the missing deployment through the same
// lane a webhook uses. A webhook remains the fast path; this is the guarantee.
func (s *Server) StartDeployBranchWatch(ctx context.Context) {
	interval := DeployBranchWatchInterval()
	if interval <= 0 || s.projectSvc == nil || s.projectDeploymentRepo == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.reconcileDeployBranches(ctx)
			}
		}
	}()
}

// reconcileDeployBranches runs one pass of the watcher.
func (s *Server) reconcileDeployBranches(ctx context.Context) {
	if s.projectSvc == nil || s.projectDeploymentRepo == nil {
		return
	}
	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		return
	}
	for _, proj := range projects {
		if proj == nil || proj.IsArchived {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		settings := project.SettingsFromMetadata(proj.Metadata)
		if !settings.IsAutoDeployEnabled() {
			continue
		}
		// A webhook only exists because somebody wired it up, so the permissive
		// default of auto deploy is defensible there. The watcher acts without
		// having observed any push, so it requires consent that is explicit:
		// a project that never opted in is never deployed from here.
		if settings.AutoDeploy == nil || !*settings.AutoDeploy {
			continue
		}
		repoDir := strings.TrimSpace(proj.LocalPath)
		if repoDir == "" || !pathExists(filepath.Join(repoDir, ".git")) {
			continue
		}
		branch := strings.TrimSpace(settings.DeployBranch)
		if branch == "" {
			branch = strings.TrimSpace(proj.DefaultBranch)
		}
		if branch == "" {
			branch = "dev"
		}

		// The lane owns the checkout. Reading the remote while a deployment is
		// building is harmless, but enqueueing another job is not useful work.
		if s.deployCoordinator != nil && s.deployCoordinator.IsBusy(proj.ID) {
			continue
		}
		if active, err := s.projectDeploymentRepo.GetActiveBuilding(ctx, proj.ID); err == nil && active != nil {
			continue
		}
		if queued, err := s.projectDeploymentRepo.GetNextQueued(ctx, proj.ID); err == nil && queued != nil {
			continue
		}

		var token string
		if s.projectSvc != nil {
			token, _ = s.projectSvc.RepositoryToken(ctx, proj.ID)
		}
		head, err := gitRemoteBranchHeadWithToken(ctx, repoDir, branch, token)
		if err != nil {
			s.noteDeployWatchError(proj.ID, err, time.Now().UTC())
			continue
		}
		s.deployWatchLastErr.Delete(proj.ID)

		deployments, err := s.projectDeploymentRepo.ListByProjectID(ctx, proj.ID, 50)
		if err != nil {
			continue
		}
		liveSHA := ""
		if isCuanProject(proj) {
			liveSHA = s.resolveCuanActiveReleaseSHA()
		}
		lastSuccessSHA := ""
		if latest, err := s.projectDeploymentRepo.GetLatestSuccess(ctx, proj.ID); err == nil && latest != nil {
			lastSuccessSHA = latest.CommitSHA
		}

		needed, reason := deployBranchNeedsDeployment(head, deployments, liveSHA, lastSuccessSHA)
		if !needed {
			if reason == deployRetriesExhaustedReason {
				s.noteDeployRetriesExhausted(proj.ID, head)
			}
			continue
		}

		commitMsg, author := deployWatchCommitDetails(ctx, repoDir, branch, head)
		dep, created, err := s.enqueueProjectDeployment(ctx, proj, repoDir, branch, head, commitMsg, author, cuanDB.TriggerSourceGitPush)
		if err != nil {
			s.noteDeployWatchError(proj.ID, fmt.Errorf("enqueue %s: %w", head, err), time.Now().UTC())
			continue
		}
		if created {
			log.Printf("[DeployWatch] Project %s: %s; enqueued deployment %s for %s", proj.ID, reason, dep.ID, dep.ShortSHA)
		}
	}
}
