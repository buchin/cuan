package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/executionpolicy"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

// handleApplyTask merges the verified task branch / GitHub PR to the default branch (main)
// and updates the task status to done, providing a non-developer friendly 1-click experience.
// If the project has auto_deploy enabled, it automatically triggers live deployment.
// POST /api/tasks/{id}/apply or /api/v1/tasks/{id}/apply
func (s *Server) handleApplyTask(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "id")
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}

	taskDetail, err := s.taskSvc.GetTaskDetail(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, task.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "Task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get task: %v", err))
		return
	}

	policy, err := s.taskPublicationPolicy(r.Context(), taskDetail)
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Task publication limits could not be verified; no changes were applied")
		return
	}
	if err := taskApplyPermission(policy); err != nil {
		respondJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.taskApplyDeployPermission(r.Context(), policy, taskDetail.ProjectID); err != nil {
		respondJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	if taskDetail.PRNumber <= 0 && taskDetail.BranchName == "" {
		respondJSONError(w, http.StatusBadRequest, "This task has no pull request or task branch to apply")
		return
	}

	mergeResult, err := s.applyTaskInternal(r.Context(), taskDetail.ID, taskDetail.ProjectID, taskDetail.Title, taskDetail.Summary, taskDetail.BranchName, taskDetail.PRNumber)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Gagal menerapkan perubahan: %v", err))
		return
	}

	// Check if auto_deploy is enabled for this project
	autoDeployTriggered := false
	if !policy.DenyDeploy && s.projectSvc != nil {
		if proj, err := s.projectSvc.Get(r.Context(), taskDetail.ProjectID); err == nil && proj != nil {
			settings := project.SettingsFromMetadata(proj.Metadata)
			if settings.IsAutoDeployEnabled() {
				autoDeployTriggered = true
				go func() {
					s.triggerAutoDeploy(context.Background(), taskDetail.ProjectID, taskID)
				}()
			}
		}
	}

	// Merge completion is not production acceptance. Keep auto-deploy work
	// in review until its deployment has independently been verified.
	doneStatus := "done"
	if autoDeployTriggered {
		doneStatus = task.TaskStatusReview
	}
	appliedSHA := ""
	if mergeResult != nil {
		appliedSHA = mergeResult.SHA
	}
	note := taskDetail.CompleteNote
	if !strings.Contains(note, "Perubahan telah berhasil diterapkan") {
		if note != "" {
			note += "\n\n"
		}
		if appliedSHA != "" {
			note += fmt.Sprintf("🚀 Perubahan telah berhasil diterapkan (Commit %s).", appliedSHA)
		} else {
			note += "🚀 Perubahan telah berhasil diterapkan."
		}
		if autoDeployTriggered {
			note += " Verifikasi deployment production belum dikonfirmasi."
		}
	}

	updateReq := task.UpdateTaskRequest{
		Status:       &doneStatus,
		CompleteNote: &note,
	}
	// Preserve the exact source identity a read-only verifier was bound to;
	// the merge commit stays recorded in the note (see autoApplyAndDeployTask).
	verifiesOtherSource, verifiesErr := s.attemptVerifiesAnotherSource(r.Context(), taskDetail)
	if appliedSHA != "" && !(verifiesErr == nil && verifiesOtherSource) {
		updateReq.CommitSHA = &appliedSHA
	}
	updated, err := s.taskSvc.UpdateTask(r.Context(), taskID, "owner", updateReq)
	if err != nil {
		log.Printf("[Server] Task %s merged but status update note error: %v", taskID, err)
	} else if updated != nil && updated.Status == task.TaskStatusDone {
		s.DispatchTaskCompletedPush(r.Context(), updated)
		if updated.SourceRoomID != "" && s.projectStudioRepo != nil {
			s.publishInbox(updated.SourceRoomID)
		}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"applied":            true,
		"sha":                appliedSHA,
		"auto_deploy":        autoDeployTriggered,
		"deployment_pending": autoDeployTriggered,
		"message":            "Perubahan berhasil diterapkan!",
		"task":               updated,
	})
}

