package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/executionpolicy"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

type verificationResult struct {
	Passed   bool
	TimedOut bool
	Summary  string
	Error    string
}

// runProjectVerification uses only repository-local, fixed commands. It never
// executes a command supplied by the agent or task text.
func runProjectVerification(parent context.Context, workingDir string, defaultBranch ...string) verificationResult {
	if len(defaultBranch) > 0 {
		if result := verifyDocumentationChanges(parent, workingDir, defaultBranch[0]); result != nil {
			return *result
		}
		if result := verifyGoTestOnlyChanges(parent, workingDir, defaultBranch[0]); result != nil {
			return *result
		}
	}
	if workingDir == "" {
		return verificationResult{Passed: true, Summary: "No workspace was assigned; no project verifier available."}
	}
	spec, found := detectProjectVerifier(workingDir)
	if !found {
		return verificationResult{Passed: true, Summary: task.NoSupportedProjectVerifierSummary}
	}
	env := projectVerifierBuildEnvironment(parent)
	if len(defaultBranch) > 0 {
		if base := resolveWorkspaceComparisonCommit(parent, workingDir, defaultBranch[0]); base != "" {
			if env == nil {
				env = os.Environ()
			}
			env = append(append([]string(nil), env...), "CUAN_TEST_BASE_COMMIT="+base)
		}
	}
	return runProjectVerifierCommandEnvironment(parent, workingDir, env, spec.Command, spec.Args...)
}

const ReportStateInactiveConflict = "attempt_inactive_conflict"

func (r *Runner) confirmAgentReport(ctx context.Context, claim ClaimTaskResponse) bool {
	state := r.finalAgentReportState(ctx, claim)
	return state == task.TaskStatusReview || state == task.TaskStatusDone
}

// agentReportSnapshot is one durable read of the attempt's agent reports:
// the final state (review/done/blocked, or the inactive-conflict sentinel)
// plus when the latest progress checkpoint was filed. The PTY report ticker
// needs both from a single fetch — fetching twice could pair a final state
// with a checkpoint from a different moment.
type agentReportSnapshot struct {
	finalState       string
	finalMarker      string
	progressReportAt time.Time
}

func hasFreshFinalReport(current agentReportSnapshot, baselineMarker string) bool {
	return current.finalState != "" && current.finalState != ReportStateInactiveConflict && current.finalMarker != baselineMarker
}

func (r *Runner) finalAgentReportState(ctx context.Context, claim ClaimTaskResponse) string {
	return r.agentReportSnapshot(ctx, claim).finalState
}

func (r *Runner) agentReportSnapshot(ctx context.Context, claim ClaimTaskResponse) agentReportSnapshot {
	if claim.TaskAgent == nil || claim.TaskAgent.API == "" || claim.TaskAgent.Token == "" || claim.Attempt == nil || claim.Task == nil {
		return agentReportSnapshot{}
	}
	targetURL := claim.TaskAgent.API
	if parsed, parseErr := url.Parse(targetURL); parseErr == nil {
		q := parsed.Query()
		q.Set("report_status", "1")
		parsed.RawQuery = q.Encode()
		targetURL = parsed.String()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return agentReportSnapshot{}
	}
	request.Header.Set("Authorization", "Bearer "+claim.TaskAgent.Token)
	response, err := r.httpClient.Do(request)
	if err != nil {
		return agentReportSnapshot{}
	}
	if (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) && r.cfg.RunnerToken != "" {
		// A restarted server can lose its ephemeral agent grant. The worker may
		// read only its active attempt report through the existing runner identity.
		response.Body.Close()
		query := url.Values{"task_id": {claim.Task.ID}, "runner_id": {r.cfg.RunnerID}}
		response, err = r.doRequest(ctx, http.MethodGet, "/api/v1/runner/attempts/"+url.PathEscape(claim.Attempt.ID)+"/report?"+query.Encode(), nil)
		if err != nil {
			return agentReportSnapshot{}
		}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict {
		return agentReportSnapshot{finalState: ReportStateInactiveConflict}
	}
	if response.StatusCode != http.StatusOK {
		return agentReportSnapshot{}
	}
	var snapshot task.TaskDetailResponse
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		return agentReportSnapshot{}
	}
	state := snapshot.FinalAgentReportState(claim.Attempt.ID)
	marker := snapshot.FinalAgentReportMarker(claim.Attempt.ID)
	if state != "" {
		claim.Task.Summary = snapshot.Summary
		claim.Task.CompleteNote = snapshot.CompleteNote
		claim.Task.DoDChecklist = snapshot.DoDChecklist
	}
	return agentReportSnapshot{
		finalState:       state,
		finalMarker:      marker,
		progressReportAt: snapshot.LatestProgressReportAt(claim.Attempt.ID),
	}
}

