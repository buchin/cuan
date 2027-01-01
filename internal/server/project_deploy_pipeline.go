package server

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
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/server/deploycheckout"
)

// enqueueProjectDeployment places a deployment job into the project's dedicated lane.
// The second return value is false when an automatic trigger described a commit
// that already has a deployment; the existing deployment is returned instead of
// building the same commit twice.
func (s *Server) enqueueProjectDeployment(ctx context.Context, proj *project.ProjectResponse, repoDir, branch, commitSHA, commitMsg, author, triggerSource string) (*cuanDB.ProjectDeployment, bool, error) {
	if branch == "" {
		branch = proj.DefaultBranch
	}
	if branch == "" {
		branch = "dev"
	}
	if commitSHA == "" && repoDir != "" {
		cmd := exec.CommandContext(ctx, "git", "log", "-n", "1", "--format=%H%x1f%s%x1f%an")
		cmd.Dir = repoDir
		if out, err := cmd.Output(); err == nil {
			parts := strings.Split(strings.TrimSpace(string(out)), "\x1f")
			if len(parts) >= 1 && parts[0] != "" {
				commitSHA = parts[0]
			}
			if len(parts) >= 2 && commitMsg == "" {
				commitMsg = parts[1]
			}
			if len(parts) >= 3 && author == "Workspace User" && parts[2] != "" {
				author = parts[2]
			}
		}
	}
	if commitSHA == "" {
		commitSHA = cuanDB.GenerateUUID()
	}
	shortSHA := commitSHA
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("Deployment triggered via %s", triggerSource)
	}
	if author == "" {
		author = "Deployer"
	}

	// An automatic trigger is a request, not an order. The webhook delivery and
	// the branch watcher can describe the same push at the same moment, and one
	// push must never become two builds. The decision is serialized per project
	// and holds through the lane check and the insert, so whichever arrives
	// second reuses the deployment the first one recorded.
	var start func()
	if s.projectDeploymentRepo != nil {
		unlock := s.lockDeployEnqueue(proj.ID)
		defer func() {
			unlock()
			if start != nil {
				s.startDeployPipeline(start)
			}
		}()
	}
	if isAutomaticDeployTrigger(triggerSource) && s.projectDeploymentRepo != nil {
		if s.deployCoordinator != nil && s.deployCoordinator.IsBusy(proj.ID) {
			log.Printf("[DeployLane] Skipping automatic %s trigger for project %s (commit %s): deployCoordinator owns active deployment", triggerSource, proj.ID, shortSHA)
			return nil, false, nil
		}
		existing, err := s.findDeploymentForCommit(ctx, proj.ID, commitSHA)
		if err != nil {
			return nil, false, err
		}
		if existing != nil {
			return existing, false, nil
		}
		if s.hasActiveNativeRelease(ctx, proj.ID) {
			log.Printf("[DeployLane] Skipping automatic %s trigger for project %s (commit %s): active native_release owns deployment", triggerSource, proj.ID, shortSHA)
			return nil, false, nil
		}
	}

	now := time.Now().UTC()
	depID := cuanDB.GenerateUUID()

	// Check if lane is already building
	var isBuilding bool
	if s.projectDeploymentRepo != nil {
		b, err := s.projectDeploymentRepo.GetActiveBuilding(ctx, proj.ID)
		if err != nil && !errors.Is(err, cuanDB.ErrProjectDeploymentNotFound) {
			return nil, false, err
		}
		if b != nil {
			// If the active deployment is already building this exact commit on the
			// same branch, reuse it instead of canceling and rebuilding identical code.
			if b.Branch == branch && commitSHA != "" && b.CommitSHA == commitSHA {
				return b, false, nil
			}
			// If the active deployment is still in Checkout or Compile & Build (step 3+ hasn't started)
			// and targets the same branch, supersede it immediately instead of wasting 20m building an obsolete commit.
			canSupersedeActive := b.Branch == branch && len(b.Steps) >= 3 && b.Steps[2].Status == cuanDB.StepStatusPending
			if canSupersedeActive {
				now := time.Now().UTC()
				b.Status = cuanDB.DeploymentStatusCanceled
				b.CompletedAt = &now
				if !b.StartedAt.IsZero() {
					b.DurationSeconds = int(now.Sub(b.StartedAt).Seconds())
				}
				b.ErrorMessage = "Superseded by newer deployment"
				if err := s.projectDeploymentRepo.Update(ctx, b); err != nil {
					return nil, false, err
				}
				if cancelFn, ok := s.deployCancels.LoadAndDelete(b.ID); ok {
					if fn, ok := cancelFn.(context.CancelFunc); ok && fn != nil {
						fn()
					}
				}
			} else {
				isBuilding = true
			}
		}
	}

	// Any prior queued deployments for this project are superseded regardless of
	// whether the lane was actively building or idle when this deployment arrived.
	if s.projectDeploymentRepo != nil {
		if err := s.projectDeploymentRepo.CancelQueuedForProject(ctx, proj.ID, depID); err != nil {
			return nil, false, err
		}
	}

	status := cuanDB.DeploymentStatusBuilding
	if isBuilding {
		status = cuanDB.DeploymentStatusQueued
	}

	initialSteps := []cuanDB.ProjectDeploymentStep{
		{
			ID:      "step-1",
			Name:    "Source Checkout",
			Status:  cuanDB.StepStatusPending,
			Summary: fmt.Sprintf("Branch %s target commit %s", branch, shortSHA),
		},
		{
			ID:      "step-2",
			Name:    "Compile & Build",
			Status:  cuanDB.StepStatusPending,
			Summary: "Awaiting source checkout",
		},
		{
			ID:      "step-3",
			Name:    "Database Migration",
			Status:  cuanDB.StepStatusPending,
			Summary: "Pending build completion",
		},
		{
			ID:      "step-4",
			Name:    "Atomic Service Switch",
			Status:  cuanDB.StepStatusPending,
			Summary: "Pending database migration",
		},
		{
			ID:      "step-5",
			Name:    "Health Verification",
			Status:  cuanDB.StepStatusPending,
			Summary: "Pending service switch",
		},
	}

	if !isBuilding {
		initialSteps[0].Status = cuanDB.StepStatusBuilding
		initialSteps[0].StartedAt = &now
		initialSteps[0].Summary = fmt.Sprintf("Checking out branch %s at commit %s...", branch, shortSHA)
		initialSteps[0].Log = fmt.Sprintf("git checkout %s\nTarget commit: %s", branch, shortSHA)
	}

	dep := &cuanDB.ProjectDeployment{
		ID:              depID,
		ProjectID:       proj.ID,
		CommitSHA:       commitSHA,
		ShortSHA:        shortSHA,
		CommitMessage:   commitMsg,
		Branch:          branch,
		Status:          status,
		TriggerSource:   triggerSource,
		TriggerAuthor:   author,
		DurationSeconds: 0,
		StartedAt:       now,
		CreatedAt:       now,
		UpdatedAt:       now,
		Steps:           initialSteps,
	}

	if s.projectDeploymentRepo != nil {
		if err := s.projectDeploymentRepo.Create(ctx, dep); err != nil {
			return nil, false, err
		}
	}

	if !isBuilding && s.projectDeploymentRepo != nil {
		start = func() {
			s.runProjectDeploymentPipeline(depID, proj.ID, repoDir, proj, branch, commitSHA)
		}
	}

	return dep, true, nil
}