// applyTaskInternal merges the task pull request or task branch into the project default branch.
func (s *Server) applyTaskInternal(ctx context.Context, taskID, projectID, title, summary, branchName string, prNumber int) (*git.MergePullRequestResult, error) {
	// Re-read the persisted scope at the publication boundary. Callers may hold
	// a stale detail from before an owner narrowed the approved work.
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if detail.ProjectID != projectID {
		return nil, errors.New("task project changed; reload before applying")
	}
	policy, err := s.taskPublicationPolicy(ctx, detail)
	if err != nil {
		return nil, err
	}
	if err := taskApplyPermission(policy); err != nil {
		return nil, err
	}
	if err := s.taskApplyDeployPermission(ctx, policy, projectID); err != nil {
		return nil, err
	}
	commitTitle := fmt.Sprintf("Apply Task %s: %s", taskID, title)
	commitMessage := fmt.Sprintf("Applied via Cuan One-Click Apply.\n\nTask: %s\nSummary: %s", taskID, summary)

	var prErr error
	if prNumber > 0 {
		res, err := s.projectSvc.ApplyTaskPullRequest(ctx, projectID, prNumber, commitTitle, commitMessage, detail.CommitSHA)
		if err == nil {
			return res, nil
		}
		prErr = err
		log.Printf("[applyTaskInternal] ApplyTaskPullRequest for task %s (PR #%d) failed: %v; attempting ApplyTaskBranch fallback", taskID, prNumber, err)
	}
	if branchName != "" {
		if s.cfg != nil && s.cfg.WorkspacesDir != "" && s.projectSvc != nil {
			sourcePath := filepath.Join(s.cfg.WorkspacesDir, taskID)
			if info, err := os.Stat(sourcePath); err == nil && info.IsDir() {
				if _, _, pushErr := s.projectSvc.PushNativeTaskBranch(ctx, taskID, projectID, detail.Instructions, sourcePath, branchName, false, title); pushErr != nil {
					log.Printf("[applyTaskInternal] note: PushNativeTaskBranch for %s: %v", taskID, pushErr)
				}
				if proj, err := s.projectSvc.Get(ctx, projectID); err == nil && proj != nil && proj.LocalPath != "" {
					cmd := exec.CommandContext(ctx, "git", "-C", proj.LocalPath, "fetch", sourcePath, fmt.Sprintf("%s:%s", branchName, branchName))
					if out, fetchErr := cmd.CombinedOutput(); fetchErr != nil {
						log.Printf("[applyTaskInternal] note: local workspace branch fetch for %s: %v (%s)", taskID, fetchErr, strings.TrimSpace(string(out)))
					}
				}
			}
		}
		res, err := s.projectSvc.ApplyTaskBranch(ctx, projectID, branchName, commitTitle, commitMessage, detail.CommitSHA)
		if err == nil {
			return res, nil
		}
		if prErr != nil {
			return nil, fmt.Errorf("pull request apply failed (%v) and task branch apply failed: %w", prErr, err)
		}
		return nil, err
	}
	if prErr != nil {
		return nil, prErr
	}
	return nil, errors.New("neither pull request nor task branch is available")
}