func (r *Runner) confirmAutoDeployCompliance(ctx context.Context, claim ClaimTaskResponse, hasCodeChanges bool, expectedCommit string) (bool, string) {
	if !claim.AutoDeploy {
		return true, ""
	}
	if claim.Task == nil || claim.Attempt == nil || claim.TaskAgent == nil || claim.TaskAgent.API == "" || claim.TaskAgent.Token == "" {
		return false, "Kepatuhan auto_deploy: sesi task tidak memiliki kapabilitas agent untuk memvalidasi deployment live"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, claim.TaskAgent.API, nil)
	if err != nil {
		return false, "Kepatuhan auto_deploy: gagal membuat request verifikasi: " + err.Error()
	}
	request.Header.Set("Authorization", "Bearer "+claim.TaskAgent.Token)
	response, err := r.httpClient.Do(request)
	if err != nil {
		return false, "Kepatuhan auto_deploy: gagal mengakses API task: " + err.Error()
	}
	if (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) && r.cfg.RunnerToken != "" {
		response.Body.Close()
		query := url.Values{"task_id": {claim.Task.ID}, "runner_id": {r.cfg.RunnerID}}
		response, err = r.doRequest(ctx, http.MethodGet, "/api/v1/runner/attempts/"+url.PathEscape(claim.Attempt.ID)+"/report?"+query.Encode(), nil)
		if err != nil {
			return false, "Kepatuhan auto_deploy: attempt report is unavailable"
		}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, fmt.Sprintf("Kepatuhan auto_deploy: API task mengembalikan status %d", response.StatusCode)
	}
	var snapshot struct {
		Summary      string               `json:"summary"`
		CompleteNote string               `json:"complete_note"`
		Activities   []*task.TaskActivity `json:"activities"`
	}
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		return false, "Kepatuhan auto_deploy: gagal decode snapshot task: " + err.Error()
	}

	// Smart Compliance Gate: If there are NO code modifications in the repo
	// (investigation, RCA, data clarification, third-party outage),
	// allow completion without enforcing fake live deployment.
	if !hasCodeChanges {
		if strings.TrimSpace(snapshot.Summary) == "" && strings.TrimSpace(snapshot.CompleteNote) == "" {
			return false, "Kepatuhan investigasi: tugas investigasi wajib menyertakan ringkasan temuan dan draf solusi"
		}
		return true, ""
	}

	if !task.VerifiedDeployment(snapshot.Activities, claim.Attempt, expectedCommit, time.Now().UTC()) {
		// Projects configured with a deploy_script deploy from the merged target
		// branch via DeployCoordinator after review passes, never from an unmerged
		// runner worktree branch.
		if strings.TrimSpace(claim.DeployScript) != "" {
			return true, ""
		}
		if r.verifyRegisteredPublication(ctx, claim, expectedCommit) {
			return true, ""
		}
		return false, task.PublicationVerificationUnavailableMessage
	}
	return true, ""
}

// detectRepoCodeChanges distinguishes runtime changes from a verified Markdown
// deliverable. Original task acceptance/publication criteria still apply.
func workspaceComparisonBase(ws *git.TaskWorkspace, fallback string) string {
	if ws != nil && ws.BaseCommit != "" {
		return ws.BaseCommit
	}
	if ws != nil && ws.BaseRef != "" {
		return ws.BaseRef
	}
	return fallback
}