// startDeployPipeline runs one deployment pipeline. Production starts it in the
// background so enqueue stays fast; tests inject an inline starter so the work
// cannot outlive the fixture whose repository it operates on.
func (s *Server) startDeployPipeline(run func()) {
	if s.deployPipelineStarter != nil {
		s.deployPipelineStarter(run)
		return
	}
	go run()
}

// processNextQueuedDeployment claims and begins the next queued deployment job in the project's lane.
func (s *Server) processNextQueuedDeployment(projectID, repoDir string, proj *project.ProjectResponse) {
	if s.projectDeploymentRepo == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	unlock := s.lockDeployEnqueue(projectID)
	var start func()
	defer func() {
		unlock()
		if start != nil {
			s.startDeployPipeline(start)
		}
	}()
	active, err := s.projectDeploymentRepo.GetActiveBuilding(ctx, projectID)
	if active != nil || (err != nil && !errors.Is(err, cuanDB.ErrProjectDeploymentNotFound)) {
		return
	}

	next, err := s.projectDeploymentRepo.GetNextQueued(ctx, projectID)
	if err != nil || next == nil {
		return
	}

	now := time.Now().UTC()
	next.Status = cuanDB.DeploymentStatusBuilding
	next.StartedAt = now
	next.UpdatedAt = now
	if len(next.Steps) > 0 {
		next.Steps[0].Status = cuanDB.StepStatusBuilding
		next.Steps[0].StartedAt = &now
		next.Steps[0].Summary = fmt.Sprintf("Checking out branch %s at commit %s...", next.Branch, next.ShortSHA)
		next.Steps[0].Log = fmt.Sprintf("git checkout %s\nTarget commit: %s", next.Branch, next.ShortSHA)
	}
	if err := s.projectDeploymentRepo.Update(ctx, next); err != nil {
		log.Printf("Could not promote deployment %s: %v", next.ID, err)
		return
	}

	start = func() {
		s.runProjectDeploymentPipeline(next.ID, projectID, repoDir, proj, next.Branch, next.CommitSHA)
	}
}