// The exact latest attempt supplies continuation restrictions. An unrelated
// newer queued launch must neither remove nor add limits to the result applied.
func (s *Server) taskPublicationPolicy(ctx context.Context, detail *task.TaskDetailResponse) (executionpolicy.PublicationPolicy, error) {
	// Cancellation is authoritative even when an old report/merge callback is
	// still pending. Recheck at each publication boundary, not just in the UI.
	if detail == nil || detail.Status == "cancelled" || detail.Status == "canceled" {
		return executionpolicy.PublicationPolicy{}, errors.New("Task was cancelled; no changes may be published")
	}
	if a := detail.LatestAttempt; a != nil && (a.CancelRequested || a.CanceledAt != nil || a.Status == task.AttemptStatusCanceled) {
		return executionpolicy.PublicationPolicy{}, errors.New("Task execution was cancelled; no changes may be published")
	}
	if detail.LatestAttempt == nil {
		return executionpolicy.FromInstructions(detail.Instructions), nil
	}
	attemptID := detail.LatestAttempt.ID
	if s.taskSvc != nil && s.taskSvc.Store() != nil {
		if proof, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &detail.Task, attemptID); err == nil && proof != nil && proof.SourceAttemptID != "" {
			attemptID = proof.SourceAttemptID
		} else if liveProof, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &detail.Task, attemptID); err == nil && liveProof != nil && liveProof.SourceAttemptID != "" && detail.CommitSHA == liveProof.SourceCommit {
			attemptID = liveProof.SourceAttemptID
		} else if attemptIsReadOnlyObservation(detail.LatestAttempt, detail.Activities) {
			// A read-only observation attempt (readonly-scope-v2) carries a
			// read-only launch policy even when the task itself authorizes push
			// and deploy. Evaluate publication policy from the latest succeeded
			// implementation attempt so we neither grant excess authority nor
			// let the observer's read-only clamp block merging the verified PR.
			for i := len(detail.Attempts) - 1; i >= 0; i-- {
				att := detail.Attempts[i]
				if att != nil && att.ID != detail.LatestAttempt.ID && att.Status == task.AttemptStatusSucceeded && !attemptIsReadOnlyObservation(att, detail.Activities) {
					attemptID = att.ID
					break
				}
			}
		}
	}
	return s.taskSvc.AttemptPublicationPolicy(ctx, detail.ID, attemptID)
}

// taskApplyPermission governs repository publication only. Deployment is a
// separate publication axis: allow_deploy=false forbids a release, not the
// verified branch merge itself. taskApplyDeployPermission decides whether this
// particular merge would actually start one.
func taskApplyPermission(policy executionpolicy.PublicationPolicy) error {
	if policy.DenyPush {
		return errors.New("Scope task melarang publikasi perubahan ke repository; perubahan belum diterapkan")
	}
	return nil
}

// taskApplyDeployPermission refuses the merge only when merging into the
// default branch would start a deployment the approved scope forbids. A project
// without a deployable target publishes the branch without deploying anything,
// so a no-deploy scope cannot strand verified work. When the project's
// deployment state cannot be read, the merge fails closed.
func (s *Server) taskApplyDeployPermission(ctx context.Context, policy executionpolicy.PublicationPolicy, projectID string) error {
	if !policy.DenyDeploy {
		return nil
	}
	if s.projectSvc == nil {
		return errors.New("Status deployment project tidak dapat dipastikan; perubahan belum diterapkan")
	}
	proj, err := s.projectSvc.Get(ctx, projectID)
	if err != nil || proj == nil {
		return errors.New("Status deployment project tidak dapat dipastikan; perubahan belum diterapkan")
	}
	if !s.mergeWouldDeploy(ctx, proj) {
		return nil
	}
	return errors.New("Scope task melarang deployment, dan merge ini akan langsung men-deploy project; perubahan belum diterapkan")
}