func (r *Runner) detectRepoCodeChanges(ctx context.Context, ws *git.TaskWorkspace, defaultBranch string) (bool, string, error) {
	if ws == nil || r.gitClient == nil || ws.Path == "" {
		return false, "", nil
	}
	if git.IsMultiRepoContainer(ws.Path) {
		return r.detectMultiRepoCodeChanges(ctx, ws.Path)
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	cmdStatus := exec.CommandContext(ctx, "git", "-C", ws.Path, "status", "--porcelain")
	statusOut, err := cmdStatus.Output()
	if err != nil {
		return false, "", fmt.Errorf("repository worktree state could not be verified: %w", err)
	}
	hasUncommitted := git.HasForeignWorktreeChanges(statusOut)

	diffSummary, err := r.gitClient.GetDiffSummary(ctx, ws.Path, workspaceComparisonBase(ws, defaultBranch))
	if err != nil {
		return false, "", fmt.Errorf("pinned repository baseline comparison could not be verified: %w", err)
	}
	hasCommittedDiff := len(strings.TrimSpace(diffSummary)) > 0
	if hasUncommitted || hasCommittedDiff {
		if documentation := verifyDocumentationChanges(ctx, ws.Path, workspaceComparisonBase(ws, defaultBranch)); documentation != nil && documentation.Passed {
			return false, diffSummary, nil
		}
	}

	return (hasUncommitted || hasCommittedDiff), diffSummary, nil
}

func (r *Runner) streamOutputLogs(ctx context.Context, attemptID, stdout, stderr string) {
	var records []task.LogRecord
	now := time.Now().UTC()

	if stdout != "" {
		lines := strings.Split(stdout, "\n")
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				records = append(records, task.LogRecord{
					Stream:   "stdout",
					Line:     l,
					LoggedAt: now,
				})
			}
		}
	}

	if stderr != "" {
		lines := strings.Split(stderr, "\n")
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				records = append(records, task.LogRecord{
					Stream:   "stderr",
					Line:     l,
					LoggedAt: now,
				})
			}
		}
	}

	// Bound logs to RunnerMaxLogLines
	maxLines := r.cfg.RunnerMaxLogLines
	if maxLines <= 0 {
		maxLines = 5000
	}
	if len(records) > maxLines {
		truncatedMsg := fmt.Sprintf("[LOG TRUNCATED: log output exceeded %d lines]", maxLines)
		records = append(records[:maxLines], task.LogRecord{
			Stream:   "system",
			Line:     truncatedMsg,
			LoggedAt: now,
		})
	}

	if len(records) == 0 {
		return
	}

	// Stream to server
	payload := StreamLogsRequest{
		RunnerID:  r.cfg.RunnerID,
		AttemptID: attemptID,
		Logs:      records,
	}

	urlPath := fmt.Sprintf("/api/v1/runner/attempts/%s/logs", attemptID)
	if response, err := r.doRequest(ctx, http.MethodPost, urlPath, payload); err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		response.Body.Close()
	}
}

func (r *Runner) streamLogLine(ctx context.Context, attemptID, stream, line string) {
	payload := StreamLogsRequest{
		RunnerID:  r.cfg.RunnerID,
		AttemptID: attemptID,
		Logs: []task.LogRecord{
			{
				Stream:   stream,
				Line:     line,
				LoggedAt: time.Now().UTC(),
			},
		},
	}
	urlPath := fmt.Sprintf("/api/v1/runner/attempts/%s/logs", attemptID)
	if response, err := r.doRequest(ctx, http.MethodPost, urlPath, payload); err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		response.Body.Close()
	}
}

