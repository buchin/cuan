package deploycoord

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/server/deploycheckout"
)

// Job represents a requested auto-deployment execution.
type Job struct {
	ProjectID      string
	TaskID         string
	LocalPath      string
	DeployScript   string
	Environment    string
	ExtraEnv       map[string]string
	SecretValues   []string
	Branch         string
	CommitSHA      string
	CoalescedCount int
	EnqueuedAt     time.Time
}

type projectState struct {
	busy           bool
	pending        *Job
	lastDeploySHA  string
	lastDeployTime time.Time
	lastErr        error
}

// Coordinator coordinates and coalesces auto-deploys per project.
type Coordinator struct {
	mu              sync.Mutex
	projects        map[string]*projectState
	stateDir        string
	workerBinary    string
	execute         func(ctx context.Context, job Job) error
	shouldSkip      func(ctx context.Context, job Job) (bool, string)
	onDeploySuccess func(ctx context.Context, job Job)
	onDeployFailure func(ctx context.Context, job Job, err error)
}

// New creates a new deployment coordinator with the default shell executor.
func New() *Coordinator {
	c := &Coordinator{projects: make(map[string]*projectState)}
	c.execute = c.defaultExecute
	return c
}

// SetExecutor replaces the execution function.
func (c *Coordinator) SetExecutor(fn func(ctx context.Context, job Job) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.execute = fn
}

// SetShouldSkip registers an optional predicate evaluated after acquiring the
// per-project checkout lock to skip duplicate deploys (e.g., when a webhook
// deployment already succeeded for the exact same commit).
func (c *Coordinator) SetShouldSkip(fn func(ctx context.Context, job Job) (bool, string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shouldSkip = fn
}

// SetOnDeploySuccess sets an asynchronous callback invoked on success.
func (c *Coordinator) SetOnDeploySuccess(fn func(ctx context.Context, job Job)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onDeploySuccess = fn
}

// SetOnDeployFailure sets an asynchronous callback invoked on failure.
func (c *Coordinator) SetOnDeployFailure(fn func(ctx context.Context, job Job, err error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onDeployFailure = fn
}

// Enqueue submits a deployment job, coalescing concurrent jobs per project.
func (c *Coordinator) Enqueue(ctx context.Context, job Job) {
	if job.ProjectID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	state, exists := c.projects[job.ProjectID]
	if !exists {
		state = &projectState{}
		c.projects[job.ProjectID] = state
	}
	if job.CoalescedCount < 1 {
		job.CoalescedCount = 1
	}
	if job.EnqueuedAt.IsZero() {
		job.EnqueuedAt = time.Now().UTC()
	}
	if !state.busy {
		state.busy = true
		go c.runLeader(job)
		log.Printf("[DeployCoordinator] Enqueued deploy leader for project %s (task %s)", job.ProjectID, job.TaskID)
		return
	}
	if state.pending == nil {
		cp := job
		state.pending = &cp
		log.Printf("[DeployCoordinator] Project %s busy; queued pending follow-up (task %s)", job.ProjectID, job.TaskID)
	} else {
		state.pending.TaskID = job.TaskID
		if job.CommitSHA != "" {
			state.pending.CommitSHA = job.CommitSHA
		}
		state.pending.CoalescedCount++
		log.Printf("[DeployCoordinator] Coalesced deploy for project %s (latest task %s, count %d)",
			job.ProjectID, job.TaskID, state.pending.CoalescedCount)
	}
}

func (c *Coordinator) runLeader(initialJob Job) {
	currentJob := initialJob
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		execFn := c.getExecutor()
		err := execFn(ctx, currentJob)
		cancel()

		c.mu.Lock()
		state := c.projects[currentJob.ProjectID]
		if state != nil {
			state.lastErr = err
			if err == nil {
				state.lastDeploySHA = currentJob.CommitSHA
				state.lastDeployTime = time.Now().UTC()
			}
		}
		if err != nil {
			log.Printf("[DeployCoordinator] Deploy failed for project %s: %v", currentJob.ProjectID, err)
			onFailure := c.onDeployFailure
			if onFailure != nil {
				go onFailure(context.Background(), currentJob, err)
			}
		} else {
			log.Printf("[DeployCoordinator] Deploy succeeded for project %s (task %s, coalesced %d)",
				currentJob.ProjectID, currentJob.TaskID, currentJob.CoalescedCount)
			onSuccess := c.onDeploySuccess
			if onSuccess != nil {
				go onSuccess(context.Background(), currentJob)
			}
		}
		if state != nil && state.pending != nil {
			nextJob := *state.pending
			state.pending = nil
			c.mu.Unlock()
			log.Printf("[DeployCoordinator] Picking up coalesced pending deploy for project %s (task %s)", nextJob.ProjectID, nextJob.TaskID)
			currentJob = nextJob
			continue
		}
		if state != nil {
			state.busy = false
		}
		c.mu.Unlock()
		break
	}
}

func (c *Coordinator) getExecutor() func(ctx context.Context, job Job) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.execute != nil {
		return c.execute
	}
	return c.defaultExecute
}