// mergeWouldDeploy reports whether applying a task into the project's default
// branch actually starts a deployment. Deployment follows the deploy branch;
// a merge into another branch only publishes source.
func (s *Server) mergeWouldDeploy(ctx context.Context, proj *project.ProjectResponse) bool {
	if proj == nil {
		return false
	}
	settings := project.SettingsFromMetadata(proj.Metadata)
	if !settings.IsAutoDeployEnabled() {
		return false
	}
	defaultBranch := strings.TrimSpace(proj.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	deployBranch := strings.TrimSpace(settings.DeployBranch)
	if deployBranch == "" {
		deployBranch = defaultBranch
	}
	if deployBranch != defaultBranch {
		return false
	}
	if s.scriptDeployRepo != nil {
		if dep, err := s.scriptDeployRepo.GetDeploymentByProjectID(ctx, proj.ID); err == nil && dep != nil {
			return true
		}
	}
	return strings.TrimSpace(project.EffectiveDeployScript(proj.Metadata, proj.LocalPath)) != ""
}

// triggerAutoDeploy initiates automated live deployment when project auto_deploy is enabled.
func (s *Server) triggerAutoDeploy(ctx context.Context, projectID, taskID string) {
	s.triggerAutoDeployWithCommit(ctx, projectID, taskID, "")
}

func (s *Server) hasActivePipelineDeployment(ctx context.Context, projectID, branch string) bool {
	if s.projectDeploymentRepo == nil || projectID == "" {
		return false
	}
	deployments, err := s.projectDeploymentRepo.ListByProjectID(ctx, projectID, 10)
	if err != nil {
		return false
	}
	for _, dep := range deployments {
		if dep == nil {
			continue
		}
		if branch != "" && dep.Branch != "" && dep.Branch != branch {
			continue
		}
		if (dep.TriggerSource == "webhook" || dep.TriggerSource == "git_push") &&
			(dep.Status == db.DeploymentStatusBuilding || dep.Status == db.DeploymentStatusQueued) {
			return true
		}
	}
	return false
}

func (s *Server) triggerAutoDeployWithCommit(ctx context.Context, projectID, taskID, overrideCommitSHA string) {
	// A project default never overrides the approved task's publication limits.
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || detail.ProjectID != projectID {
		return
	}
	policy, err := s.taskPublicationPolicy(ctx, detail)
	if err != nil || policy.DenyDeploy {
		return
	}
	log.Printf("[AutoDeploy] Automated live deployment triggered for project %s (task %s)", projectID, taskID)

	if s.scriptDeployRepo != nil && s.deployerDriver != nil {
		dep, err := s.scriptDeployRepo.GetDeploymentByProjectID(ctx, projectID)
		if err == nil && dep != nil {
			log.Printf("[AutoDeploy] Found registered deployment %s for project %s, executing restart...", dep.ID, projectID)
			if err := s.deployerDriver.Restart(ctx, dep.ID); err != nil {
				log.Printf("[AutoDeploy] Restart failed for %s: %v, attempting Start...", dep.ID, err)
				_ = s.deployerDriver.Start(ctx, dep.ID)
			} else {
				log.Printf("[AutoDeploy] Deployment %s restarted successfully", dep.ID)
			}
			return
		}
	}

	if s.projectSvc != nil {
		proj, err := s.projectSvc.Get(ctx, projectID)
		if err == nil && proj != nil {
			settings := project.SettingsFromMetadata(proj.Metadata)
			branch := strings.TrimSpace(settings.DeployBranch)
			if branch == "" {
				branch = strings.TrimSpace(proj.DefaultBranch)
			}
			if branch == "" {
				branch = "main"
			}
			// Skip duplicate DeployCoordinator work when a webhook/git_push
			// deployment is already active or queued on the same release branch.
			if s.hasActivePipelineDeployment(ctx, projectID, branch) {
				log.Printf("[AutoDeploy] Skipping duplicate DeployCoordinator enqueue for project %s (task %s): active webhook/git_push deployment on %s", projectID, taskID, branch)
				return
			}
			deploySHA := strings.TrimSpace(overrideCommitSHA)
			if deploySHA == "" {
				deploySHA = detail.CommitSHA
			}
			var extraEnv map[string]string
			var secretVals []string
			if s.projectSvc != nil {
				extraEnv, secretVals = s.projectSvc.DeployEnvironmentForProject(projectID, proj.Metadata)
			}
			job := DeployJob{
				ProjectID:    projectID,
				TaskID:       taskID,
				LocalPath:    proj.LocalPath,
				DeployScript: project.EffectiveDeployScript(proj.Metadata, proj.LocalPath),
				Environment:  settings.Environment,
				ExtraEnv:     extraEnv,
				SecretValues: secretVals,
				Branch:       branch,
				CommitSHA:    deploySHA,
			}
			if s.deployCoordinator == nil {
				s.deployCoordinator = NewDeployCoordinator()
			}
			s.deployCoordinator.Enqueue(ctx, job)
			if isCuanProject(proj) {
				log.Printf("[AutoDeploy] Native Cuan project %s auto-deploy acknowledged", projectID)
			}
		}
	}
}

// hasActiveManagedReleaseClaim reports whether the current attempt (or, when
// the latest attempt is a read-only verifier, its verified source attempt)
// holds a managed_release_claim. Claims from superseded/failed older attempts
// must not veto auto-apply for a newer attempt with its own branch/PR.
func (s *Server) hasActiveManagedReleaseClaim(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	latestID := d.LatestAttempt.ID
	sourceID := ""
	if s != nil && s.taskSvc != nil && s.taskSvc.Store() != nil {
		if proof, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &d.Task, latestID); err == nil && proof != nil {
			sourceID = proof.SourceAttemptID
		}
	}
	for _, act := range d.Activities {
		if act == nil || act.ActivityType != "managed_release_claim" || act.AttemptID == nil {
			continue
		}
		if *act.AttemptID == latestID || (sourceID != "" && *act.AttemptID == sourceID) {
			return true
		}
	}
	return false
}