func (r *Runner) postExecutionGitFlow(ctx context.Context, ws *git.TaskWorkspace, t *task.Task, att *task.TaskAttempt, claim ClaimTaskResponse, compReq *CompleteAttemptRequest, lane string) {
	if ws != nil && git.IsMultiRepoContainer(ws.Path) {
		r.postExecutionMultiRepoGitFlow(ctx, ws, t, att, claim, compReq, lane)
		return
	}
	policy := executionpolicy.FromInstructions(t.Instructions).Restrict(claim.PublicationLimits)
	if claim.ManagedRelease != nil {
		// The clean source was observed before this point. Publication belongs
		// to the native release stage, never the model or this generic PR flow.
		if compReq.Status == task.AttemptStatusSucceeded && (compReq.ManagedReleaseSource == nil || validateManagedReleaseSource(claim.ManagedRelease, *compReq) != nil) {
			compReq.Status = task.AttemptStatusFailed
			compReq.ErrorMessage = "Managed release checkpoint evidence is unavailable"
		}
		return
	}
	if policy.DenyPush {
		// Preserve a developer-created local checkpoint as native source
		// identity. Observing a clean HEAD creates no commit or publication;
		// dirty/uncommitted work must never be attributed to that HEAD.
		localResult := compReq.Status == task.AttemptStatusSucceeded || (compReq.Status == task.AttemptStatusFailed && compReq.AgentReportConfirmed && compReq.ErrorMessage == "Project verification failed")
		if !policy.ReadOnlyRepository && lane == task.ExecutionCategoryCode && localResult && ws != nil {
			head, headErr := fingerprintGit(ctx, ws.Path, "rev-parse", "--verify", "HEAD")
			status, statusErr := fingerprintGit(ctx, ws.Path, "status", "--porcelain=v1", "-z", "--untracked-files=all")
			if headErr == nil && statusErr == nil && len(status) == 0 {
				compReq.CommitSHA = strings.TrimSpace(string(head))
				compReq.BranchName = ws.BranchName
			}
		}
		r.streamLogLine(ctx, att.ID, "system", "Task scope forbids publication; local files retained without automatic commit, push or PR.")
		return
	}
	if claim.PrebuiltTaskWorkspace {
		// Server-managed isolated task worktrees may carry preserved pending work
		// from a crashed or reconstructed attempt. Never silently sweep dirty or
		// untracked files into an automatic commit; publish only an already clean
		// checkpoint when publication is permitted.
		if policy.DenyDeploy || policy.ReadOnlyRepository || lane != task.ExecutionCategoryCode || compReq.Status != task.AttemptStatusSucceeded || ws == nil || r.gitClient == nil {
			return
		}
		if dirty, cleanErr := r.gitClient.WorktreeHasForeignChanges(ctx, ws.Path); cleanErr != nil || dirty {
			return
		}
		if compReq.CommitSHA == "" {
			if commit, commitErr := r.gitClient.GetLatestCommitSHA(ctx, ws.Path); commitErr == nil && commit != "" {
				compReq.CommitSHA = commit
				compReq.BranchName = ws.BranchName
			}
		}
		r.publishCleanTaskBranch(ctx, att, claim, compReq, ws, claim.DefaultBranch)
		return
	}
	if lane != task.ExecutionCategoryCode || compReq.Status != task.AttemptStatusSucceeded || ws == nil || r.gitClient == nil {
		if lane != task.ExecutionCategoryCode {
			if compReq.TestSummary == "" {
				compReq.TestSummary = fmt.Sprintf("Lane '%s' executed operational/read-only task without modifying git deployment branch.", lane)
			}
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Lane '%s' selesai: git branch deployment dan PR tidak dimodifikasi.", lane))
		}
		return
	}

	defaultBranch := claim.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	// 1. Commit only explicit task-changed paths with configured human author identity
	changedPaths, listErr := r.gitClient.ListChangedPaths(ctx, ws.Path)
	if listErr != nil {
		compReq.Status = task.AttemptStatusFailed
		compReq.ErrorMessage = fmt.Sprintf("Failed to list changed task paths: %v", listErr)
		r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
		return
	}
	var commitSHA string
	var commitErr error
	if len(changedPaths) > 0 {
		commitSHA, commitErr = r.gitClient.CommitExplicitChanges(ctx, ws.Path, changedPaths, fmt.Sprintf("feat(%s): %s", t.ID, t.Title), r.cfg.GitAuthorName, r.cfg.GitAuthorEmail)
	} else {
		commitSHA, commitErr = r.gitClient.GetLatestCommitSHA(ctx, ws.Path)
	}
	if commitErr != nil {
		compReq.Status = task.AttemptStatusFailed
		compReq.ErrorMessage = fmt.Sprintf("Failed to commit explicit task changes: %v", commitErr)
		r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
		return
	}
	if commitSHA != "" {
		compReq.CommitSHA = commitSHA
		compReq.BranchName = ws.BranchName
		r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Commit ready (explicit paths: %d): %s by %s <%s>", len(changedPaths), commitSHA, r.cfg.GitAuthorName, r.cfg.GitAuthorEmail))
	}

	// 2. Reconcile task worktree against latest target branch before publish/auto-apply.
	if ws.BaseRepoDir != "" {
		conflictAttempt := att.AttemptNumber - 1
		if conflictAttempt < 0 {
			conflictAttempt = 0
		}
		reconcileRes, reconcileErr := r.gitClient.ReconcileTaskWorktree(ctx, git.ReconcileRequest{
			WorktreePath:        ws.Path,
			BaseRepoDir:         ws.BaseRepoDir,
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
					compReq.ErrorMessage = fmt.Sprintf("Merge conflict unresolved after retry on %s; escalate task to blocked for Owner decision (%s). Target branch %s was not modified.", defaultBranch, files, defaultBranch)
					r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
					return
				}
				compReq.Status = task.AttemptStatusFailed
				compReq.ErrorMessage = fmt.Sprintf("Reconcile conflict on %s in task worktree (%s); resolve in worktree and rerun tests before publish.", defaultBranch, files)
				compReq.RequeueFeedback = fmt.Sprintf("Resolve merge conflict against %s in your isolated task worktree for files: %s. Re-run relevant tests before completing.", defaultBranch, files)
				r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
				return
			}
			compReq.Status = task.AttemptStatusFailed
			compReq.ErrorMessage = fmt.Sprintf("Pre-publish reconciliation failed on %s: %v", defaultBranch, reconcileErr)
			r.streamLogLine(ctx, att.ID, "system", compReq.ErrorMessage)
			return
		}
		if reconcileRes != nil && reconcileRes.HeadCommit != "" {
			compReq.CommitSHA = reconcileRes.HeadCommit
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Pre-publish reconciliation clean against %s (base %s, head %s).", defaultBranch, reconcileRes.BaseCommit, reconcileRes.HeadCommit))
		}
	}

	// 3. Diff summary
	diffSummary, _ := r.gitClient.GetDiffSummary(ctx, ws.Path, workspaceComparisonBase(ws, defaultBranch))
	compReq.DiffSummary = diffSummary
	if compReq.TestSummary == "" {
		compReq.TestSummary = task.NoProjectVerifierSummary
	}

	// Publication uses the task capability and the owner's saved connection.
	// Never import runner-host GitHub credentials into a Cuan user's work.
	r.publishCleanTaskBranch(ctx, att, claim, compReq, ws, defaultBranch)
}