// IsBusy reports whether a deployment is currently in flight for projectID.
func (c *Coordinator) IsBusy(projectID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.projects[projectID]
	return ok && state.busy
}

// PendingCount reports coalesced pending deploys for projectID.
func (c *Coordinator) PendingCount(projectID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.projects[projectID]
	if !ok || state.pending == nil {
		return 0
	}
	return state.pending.CoalescedCount
}

// SetStateDir enables detached deploy-worker execution using stateDir for
// durable job manifests, logs, and atomic result receipts so deployments
// survive cuan-server restarts.
func (c *Coordinator) SetStateDir(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stateDir = strings.TrimSpace(dir)
}

// Recover scans stateDir for detached deploy jobs started before a restart.
// Finished jobs replay their callbacks immediately; still-running detached
// PIDs get a watcher goroutine until they complete.
func (c *Coordinator) Recover(ctx context.Context) {
	c.mu.Lock()
	stateDir := c.stateDir
	c.mu.Unlock()
	if stateDir == "" {
		return
	}
	records, err := ListDetachedJobs(stateDir)
	if err != nil {
		log.Printf("[DeployCoordinator] Failed to scan detached deploy jobs in %s: %v", stateDir, err)
		return
	}
	for _, rec := range records {
		if rec == nil || rec.Job.ProjectID == "" {
			continue
		}
		c.mu.Lock()
		state, exists := c.projects[rec.Job.ProjectID]
		if !exists {
			state = &projectState{}
			c.projects[rec.Job.ProjectID] = state
		}
		state.busy = true
		c.mu.Unlock()
		go c.watchRecoveredJob(ctx, rec)
	}
}

func (c *Coordinator) watchRecoveredJob(ctx context.Context, rec *DetachedJobRecord) {
	c.mu.Lock()
	state, exists := c.projects[rec.Job.ProjectID]
	if !exists {
		state = &projectState{}
		c.projects[rec.Job.ProjectID] = state
	}
	state.busy = true
	c.mu.Unlock()

	log.Printf("[DeployCoordinator] Re-attached watcher to detached deploy job=%s pid=%d project=%s task=%s",
		rec.ID, rec.PID, rec.Job.ProjectID, rec.Job.TaskID)
	res, err := WaitDetached(ctx, rec)
	if err != nil {
		// Parent context canceled (e.g. another restart); keep files on disk
		// so the next startup can finish reconciling.
		return
	}
	CleanupDetachedJob(rec)

	var deployErr error
	if res.ExitCode != 0 || res.Error != "" {
		msg := res.Error
		if msg == "" {
			msg = fmt.Sprintf("detached deploy-worker exited with code %d", res.ExitCode)
		}
		deployErr = errors.New(msg)
	}
	c.finishJob(rec.Job, deployErr)
}