// commitAlreadyPublished reports whether detail.CommitSHA is already the
// running live release commit or contained within it (e.g. a no-op code task
// verifying a fix that landed before the task started).
func (s *Server) commitAlreadyPublished(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s == nil || s.projectSvc == nil || detail == nil || detail.ProjectID == "" || !releaseObjectID.MatchString(detail.CommitSHA) {
		return false
	}
	running := s.runningProjectRelease(ctx, detail)
	if running == nil || running.Commit == "" {
		return false
	}
	if detail.CommitSHA == running.Commit {
		return true
	}
	contained, err := s.projectSvc.PublishedCommitContained(ctx, detail.ProjectID, detail.CommitSHA, running.Commit)
	return err == nil && contained
}

// attemptIsReadOnlyObservation reports whether an attempt ran strictly as a
// read-only observation (typed verification/inspection kind or a runner
// repository_scope_observed event recording readonly-scope-v2).
func attemptIsReadOnlyObservation(a *task.TaskAttempt, activities []*task.TaskActivity) bool {
	if a == nil {
		return false
	}
	if task.ReadOnlyObservationAttempt(a) {
		return true
	}
	for _, act := range activities {
		if act == nil || act.ID != "repository-observation:"+a.ID || act.ActivityType != "repository_scope_observed" {
			continue
		}
		var obs struct {
			Policy string `json:"policy"`
		}
		if json.Unmarshal([]byte(act.Message), &obs) == nil && obs.Policy == task.ScopeAuditPolicy {
			return true
		}
	}
	return false
}

// hasPassedChecksForCommit reports whether an implementation attempt for
// d.CommitSHA already passed native runner project verification checks
// (Project verification: ... (exit 0)), even if a later read-only observation
// attempt recorded an empty runner_verification summary.
func hasPassedChecksForCommit(d *task.TaskDetailResponse) bool {
	if d == nil || !releaseObjectID.MatchString(d.CommitSHA) {
		return false
	}
	for _, act := range d.Activities {
		if act == nil || act.ActivityType != task.ActivityTypeRunnerVerification {
			continue
		}
		var payload struct {
			Summary string `json:"summary"`
			Changes struct {
				ResultCommit string `json:"result_commit"`
			} `json:"changes"`
		}
		if json.Unmarshal([]byte(act.Message), &payload) != nil {
			continue
		}
		resultCommit := strings.TrimSpace(payload.Changes.ResultCommit)
		if resultCommit != "" && strings.EqualFold(resultCommit, d.CommitSHA) &&
			task.PassingProjectCheckSummary(payload.Summary) {
			return true
		}
	}
	return false
}

// hasPassedChecksForLiveRelease extends hasPassedChecksForCommit only for
// post-deploy reconciliation (after taskPublicationVerifiedLive already proved
// d.CommitSHA is live and healthy), accepting a passing runner_verification
// receipt that omitted changes.result_commit (e.g. checks run directly on the
// already-merged commit).
func hasPassedChecksForLiveRelease(d *task.TaskDetailResponse) bool {
	if hasPassedChecksForCommit(d) {
		return true
	}
	if d == nil || !releaseObjectID.MatchString(d.CommitSHA) {
		return false
	}
	for _, act := range d.Activities {
		if act == nil || act.ActivityType != task.ActivityTypeRunnerVerification {
			continue
		}
		var payload struct {
			Summary string `json:"summary"`
			Changes struct {
				ResultCommit string `json:"result_commit"`
			} `json:"changes"`
		}
		if json.Unmarshal([]byte(act.Message), &payload) != nil {
			continue
		}
		if strings.TrimSpace(payload.Changes.ResultCommit) == "" && task.PassingProjectCheckSummary(payload.Summary) {
			return true
		}
	}
	return false
}