// runProjectDeploymentPipeline executes the 5 sequential deployment steps:
// 1. Source Checkout (fetch and prepare the requested commit in the release checkout)
// 2. Compile & Build (custom deploy script or repo script with native-sync or multi-layer stack detector)
// 3. Database Migration (Laravel artisan migrate, schema verification, or embedded script migration)
// 4. Atomic Service Switch (zero-downtime release activation and distribution verification)
// 5. Health Verification (HTTP probe against publication health URL or canonical domain)
func (s *Server) runProjectDeploymentPipeline(depID, projectID, repoDir string, proj *project.ProjectResponse, branch, commitSHA string) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	s.deployCancels.Store(depID, cancel)
	defer func() {
		s.deployCancels.Delete(depID)
		cancel()
	}()

	isCanceledInDB := func() bool {
		if ctx.Err() == nil {
			return false
		}
		checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer checkCancel()
		latest, err := s.projectDeploymentRepo.GetByID(checkCtx, depID)
		return err == nil && latest != nil && latest.Status == cuanDB.DeploymentStatusCanceled
	}

	if s.projectDeploymentRepo == nil {
		return
	}

	persistDep := func(d *cuanDB.ProjectDeployment) {
		unlock := s.lockDeployEnqueue(projectID)
		defer unlock()
		uCtx, uCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer uCancel()
		latest, err := s.projectDeploymentRepo.GetByID(uCtx, depID)
		if err != nil || latest == nil || latest.Status != cuanDB.DeploymentStatusBuilding {
			return
		}
		if err := s.projectDeploymentRepo.Update(uCtx, d); err != nil {
			log.Printf("Could not persist deployment %s: %v", depID, err)
		}
	}

	dep, err := s.projectDeploymentRepo.GetByID(ctx, depID)
	if err != nil || dep == nil || dep.Status != cuanDB.DeploymentStatusBuilding {
		return
	}

	startTime := time.Now().UTC()

	// Step 1: Source Checkout
	step1Start := time.Now().UTC()
	dep.Steps[0].StartedAt = &step1Start
	dep.Steps[0].Status = cuanDB.StepStatusBuilding
	dep.Steps[0].Summary = fmt.Sprintf("Fetching and checking out branch %s...", branch)
	persistDep(dep)

	sourceDir := repoDir
	var checkoutLog bytes.Buffer
	checkoutSuccess := true
	checkoutLog.WriteString(fmt.Sprintf("Branch: %s\nTarget commit: %s\n", branch, commitSHA))

	// Deployment git commands reuse the terminal askpass machinery so a
	// private repository fetch authenticates with the project's stored
	// token. Without a token the fetch stays anonymous.
	gitEnv := s.projectDeployGitEnv(ctx, projectID)

	// Serialize checkout preparation and build execution per project across
	// both DeployCoordinator and the webhook/manual deployment pipeline so two
	// builds never race inside the same isolated .cuan-deploy-checkouts dir.
	unlockCheckout := func() {}
	defer func() { unlockCheckout() }()
	releaseCheckoutLock := func() {
		unlockCheckout()
		unlockCheckout = func() {}
	}

	if sourceDir != "" && pathExists(filepath.Join(sourceDir, ".git")) {
		if unlock, lockErr := deploycheckout.LockProjectContext(ctx, projectID); lockErr != nil {
			checkoutSuccess = false
			fmt.Fprintf(&checkoutLog, "Source checkout wait canceled: %v\n", lockErr)
		} else {
			unlockCheckout = unlock
			var actualSHA string
			repoDir, actualSHA, err = prepareIsolatedDeploymentCheckout(ctx, sourceDir, projectID, branch, commitSHA, &checkoutLog, gitEnv)
			if err != nil {
				checkoutSuccess = false
				fmt.Fprintf(&checkoutLog, "Source checkout failed: %v\n", err)
			} else {
				dep.CommitSHA = actualSHA
				dep.ShortSHA = actualSHA[:7]
				if msg, err := exec.CommandContext(ctx, "git", "-C", repoDir, "log", "-1", "--format=%s").Output(); err == nil {
					dep.CommitMessage = strings.TrimSpace(string(msg))
				}
			}
		}
	} else if repoDir != "" {
		checkoutLog.WriteString(fmt.Sprintf("Using existing workspace directory at %s\n", repoDir))
	} else {
		checkoutLog.WriteString("No local repository path configured for this project.\n")
	}

	step1End := time.Now().UTC()
	dep.Steps[0].CompletedAt = &step1End
	dep.Steps[0].Duration = fmt.Sprintf("%ds", max(1, int(step1End.Sub(step1Start).Seconds())))

	if !checkoutSuccess {
		if isCanceledInDB() {
			return
		}
		dep.Steps[0].Status = cuanDB.StepStatusFailed
		dep.Steps[0].Summary = "Source checkout failed"
		dep.Steps[0].Log = checkoutLog.String()
		dep.Status = cuanDB.DeploymentStatusFailed
		dep.ErrorMessage = "Source checkout step failed"
		dep.DurationSeconds = int(time.Since(startTime).Seconds())
		persistDep(dep)
		s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusFailed)
		s.processNextQueuedDeployment(projectID, sourceDir, proj)
		return
	}
	if isCanceledInDB() {
		return
	}

	dep.Steps[0].Status = cuanDB.StepStatusSuccess
	dep.Steps[0].Summary = fmt.Sprintf("Checked out commit %s", dep.ShortSHA)
	dep.Steps[0].Log = checkoutLog.String()
	persistDep(dep)

	// Skip duplicate automatic builds (webhook / git_push) when another lane
	// (e.g. DeployCoordinator) already succeeded deploying this exact commit
	// while we waited on the checkout lock. Explicit manual re-deploys always run.
	if dep.TriggerSource == cuanDB.TriggerSourceWebhook || dep.TriggerSource == cuanDB.TriggerSourceGitPush {
		if existing, findErr := s.findSucceededDeploymentForCommit(ctx, projectID, dep.CommitSHA, dep.ID); findErr == nil && existing != nil {
			skipNow := time.Now().UTC()
			skipSummary := fmt.Sprintf("Skipped duplicate build; commit %s already deployed by %s", dep.ShortSHA, existing.ID)
			for i := 1; i < len(dep.Steps); i++ {
				dep.Steps[i].Status = cuanDB.StepStatusSuccess
				dep.Steps[i].Summary = skipSummary
				dep.Steps[i].CompletedAt = &skipNow
			}
			dep.Status = cuanDB.DeploymentStatusSuccess
			dep.CompletedAt = &skipNow
			dep.DurationSeconds = max(1, int(skipNow.Sub(startTime).Seconds()))
			releaseCheckoutLock()
			persistDep(dep)
			s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusSuccess)
			s.reconcileVerifiedPublicationTasks(ctx)
			s.processNextQueuedDeployment(projectID, sourceDir, proj)
			return
		}
	}

	// Step 2: Compile & Build
	step2Start := time.Now().UTC()
	dep.Steps[1].StartedAt = &step2Start
	dep.Steps[1].Status = cuanDB.StepStatusBuilding
	dep.Steps[1].Summary = "Compiling application dependencies and assets..."
	persistDep(dep)

	var buildLog bytes.Buffer
	buildSuccess := true
	settings := project.SettingsFromMetadata(proj.Metadata)
	var ranDeployScript bool

	deployEnv := os.Environ()
	deployEnv = append(deployEnv, gitEnv...)
	deployEnv = append(deployEnv, deploycheckout.PackageCacheEnv(sourceDir, deployEnv)...)
	deployEnv = append(deployEnv,
		fmt.Sprintf("CUAN_PROJECT_ID=%s", projectID),
		fmt.Sprintf("CUAN_DEPLOYMENT_ID=%s", depID),
		fmt.Sprintf("CUAN_BRANCH=%s", branch),
		fmt.Sprintf("CUAN_COMMIT_SHA=%s", commitSHA),
		fmt.Sprintf("CUAN_DEPLOY_BRANCH=%s", branch),
	)
	var deploySecrets []string
	if s.projectSvc != nil {
		mergedEnv, secretVals := s.projectSvc.DeployEnvironmentForProject(projectID, proj.Metadata)
		for k, v := range mergedEnv {
			deployEnv = append(deployEnv, fmt.Sprintf("%s=%s", k, v))
		}
		deploySecrets = secretVals
	} else if strings.TrimSpace(settings.Environment) != "" {
		for k, v := range project.ParseEnvironment(settings.Environment) {
			deployEnv = append(deployEnv, fmt.Sprintf("%s=%s", k, v))
		}
	}
	redactDeployLog := func(raw string) string {
		out := raw
		for _, val := range deploySecrets {
			if val != "" && strings.Contains(out, val) {
				out = strings.ReplaceAll(out, val, "[REDACTED]")
			}
		}
		return out
	}

	flushBuildProgress := func(chunk []byte) {
		if ctx.Err() != nil {
			return
		}
		header := buildLog.String()
		full := redactDeployLog(header + string(chunk))
		dep.Steps[1].Log = full
		// Extract latest release stage or status line for live summary
		summary := ""
		for _, line := range strings.Split(string(chunk), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "::cuan-release-stage::") {
				stage := strings.TrimPrefix(trimmed, "::cuan-release-stage::")
				summary = "Running stage: " + stage
			} else if strings.HasPrefix(trimmed, "==>") {
				summary = strings.TrimSpace(strings.TrimPrefix(trimmed, "==>"))
			}
		}
		if summary != "" {
			dep.Steps[1].Summary = summary
		}
		persistDep(dep)
	}

	if strings.TrimSpace(settings.DeployScript) != "" && repoDir != "" {
		ranDeployScript = true
		buildLog.WriteString(fmt.Sprintf("Executing project deploy script in %s\n", repoDir))
		out, err := runDeployBuildCommand(ctx, "bash", []string{"-c", settings.DeployScript}, repoDir, deployEnv, deployBuildIdleTimeout, flushBuildProgress)
		buildLog.Write(out)
		if err != nil {
			buildSuccess = false
			buildLog.WriteString(fmt.Sprintf("\nBuild script returned error: %v\n", err))
		}
	} else if repoDir != "" {
		// Layer 1: Check for existing script file in repository (scripts/deploy.sh or deploy.sh)
		repoScript := filepath.Join(repoDir, "scripts", "deploy.sh")
		if !fileExists(repoScript) {
			repoScript = filepath.Join(repoDir, "deploy.sh")
		}

		if fileExists(repoScript) {
			ranDeployScript = true
			buildLog.WriteString(fmt.Sprintf("Executing repository deployment script at %s\n", repoScript))
			deployArgs := []string{repoScript}
			if dirExists(filepath.Join(repoDir, "cmd", "server")) && dirExists("/opt/cuan/releases") {
				deployArgs = append(deployArgs, "--local", "--native-sync", "--branch", branch, "--allow-divergent")
			}
			out, err := runDeployBuildCommand(ctx, "bash", deployArgs, repoDir, deployEnv, deployBuildIdleTimeout, flushBuildProgress)
			buildLog.Write(out)
			if err != nil {
				buildSuccess = false
				buildLog.WriteString(fmt.Sprintf("\nRepository deploy script returned error: %v\n", err))
			}
		} else {
			// Layer 2: Auto-detect stack by repository manifest files
			hasPackageJSON := fileExists(filepath.Join(repoDir, "package.json"))
			hasGoMod := fileExists(filepath.Join(repoDir, "go.mod"))
			hasComposerJSON := fileExists(filepath.Join(repoDir, "composer.json"))
			hasIndexHTML := fileExists(filepath.Join(repoDir, "index.html")) || fileExists(filepath.Join(repoDir, "public", "index.html"))

			if hasComposerJSON && hasPackageJSON {
				buildCmd := "if [ ! -f .env ] && [ -f .env.example ]; then cp .env.example .env; fi && mkdir -p database storage/framework/sessions storage/framework/views storage/framework/cache bootstrap/cache && touch database/database.sqlite && composer install --no-dev --prefer-dist --no-interaction && if [ -f package-lock.json ]; then npm ci; elif [ -f yarn.lock ]; then yarn --frozen-lockfile; else npm install; fi && npm run build && if [ -f artisan ]; then php artisan view:clear && php artisan config:clear && php artisan route:clear; fi"
				buildLog.WriteString(fmt.Sprintf("Auto-detected Laravel Fullstack project. Executing: %s\n", buildCmd))
				out, err := runDeployBuildCommand(ctx, "bash", []string{"-c", buildCmd}, repoDir, deployEnv, deployBuildIdleTimeout)
				buildLog.Write(out)
				if err != nil {
					buildSuccess = false
					buildLog.WriteString(fmt.Sprintf("\nLaravel fullstack build returned error: %v\n", err))
				}
			} else if hasPackageJSON {
				buildCmd := "npm run build"
				if fileExists(filepath.Join(repoDir, "package-lock.json")) {
					buildCmd = "npm ci && npm run build"
				} else if fileExists(filepath.Join(repoDir, "yarn.lock")) {
					buildCmd = "yarn --frozen-lockfile && yarn build"
				} else if fileExists(filepath.Join(repoDir, "pnpm-lock.yaml")) {
					buildCmd = "pnpm install --frozen-lockfile && pnpm build"
				}
				buildLog.WriteString(fmt.Sprintf("Auto-detected Node.js project. Executing: %s\n", buildCmd))
				out, err := runDeployBuildCommand(ctx, "bash", []string{"-c", buildCmd}, repoDir, deployEnv, deployBuildIdleTimeout)
				buildLog.Write(out)
				if err != nil {
					buildSuccess = false
					buildLog.WriteString(fmt.Sprintf("\nNode.js build returned error: %v\n", err))
				}
			} else if hasGoMod {
				buildCmd := "go build -v ."
				buildLog.WriteString(fmt.Sprintf("Auto-detected Golang project. Executing: %s\n", buildCmd))
				out, err := runDeployBuildCommand(ctx, "bash", []string{"-c", buildCmd}, repoDir, deployEnv, deployBuildIdleTimeout)
				buildLog.Write(out)
				if err != nil {
					buildSuccess = false
					buildLog.WriteString(fmt.Sprintf("\nGolang build returned error: %v\n", err))
				}
			} else if hasComposerJSON {
				buildCmd := "if [ ! -f .env ] && [ -f .env.example ]; then cp .env.example .env; fi && mkdir -p database storage/framework/sessions storage/framework/views storage/framework/cache bootstrap/cache && touch database/database.sqlite && composer install --no-dev --prefer-dist --no-interaction && if [ -f artisan ]; then php artisan view:clear && php artisan config:clear && php artisan route:clear; fi"
				buildLog.WriteString(fmt.Sprintf("Auto-detected PHP/Laravel project. Executing: %s\n", buildCmd))
				out, err := runDeployBuildCommand(ctx, "bash", []string{"-c", buildCmd}, repoDir, deployEnv, deployBuildIdleTimeout)
				buildLog.Write(out)
				if err != nil {
					buildSuccess = false
					buildLog.WriteString(fmt.Sprintf("\nPHP build returned error: %v\n", err))
				}
			} else if hasIndexHTML {
				buildLog.WriteString("Auto-detected static web project.\n")
				buildLog.WriteString("✓ Web assets synchronized cleanly without compilation.\n")
			} else {
				buildLog.WriteString("No compilation manifest detected.\n")
				buildLog.WriteString("✓ Repository source synchronized cleanly.\n")
			}
		}
	}

	step2End := time.Now().UTC()
	releaseCheckoutLock()
	dep.Steps[1].CompletedAt = &step2End
	dep.Steps[1].Duration = fmt.Sprintf("%ds", max(1, int(step2End.Sub(step2Start).Seconds())))

	if !buildSuccess {
		if isCanceledInDB() {
			return
		}
		dep.Steps[1].Status = cuanDB.StepStatusFailed
		dep.Steps[1].Summary = "Build pipeline failed"
		dep.Steps[1].Log = redactDeployLog(buildLog.String())
		dep.Status = cuanDB.DeploymentStatusFailed
		dep.ErrorMessage = "Build step failed"
		dep.DurationSeconds = int(time.Since(startTime).Seconds())
		persistDep(dep)
		s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusFailed)
		s.DispatchDeploymentFailurePush(ctx, proj.Name, dep)

		// Process next queued deployment even if current failed
		s.processNextQueuedDeployment(projectID, sourceDir, proj)
		return
	}
	if isCanceledInDB() {
		return
	}

	dep.Steps[1].Status = cuanDB.StepStatusSuccess
	dep.Steps[1].Summary = "Application compiled successfully"
	dep.Steps[1].Log = redactDeployLog(buildLog.String())
	persistDep(dep)

	if !ranDeployScript {
		message := "Build completed, but no deployment script published the project. Configure a deployment script in Project Settings."
		dep.Steps[2].Status = cuanDB.StepStatusSkipped
		dep.Steps[2].Summary = "No deployment script ran the migrations"
		dep.Steps[3].Status = cuanDB.StepStatusFailed
		dep.Steps[3].Summary = message
		dep.Steps[4].Status = cuanDB.StepStatusSkipped
		dep.Steps[4].Summary = "No release was published by this deployment"
		dep.Status = cuanDB.DeploymentStatusFailed
		dep.ErrorMessage = message
		dep.CompletedAt = &step2End
		dep.DurationSeconds = int(step2End.Sub(startTime).Seconds())
		persistDep(dep)
		s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusFailed)
		s.DispatchDeploymentFailurePush(ctx, proj.Name, dep)
		s.processNextQueuedDeployment(projectID, sourceDir, proj)
		return
	}

	// The script owns publication, including any migrations and service switch.
	for _, index := range []int{2, 3} {
		dep.Steps[index].Status = cuanDB.StepStatusSuccess
		dep.Steps[index].CompletedAt = &step2End
		dep.Steps[index].Summary = "Handled by the deployment script"
	}

	// Step 5: Health Verification
	step5Start := time.Now().UTC()
	dep.Steps[4].StartedAt = &step5Start
	dep.Steps[4].Status = cuanDB.StepStatusBuilding
	dep.Steps[4].Summary = "Probing health check endpoint..."
	persistDep(dep)

	healthURL := strings.TrimSpace(project.ParseEnvironment(settings.Environment)["CUAN_PUBLICATION_HEALTH_URL"])
	inferred := healthURL == ""
	if inferred {
		if domain := s.resolveProjectDomain(ctx, proj); domain != "" {
			if !strings.Contains(domain, "://") {
				domain = "https://" + domain
			}
			healthURL = strings.TrimRight(domain, "/") + "/healthz"
		}
	}
	probeStart := time.Now()
	healthResult, probeErr := verifyDeploymentHealth(ctx, healthURL, inferred, dep.CommitSHA)
	if isCanceledInDB() {
		return
	}
	probeLatency := time.Since(probeStart).Milliseconds()

	step5End := time.Now().UTC()
	dep.Steps[4].CompletedAt = &step5End
	dep.Steps[4].Duration = fmt.Sprintf("%ds", max(1, int(step5End.Sub(step5Start).Seconds())))

	if probeErr != nil {
		dep.Steps[4].Status = cuanDB.StepStatusFailed
		dep.Steps[4].Summary = "Health check probe failed"
		dep.Steps[4].Log = probeErr.Error()
		dep.Status = cuanDB.DeploymentStatusFailed
		dep.ErrorMessage = probeErr.Error()
		dep.CompletedAt = &step5End
		dep.DurationSeconds = int(time.Since(startTime).Seconds())
		persistDep(dep)
		s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusFailed)
		s.DispatchDeploymentFailurePush(ctx, proj.Name, dep)
		s.processNextQueuedDeployment(projectID, sourceDir, proj)
		return
	}

	dep.Steps[4].Status = cuanDB.StepStatusSuccess
	dep.Steps[4].Summary = fmt.Sprintf("Health probe verified (%dms)", probeLatency)
	dep.Steps[4].Log = healthResult
	persistDep(dep)

	// Finish Deployment
	dep.Status = cuanDB.DeploymentStatusSuccess
	dep.CompletedAt = &step5End
	dep.DurationSeconds = int(step5End.Sub(startTime).Seconds())
	if dep.DurationSeconds <= 0 {
		dep.DurationSeconds = 1
	}
	persistDep(dep)
	s.publishDeploymentExtensionEvent(ctx, projectID, dep.ID, cuanDB.DeploymentStatusSuccess)
	s.reconcileVerifiedPublicationTasks(ctx)

	// Process next queued deployment in this project's lane
	s.processNextQueuedDeployment(projectID, sourceDir, proj)
}