func (c *Coordinator) finishJob(job Job, err error) {
	c.mu.Lock()
	state := c.projects[job.ProjectID]
	if state != nil {
		state.lastErr = err
		if err == nil {
			state.lastDeploySHA = job.CommitSHA
			state.lastDeployTime = time.Now().UTC()
		}
		if state.pending == nil {
			state.busy = false
		}
	}
	onFailure := c.onDeployFailure
	onSuccess := c.onDeploySuccess
	c.mu.Unlock()

	if err != nil {
		log.Printf("[DeployCoordinator] Deploy failed for project %s: %v", job.ProjectID, err)
		if onFailure != nil {
			go onFailure(context.Background(), job, err)
		}
	} else {
		log.Printf("[DeployCoordinator] Deploy succeeded for project %s (task %s, coalesced %d)",
			job.ProjectID, job.TaskID, job.CoalescedCount)
		if onSuccess != nil {
			go onSuccess(context.Background(), job)
		}
	}
}

func (c *Coordinator) defaultExecute(ctx context.Context, job Job) error {
	c.mu.Lock()
	stateDir := c.stateDir
	workerBinary := c.workerBinary
	c.mu.Unlock()
	if stateDir != "" {
		c.mu.Lock()
		skipFn := c.shouldSkip
		c.mu.Unlock()
		if skipFn != nil {
			if skip, reason := skipFn(ctx, job); skip {
				log.Printf("[DeployCoordinator] Skipping duplicate deploy for project %s (task %s, commit %s): %s", job.ProjectID, job.TaskID, job.CommitSHA, reason)
				return nil
			}
		}
		rec, err := StartDetached(stateDir, workerBinary, job)
		if err != nil {
			return err
		}
		res, err := WaitDetached(ctx, rec)
		if err != nil {
			return err
		}
		CleanupDetachedJob(rec)
		if res.ExitCode != 0 || res.Error != "" {
			msg := res.Error
			if msg == "" {
				msg = fmt.Sprintf("detached deploy-worker exited with code %d", res.ExitCode)
			}
			return errors.New(msg)
		}
		return nil
	}
	return c.executeInProcess(ctx, job)
}