// latestAttemptAllowsAutoApply reports whether a task's attempt history allows
// auto-applying its commit/PR: either the latest attempt succeeded, OR the
// latest attempt was a read-only observation (e.g. reporting an unmerged PR on
// a read-only session) after an earlier succeeded implementation attempt with
// no failed native checks.
func latestAttemptAllowsAutoApply(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	if d.LatestAttempt.Status == task.AttemptStatusSucceeded {
		return true
	}
	if !attemptIsReadOnlyObservation(d.LatestAttempt, d.Activities) {
		return false
	}
	if nativeProjectCheckFailure(d) != "" {
		return false
	}
	for _, att := range d.Attempts {
		if att == nil || att.ID == d.LatestAttempt.ID {
			continue
		}
		if att.Status == task.AttemptStatusSucceeded && !attemptIsReadOnlyObservation(att, d.Activities) {
			return true
		}
	}
	return false
}

// autoApplyAndDeployTask is called when an agent completes a task on a project with auto_deploy enabled.
// Returns true if auto-apply/deploy was attempted, or false if skipped by policy/preconditions.
func (s *Server) autoApplyAndDeployTask(ctx context.Context, taskID, projectID string) bool {
	taskDetail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || taskDetail == nil {
		return false
	}
	if taskDetail.Status == task.TaskStatusDone || taskDetail.Status == "cancelled" || taskDetail.Status == "canceled" {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s: status is already %s", taskID, taskDetail.Status)
		return false
	}
	if !latestAttemptAllowsAutoApply(taskDetail) {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s: latest attempt not succeeded", taskID)
		return false // Never publish from an unverified agent report or failed implementation attempt.
	}
	if s.hasActiveManagedReleaseClaim(ctx, taskDetail) {
		log.Printf("[AutoDeploy] Skipping legacy auto-apply for task %s: managed release owns publication after source review", taskID)
		return false
	}
	if s.commitAlreadyPublished(ctx, taskDetail) {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s: commit %s is already contained in running release", taskID, taskDetail.CommitSHA)
		return false
	}
	if s.taskSvc != nil && s.taskSvc.Store() != nil {
		if delivery, dErr := task.NativeReleaseDeliveryForAttempt(ctx, s.taskSvc.Store(), &taskDetail.Task, taskDetail.LatestAttempt.ID); dErr == nil && delivery != nil {
			log.Printf("[AutoDeploy] Skipping auto-apply for task %s: already published by native release attempt %s", taskID, taskDetail.LatestAttempt.ID)
			return false
		}
		if liveProof, lErr := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &taskDetail.Task, taskDetail.LatestAttempt.ID); lErr == nil && liveProof != nil && liveProof.Purpose == task.NativeReleaseInspection {
			log.Printf("[AutoDeploy] Skipping auto-apply for task %s: latest attempt %s is already a native-release live inspection", taskID, taskDetail.LatestAttempt.ID)
			return false
		}
	}
	policy, err := s.taskPublicationPolicy(ctx, taskDetail)
	if err != nil {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s: policy error: %v", taskID, err)
		return false
	}
	if permErr := taskApplyPermission(policy); permErr != nil {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s: %v", taskID, permErr)
		return false
	}
	if taskDetail.ExecutionCategory != "" && taskDetail.ExecutionCategory != task.ExecutionCategoryCode {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for non-code task %s (category: %s)", taskID, taskDetail.ExecutionCategory)
		return false
	}
	if !releaseObjectID.MatchString(taskDetail.CommitSHA) {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s without valid commit SHA", taskID)
		return false
	}
	branch := taskDetail.BranchName
	if branch == "" && taskDetail.PRNumber <= 0 && s.projectSvc != nil {
		if proj, pErr := s.projectSvc.TaskWorkspace(ctx, taskDetail.ProjectID, taskDetail.Instructions); pErr == nil && proj != nil {
			if wtDir, ok := s.projectSvc.TaskWorkspaceDir(taskDetail.ID, proj); ok {
				if wtBranch := taskWorktreeCheckedOutBranch(ctx, wtDir); wtBranch != "" {
					branch = wtBranch
				}
			}
		}
	}
	if taskDetail.PRNumber <= 0 && branch == "" {
		log.Printf("[AutoDeploy] Skipping auto-apply and deploy for task %s without branch or PR", taskID)
		return false
	}
	mergeRes, err := s.applyTaskInternal(ctx, taskDetail.ID, taskDetail.ProjectID, taskDetail.Title, taskDetail.Summary, branch, taskDetail.PRNumber)
	if err != nil {
		log.Printf("[AutoDeploy] Auto-apply failed for task %s: %v", taskID, err)
		const autoApplyFailMarker = "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis"
		if !strings.Contains(taskDetail.CompleteNote, autoApplyFailMarker) || taskDetail.Status != task.TaskStatusReview {
			reviewStatus := task.TaskStatusReview
			req := task.UpdateTaskRequest{Status: &reviewStatus}
			if !strings.Contains(taskDetail.CompleteNote, autoApplyFailMarker) {
				failNote := taskDetail.CompleteNote
				if failNote != "" {
					failNote += "\n\n"
				}
				failNote += fmt.Sprintf("%s (%v). Hasil pekerjaan tetap tersimpan untuk ditinjau.", autoApplyFailMarker, err)
				req.CompleteNote = &failNote
			}
			if _, err := s.taskSvc.UpdateTask(ctx, taskID, "system", req); err != nil {
				log.Printf("[AutoDeploy] task=%s persist auto-apply failure note failed: %v", taskID, err)
			}
		}
		return false
	}
	appliedSHA := ""
	if mergeRes != nil {
		appliedSHA = mergeRes.SHA
	}
	note := taskDetail.CompleteNote
	if !strings.Contains(note, "Perubahan telah berhasil diterapkan") {
		if note != "" {
			note += "\n\n"
		}
		if appliedSHA != "" {
			note += fmt.Sprintf("🚀 Perubahan telah berhasil diterapkan (Commit %s).", appliedSHA)
		} else {
			note += "🚀 Perubahan telah berhasil diterapkan."
		}
		if !policy.DenyDeploy {
			note += " Verifikasi deployment production belum dikonfirmasi."
		}
	}
	if fresh, fErr := s.taskSvc.GetTaskDetail(ctx, taskID); fErr == nil && fresh != nil {
		if fresh.Status == task.TaskStatusDone || fresh.Status == "cancelled" || fresh.Status == "canceled" {
			log.Printf("[AutoDeploy] Skipping post-apply review transition for task %s: status became %s", taskID, fresh.Status)
			return false
		}
	}
	doneStatus := task.TaskStatusReview
	autoUpdateReq := task.UpdateTaskRequest{
		Status:       &doneStatus,
		CompleteNote: &note,
	}
	// A read-only verifier's bound source identity is immutable: recording
	// the merge commit over it breaks the native source receipt and strands
	// the task behind contradicting reviews (production: msg_be911c00...
	// verified aa9825f2, auto-apply overwrote it with merge commit 19065fa2).
	// The applied commit stays recorded in the note above.
	verifiesOtherSource, verifiesErr := s.attemptVerifiesAnotherSource(ctx, taskDetail)
	if appliedSHA != "" && !(verifiesErr == nil && verifiesOtherSource) {
		autoUpdateReq.CommitSHA = &appliedSHA
	}
	if _, err := s.taskSvc.UpdateTask(ctx, taskID, "system", autoUpdateReq); err != nil {
		log.Printf("[AutoDeploy] task=%s persist applied state failed: %v", taskID, err)
	}
	s.triggerAutoDeployWithCommit(ctx, projectID, taskID, appliedSHA)
	return true
}