func (r *Runner) publishCleanTaskBranch(ctx context.Context, att *task.TaskAttempt, claim ClaimTaskResponse, compReq *CompleteAttemptRequest, ws *git.TaskWorkspace, defaultBranch string) {
	if compReq.CommitSHA == "" || claim.RepoOwner == "" || claim.RepoName == "" {
		return
	}
	if err := r.publishTaskExecutionWithBundle(ctx, claim.TaskAgent, compReq, ws.Path, ws.BranchName, strings.TrimSpace(defaultBranch)); err != nil {
		r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Task publication not confirmed: %v. Local commit is preserved.", err))
	} else {
		r.streamLogLine(ctx, att.ID, "system", "Task branch saved through the project's GitHub connection.")
	}
}

func (r *Runner) processCompletionEventAndDoD(ctx context.Context, ws *git.TaskWorkspace, t *task.Task, att *task.TaskAttempt, claim ClaimTaskResponse, compReq *CompleteAttemptRequest, lane, workingDir string, projectVerificationPassed bool) {
	// 1. Emisi internal event task:attempt_succeeded beserta metadata attempt & status
	evt := AttemptSucceededEvent{
		EventID:       fmt.Sprintf("evt_%d", time.Now().UnixNano()),
		EventType:     EventTaskAttemptSucceeded,
		TaskID:        t.ID,
		AttemptID:     att.ID,
		AttemptNumber: att.AttemptNumber,
		WorkingDir:    workingDir,
		BranchName:    compReq.BranchName,
		CommitSHA:     compReq.CommitSHA,
		ExecutionLane: lane,
		Status:        compReq.Status,
		Summary:       t.Summary,
		CompleteNote:  t.CompleteNote,
		EmittedAt:     time.Now().UTC(),
		Metadata: map[string]any{
			"runner_id":      r.cfg.RunnerID,
			"exit_code":      compReq.ExitCode,
			"peak_rss_bytes": compReq.PeakRSSBytes,
			"diff_summary":   compReq.DiffSummary,
			"test_summary":   compReq.TestSummary,
		},
	}

	if r.eventBus != nil {
		r.eventBus.Publish(ctx, evt)
	} else {
		EmitAttemptSucceeded(ctx, evt)
	}

	compEvt := AttemptCompletedEvent{
		EventID:       evt.EventID,
		EventType:     evt.EventType,
		TaskID:        t.ID,
		AttemptID:     att.ID,
		AttemptNumber: att.AttemptNumber,
		RunnerID:      r.cfg.RunnerID,
		ExitCode:      compReq.ExitCode,
		WorkingDir:    workingDir,
		BranchName:    compReq.BranchName,
		CommitSHA:     compReq.CommitSHA,
		ExecutionLane: lane,
		Status:        compReq.Status,
		Summary:       t.Summary,
		CompleteNote:  t.CompleteNote,
		ErrorMessage:  att.ErrorMessage,
		SourceRoomID:  t.SourceRoomID,
		EmittedAt:     evt.EmittedAt,
		Metadata:      evt.Metadata,
	}
	if r.eventBus != nil {
		r.eventBus.PublishCompleted(ctx, compEvt)
	} else {
		EmitAttemptCompleted(ctx, compEvt)
	}

	r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Event '%s' dipancarkan untuk attempt %s (Task: '%s').",
		EventTaskAttemptSucceeded, att.ID, t.Title))

	// 2. Background Autonomous DoD Evaluator validation
	if r.dodEvaluator != nil {
		policy := executionpolicy.FromInstructions(t.Instructions).Restrict(claim.PublicationLimits)
		evalReq := DoDValidationRequest{
			RepositoryReadOnlyVerified: compReq.RepositoryVerification.Unchanged() && policy.ReadOnlyRepository,
			ProjectVerificationPassed:  projectVerificationPassed,
			CoordinatorOwnsPublication: claim.ManagedRelease != nil || task.PublicationOwnedByCoordinator(t, policy),
			Checklist:                  t.DoDChecklist, TaskID: t.ID,
			AttemptID:     att.ID,
			AttemptNumber: att.AttemptNumber,
			WorkingDir:    workingDir,
			TaskTitle:     t.Title,
			Instructions:  t.Instructions,
			Summary:       t.Summary,
			CompleteNote:  t.CompleteNote,
			ExecutionLane: lane,
			Metadata:      evt.Metadata,
		}

		evalRes, err := r.dodEvaluator.EvaluateDoD(ctx, evalReq)
		if err == nil && evalRes != nil {
			compReq.DoDValidation = evalRes
			if evalRes.Passed {
				r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Acceptance evidence gate passed (%v). Workspace checks (false may mean not checked): clean tree: %t, Tests: %t, Build: %t, Lean: %t, Docs/LP: %t.",
					evalRes.Duration.Round(time.Millisecond), evalRes.CleanWorkingTree, evalRes.TargetedTestsPass, evalRes.BuildZeroError, evalRes.LeanStandardPass, evalRes.DocsAndLPPass))
			} else {
				r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Autonomous DoD Evaluator: Ditemukan %d gap. Tindakan: %s.",
					len(evalRes.Gaps), evalRes.Action))
				for i, gap := range evalRes.Gaps {
					if i >= 5 {
						r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("  ... (+%d gap lainnya)", len(evalRes.Gaps)-5))
						break
					}
					r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("  - %s", gap))
				}
				if evalRes.Action == "auto_requeue" {
					compReq.RequeueFeedback = evalRes.RequeueInstructions
					r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Auto-Requeue: Task dijadwalkan ulang ke attempt #%d dengan timeout adaptif %v.",
						evalRes.NextAttemptNumber, evalRes.NextTimeout))
				}
			}
		} else if err != nil {
			r.streamLogLine(ctx, att.ID, "system", fmt.Sprintf("Catatan evaluasi DoD otonom: %v", err))
		}
	}
}