func (c *Coordinator) executeInProcess(ctx context.Context, job Job) error {
	if job.ProjectID != "" {
		unlockCheckout, err := deploycheckout.LockProjectContext(ctx, job.ProjectID)
		if err != nil {
			return fmt.Errorf("waiting for active project checkout canceled: %w", err)
		}
		defer unlockCheckout()
	}
	c.mu.Lock()
	skipFn := c.shouldSkip
	c.mu.Unlock()
	if skipFn != nil {
		if skip, reason := skipFn(ctx, job); skip {
			log.Printf("[DeployCoordinator] Skipping duplicate deploy for project %s (task %s, commit %s): %s", job.ProjectID, job.TaskID, job.CommitSHA, reason)
			return nil
		}
	}
	workDir := job.LocalPath
	actualSHA := job.CommitSHA
	if job.LocalPath != "" && job.Branch != "" {
		if _, err := os.Stat(filepath.Join(job.LocalPath, ".git")); err == nil {
			var checkoutLog bytes.Buffer
			releaseDir, resolvedSHA, err := deploycheckout.Prepare(ctx, job.LocalPath, job.ProjectID, job.Branch, job.CommitSHA, &checkoutLog, nil, nil)
			if err != nil {
				log.Printf("[DeployCoordinator] Isolated checkout failed for %s (%s@%s): %v\n%s", job.ProjectID, job.Branch, job.CommitSHA, err, checkoutLog.String())
				return fmt.Errorf("isolated checkout failed: %w", err)
			}
			workDir = releaseDir
			if resolvedSHA != "" {
				actualSHA = resolvedSHA
			}
		}
	}
	if strings.TrimSpace(job.DeployScript) != "" && workDir != "" {
		log.Printf("[DeployCoordinator] Executing project deploy script for %s in %s", job.ProjectID, workDir)
		cmd := exec.CommandContext(ctx, "bash", "-c", job.DeployScript)
		cmd.Dir = workDir
		baseEnv := append(os.Environ(),
			"CI=true",
			"npm_config_yes=true",
			"DEBIAN_FRONTEND=noninteractive",
			"GIT_OPTIONAL_LOCKS=0",
		)
		baseEnv = append(baseEnv, deploycheckout.PackageCacheEnv(job.LocalPath, baseEnv)...)
		if job.Branch != "" {
			baseEnv = append(baseEnv, "CUAN_BRANCH="+job.Branch, "CUAN_DEPLOY_BRANCH="+job.Branch)
		}
		if actualSHA != "" {
			baseEnv = append(baseEnv, "CUAN_COMMIT_SHA="+actualSHA)
		}
		envMap := make(map[string]string)
		if len(job.ExtraEnv) > 0 {
			for k, v := range job.ExtraEnv {
				envMap[k] = v
			}
		} else if job.Environment != "" {
			for k, v := range project.ParseEnvironment(job.Environment) {
				envMap[k] = v
			}
		}
		if len(envMap) > 0 {
			var envSlice []string
			for k, v := range envMap {
				envSlice = append(envSlice, fmt.Sprintf("%s=%s", k, v))
			}
			cmd.Env = append(baseEnv, envSlice...)
		} else {
			cmd.Env = baseEnv
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			outStr := string(out)
			for _, secret := range job.SecretValues {
				if secret != "" && strings.Contains(outStr, secret) {
					outStr = strings.ReplaceAll(outStr, secret, "[REDACTED]")
				}
			}
			if hint := CleanCheckoutDependencyHint(outStr); hint != "" {
				outStr = strings.TrimRight(outStr, "\n") + "\n" + hint
			}
			log.Printf("[DeployCoordinator] Project deploy script failed for %s: %v: %s", job.ProjectID, err, outStr)
			return fmt.Errorf("deploy script failed: %w: %s", err, outStr)
		}
		log.Printf("[DeployCoordinator] Project deploy script succeeded for %s", job.ProjectID)
		return nil
	}
	if workDir != "" {
		deployScript := filepath.Join(workDir, "scripts", "deploy.sh")
		if info, err := os.Stat(deployScript); err == nil && !info.IsDir() {
			log.Printf("[DeployCoordinator] Executing native Cuan auto-deploy in %s", workDir)
			cmd := exec.CommandContext(ctx, "bash", deployScript, "--local", "--native-sync")
			cmd.Dir = workDir
			cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
			out, err := cmd.CombinedOutput()
			if err != nil {
				log.Printf("[DeployCoordinator] Native Cuan deploy failed for %s: %v: %s", job.ProjectID, err, string(out))
				return fmt.Errorf("native deploy failed: %w: %s", err, string(out))
			}
			log.Printf("[DeployCoordinator] Native Cuan deploy succeeded for %s", job.ProjectID)
			return nil
		}
	}
	return nil
}

// CleanCheckoutDependencyHint appends a concise, OSS-generic hint when a deploy
// script fails because local dependencies were not installed in the isolated
// clean release checkout.
func CleanCheckoutDependencyHint(output string) string {
	lower := strings.ToLower(output)
	missing := strings.Contains(lower, "not found") || strings.Contains(lower, "no such file or directory")
	if !missing {
		return ""
	}
	if strings.Contains(lower, "vendor/bin/") {
		return "Hint: deploy scripts run in an isolated clean checkout; install Composer dependencies (e.g. composer install --no-interaction --prefer-dist) before invoking vendor/bin/*."
	}
	if strings.Contains(lower, "node_modules/.bin/") ||
		strings.Contains(lower, "tsc: not found") ||
		strings.Contains(lower, "vite: not found") ||
		strings.Contains(lower, "wrangler: not found") {
		return "Hint: deploy scripts run in an isolated clean checkout; install Node dependencies (e.g. npm ci --no-audit --no-fund --prefer-offline) before building."
	}
	return ""
}
