package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskcli"
)

func (s *Server) runnerAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Runner-Token")
		if token == "" {
			authHeader := r.Header.Get("Authorization")
			if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				token = strings.TrimSpace(authHeader[7:])
			}
		}

		if token != "" {
			hasDistinctRunnerToken := s.cfg.RunnerToken != "" &&
				subtle.ConstantTimeCompare([]byte(s.cfg.RunnerToken), []byte(s.cfg.AuthSecret)) != 1
			runnerTokenMatch := s.cfg.RunnerToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.RunnerToken)) == 1
			authSecretMatch := !hasDistinctRunnerToken && s.cfg.AuthSecret != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.AuthSecret)) == 1
			if runnerTokenMatch || authSecretMatch {
				next.ServeHTTP(w, r)
				return
			}
			if owner, err := s.authSvc.ValidateToken(r.Context(), token); err == nil && owner != nil {
				next.ServeHTTP(w, r)
				return
			}
		}

		respondJSONError(w, http.StatusUnauthorized, "unauthorized: runner token is invalid or missing")
	})
}

func (s *Server) handleRunnerHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req runner.HeartbeatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	resp, err := s.runnerSvc.Heartbeat(r.Context(), req, s.cfg.RunnerLeaseDuration)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("heartbeat failed: %v", err))
		return
	}

	respondJSON(w, http.StatusOK, resp)
}

// assignedAccountForClaim resolves the brain a claimed task is pinned to.
//
// Dedicated agents pin to their bound account, resolved through the same
// account-side binding fallback the launch queue uses (assignedBrainAccount):
// the exact connection match silently misses agents whose ConnectionID the
// SQL repository cannot derive, which left such tasks running on an
// unrelated provider's brain.
//
// The public @cuan identity is the deliberate exception: it is a facade over
// the whole brain pool, not a specific harness (see providerRoutes'
// cuanPoolPrimary and the native-public admission lease). Pinning its tasks
// to the one account its row happens to bind (@pin5 in production) made the
// runner refuse every relaunch while that account cooled down — even as
// healthy pool brains sat idle — because LeaseSpecificBrain honours the
// pin. Leave the claim unpinned so the runner leases the healthy pool
// (vision-filtered when the task requires it), exactly as chat does.
func assignedAccountForClaim(owner string, a *db.Agent) string {
	if a == nil || isPublicCuanIdentity(a) {
		return ""
	}
	if acc := assignedBrainAccount(owner, a); acc != nil {
		return acc.ID
	}
	return ""
}

const (
	externalRunnerHeartbeatWindow   = 10 * time.Minute
	externalRunnerHeartbeatMaxFails = 2
)

// externalRunnerHeartbeatQuarantined returns true when a remote runner has lost
// its active-attempt lease repeatedly in a short window. Returning true keeps
// the server from starving the healthy local runner or letting the same flaky
// remote runner consume retry budgets on identical heartbeat failures.
func (s *Server) externalRunnerHeartbeatQuarantined(ctx context.Context, runnerID string, now time.Time) bool {
	if s == nil || s.db == nil || !s.isExternalCodeRunner(runnerID) {
		return false
	}
	cutoff := now.Add(-externalRunnerHeartbeatWindow)
	var failures int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM task_attempts
		WHERE runner_id = $1
		  AND status = 'interrupted'
		  AND finished_at >= $2
		  AND error_message LIKE 'Runner heartbeat lost%'
	`, runnerID, cutoff).Scan(&failures)
	if err != nil {
		return false
	}
	return failures >= externalRunnerHeartbeatMaxFails
}

func (s *Server) preferAvailableCodeRunner(ctx context.Context, runnerID string) context.Context {
	preferred, project := s.cfg.PreferredCodeRunnerID, s.cfg.PreferredCodeProjectID
	if preferred == "" || project == "" || runnerID == preferred {
		return ctx
	}
	if runnerID != s.cfg.RunnerID && runnerID != "cuan-runner" {
		return ctx
	}
	r, err := s.runnerSvc.GetRunner(ctx, preferred)
	now := time.Now()
	if err != nil || r == nil || r.Status != runner.StatusIdle || r.ClaimsPaused || now.Sub(r.LastHeartbeatAt) > 30*time.Second {
		return ctx
	}
	if s.externalRunnerHeartbeatQuarantined(ctx, preferred, now.UTC()) {
		return ctx
	}
	return runner.WithCodeClaimGrace(ctx, project, now.Add(-15*time.Second))
}

func (s *Server) isExternalCodeRunner(id string) bool {
	return id != "" && id == s.cfg.PreferredCodeRunnerID && id != s.cfg.RunnerID && id != "cuan-runner"
}

func (s *Server) handleRunnerClaim(w http.ResponseWriter, r *http.Request) {
	var req runner.ClaimTaskRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	claimContext := s.preferAvailableCodeRunner(r.Context(), req.RunnerID)
	external := s.isExternalCodeRunner(req.RunnerID)
	if external && s.externalRunnerHeartbeatQuarantined(r.Context(), req.RunnerID, time.Now().UTC()) {
		log.Printf("runner claim quarantined external runner=%s reason=repeated_heartbeat_loss", req.RunnerID)
		respondJSON(w, http.StatusOK, runner.ClaimTaskResponse{Claimed: false})
		return
	}
	if external {
		claimContext = runner.WithExternalVerification(claimContext, req.SupportsVerificationSource, s.cfg.PreferredCodeProjectID)
	} else if s.cfg.PreferredCodeRunnerID != "" && s.cfg.PreferredCodeRunnerID != req.RunnerID && (req.RunnerID == s.cfg.RunnerID || req.RunnerID == "cuan-runner") {
		claimContext = runner.WithPreferredExternalRunner(claimContext, s.cfg.PreferredCodeRunnerID)
	}
	resp, err := s.runnerSvc.Claim(claimContext, req, s.cfg.RunnerLeaseDuration)
	if err != nil {
		log.Printf("runner claim failed runner=%s err=%v", req.RunnerID, err)
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("claim failed: %v", err))
		return
	}

	if resp.Claimed && external && resp.Verification != nil && resp.Verification.IsolatedWorkspace && resp.Verification.FinalizeAttemptID == "" {
		resp.DownloadVerificationSource = true
	}
	if resp.Claimed && external && resp.Task != nil && resp.Task.ProjectID != "" &&
		resp.Task.ProjectID == s.cfg.PreferredCodeProjectID {
		resp.RemoteTerminalWatch = true
	}

	if resp.Claimed && resp.NativeRelease != nil {
		// No model capability, visual recipe or generic project workspace may
		// be issued to a native stage. The native execution path prepares its
		// own exact source; it remains disabled until that path is wired.
		resp.WorkingDir, resp.Environment, resp.AgentPrompt = "", "", ""
		resp.AutoDeploy = false
		resp.OwnerID = resp.NativeRelease.OwnerID
		respondJSON(w, http.StatusOK, resp)
		return
	}
	if resp.Claimed && resp.Verification != nil && resp.Verification.FinalizeAttemptID != "" {
		respondJSON(w, http.StatusOK, resp)
		return
	}

	if resp.Claimed && resp.Task != nil && resp.Attempt != nil {
		resp.OwnerID, _ = s.authSvc.OwnerID(r.Context())
		// Route the worker to the brain this task was assigned to. Without this the
		// runner leases any healthy brain, so a task assigned to a CommandCode
		// agent ran silently on another provider's brain and could never satisfy
		// its own runtime contract.
		if assigned := strings.TrimSpace(resp.Task.AssignedAgent); assigned != "" {
			if a, err := s.agentRepo.GetAgentByID(r.Context(), assigned); err == nil && a != nil {
				resp.AssignedHarness = db.NormalizeHarness(a.Harness, a.Provider)
				resp.AssignedAccountID = assignedAccountForClaim(resp.OwnerID, a)
			}
		}
		// Owner feedback is stored with the queued attempt. A bound launch
		// still supplies the full context for coordinator-managed attempts.
		claimRevision := resp.Attempt.QueuedRevision
		detail, detailErr := s.taskSvc.GetTaskDetail(r.Context(), resp.Task.ID)
		if detailErr != nil && resp.LiveInspection != nil {
			_, _ = s.runnerSvc.Complete(r.Context(), resp.Attempt.ID, runner.CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "Inspection task context could not be verified; no model execution was started"})
			respondJSONError(w, http.StatusServiceUnavailable, "Inspection task context is unavailable")
			return
		}
		if detailErr == nil {
			if launches, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
				launch, launchErr := launches.LaunchForAttempt(r.Context(), resp.Attempt.ID)
				if launchErr != nil {
					log.Printf("runner claim launch lookup failed task=%s attempt=%s err=%v", resp.Task.ID, resp.Attempt.ID, launchErr)
					s.releaseFailedClaim(r.Context(), resp, req.RunnerID, "claim launch unavailable")
					respondJSONError(w, http.StatusInternalServerError, "claim launch unavailable")
					return
				}
				if launch != nil {
					claimRevision = launch.Revision
				}
			}
			resp.RequiresVision = s.runnerClaimRequiresVision(r.Context(), resp, detail, claimRevision)
			if resp.LiveInspection != nil {
				if !s.liveInspectionMatchesRelease(r.Context(), detail, resp.LiveInspection) {
					_, _ = s.runnerSvc.Complete(r.Context(), resp.Attempt.ID, runner.CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: task.StaleInspectionReleaseMessage})
					respondJSONError(w, http.StatusConflict, "Inspection no longer matches the running release")
					return
				}
				path, snapshotErr := s.projectSvc.VerificationSnapshot(r.Context(), detail.ProjectID, detail.ID, resp.LiveInspection.SnapshotSourceCommit(), resp.LiveInspection.TargetCommit)
				if snapshotErr != nil {
					_, _ = s.runnerSvc.Complete(r.Context(), resp.Attempt.ID, runner.CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "The prepared inspection snapshot changed or became unavailable; no model execution was started"})
					respondJSONError(w, http.StatusServiceUnavailable, "Inspection snapshot could not be verified")
					return
				}
				if resp.Task != nil && resp.Task.ProjectID == "" {
					resp.Task.ProjectID = detail.ProjectID
				}
				if recipeErr := s.bindRunnerVisualRecipe(r.Context(), resp, path, claimRevision); recipeErr != nil {
					_, _ = s.runnerSvc.Complete(r.Context(), resp.Attempt.ID, runner.CompleteAttemptRequest{RunnerID: req.RunnerID, Status: task.AttemptStatusFailed, ExitCode: 1, ErrorMessage: "Registered visual recipe could not be bound; no model execution was started"})
					respondJSONError(w, http.StatusServiceUnavailable, "Visual verification recipe unavailable")
					return
				}
				if resp.VisualRecipe != nil {
					resp.RequiresVision = true
				}

				resp.WorkingDir, resp.Environment, resp.AutoDeploy = path, "", false
				resp.OwnerID = resp.LiveInspection.OwnerID
			}
		}
		if executionpolicy.StandaloneArtifactWork(resp.Task.Instructions) {
			projectContext, contextErr := s.projectSvc.TaskContext(r.Context(), resp.Task.ProjectID, resp.Task.Instructions)
			if contextErr != nil {
				respondJSONError(w, 503, "The saved task context is unavailable")
				return
			}
			path, workspaceErr := s.projectSvc.TaskExecutionWorkspace(r.Context(), resp.Task.ID, resp.Task.Instructions, projectContext)
			if errors.Is(workspaceErr, project.ErrExecutionWorkspaceMissing) {
				path, workspaceErr = s.projectSvc.ReconstructTaskExecutionWorkspace(r.Context(), resp.Task.ID, projectContext)
			}
			if workspaceErr != nil {
				respondJSONError(w, 503, "The task output workspace could not be prepared")
				return
			}
			resp.WorkingDir, resp.Environment, resp.AutoDeploy = path, "", false
			resp.ProjectRepo, resp.RepoURL, resp.RepoOwner, resp.RepoName = "", "", "", ""
			resp.DefaultBranch, resp.DeployBranch = "", ""
		} else if !external && s.projectSvc != nil && resp.Verification == nil && resp.LiveInspection == nil && detailErr == nil && detail != nil {
			lane := task.NormalizeExecutionCategory(detail.ExecutionCategory)
			policy := executionpolicy.FromInstructions(detail.Instructions).Restrict(resp.PublicationLimits)
			isCodeLane := lane == "" || lane == task.ExecutionCategoryCode
			isWritableOps := lane == task.ExecutionCategoryOps && !policy.DenyPush && !policy.ReadOnlyRepository
			if isCodeLane || isWritableOps {
				if detail.ProjectID != "" {
					if projectContext, contextErr := s.projectSvc.TaskContext(r.Context(), detail.ProjectID, detail.Instructions); contextErr == nil && projectContext != nil && projectContext.LocalPath != "" {
						if _, stErr := os.Stat(filepath.Join(projectContext.LocalPath, ".git")); stErr == nil {
							if isCodeLane && len(detail.Attempts) <= 1 {
								_ = s.projectSvc.RefreshExecutionBase(r.Context(), projectContext)
							}
							workDir, wsErr := s.projectSvc.TaskExecutionWorkspace(r.Context(), detail.ID, detail.Instructions, projectContext)
							if errors.Is(wsErr, project.ErrExecutionWorkspaceMissing) {
								workDir, wsErr = s.projectSvc.ReconstructTaskExecutionWorkspace(r.Context(), detail.ID, projectContext)
							}
							if wsErr == nil && workDir != "" {
								resp.WorkingDir = workDir
								resp.PrebuiltTaskWorkspace = true
							}
						}
					}
				}
				if isCodeLane && resp.WorkingDir == "" && !s.taskIsCustomerScoped(r.Context(), detail) && s.cfg != nil && strings.TrimSpace(s.cfg.WorkspacesDir) != "" {
					if containerDir, _, cErr := s.taskGitClient().PrepareMultiRepoContainer(r.Context(), s.cfg.WorkspacesDir, detail.ID, nil); cErr == nil && containerDir != "" {
						resp.WorkingDir = containerDir
						resp.MultiRepoWorkspace = true
					}
				}
			}
		}
		claimCtx := r.Context()
		if resp.WorkingDir != "" {
			claimCtx = context.WithValue(claimCtx, taskAgentWorkspaceKey{}, resp.WorkingDir)
		}
		claimContextParts := []string{claimRevision}
		if reconstruction := project.WorkspaceReconstructionContext(resp.WorkingDir); reconstruction != "" {
			claimContextParts = append(claimContextParts, reconstruction)
		}
		if catalog := s.syncedProjectsCatalogPrompt(r.Context(), detail); catalog != "" {
			claimContextParts = append(claimContextParts, catalog)
		}
		env, prompt, _, cleanupCap, err := s.issueTaskAgent(claimCtx, resp.Task.ID, resp.Attempt.ID, resp.Attempt.AgentName, claimContextParts...)
		if err != nil {
			log.Printf("runner claim session preparation failed task=%s attempt=%s err=%v", resp.Task.ID, resp.Attempt.ID, err)
			s.releaseFailedClaim(r.Context(), resp, req.RunnerID, "could not prepare task session")
			respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("could not prepare task session: %v", err))
			return
		}
		if len(env) == 0 {
			if cleanupCap != nil {
				cleanupCap()
			}
			log.Printf("runner claim returned empty task capability env task=%s attempt=%s", resp.Task.ID, resp.Attempt.ID)
			s.releaseFailedClaim(r.Context(), resp, req.RunnerID, "could not prepare task capability")
			respondJSONError(w, http.StatusInternalServerError, "could not prepare task capability")
			return
		}
		capPath := strings.TrimPrefix(env[0], "CUAN_TASK_CAPABILITY_FILE=")
		raw, err := os.ReadFile(capPath)
		if err != nil {
			if cleanupCap != nil {
				cleanupCap()
			}
			log.Printf("runner claim capability read failed task=%s attempt=%s err=%v", resp.Task.ID, resp.Attempt.ID, err)
			s.releaseFailedClaim(r.Context(), resp, req.RunnerID, "could not read task capability")
			respondJSONError(w, http.StatusInternalServerError, "could not read task capability")
			return
		}
		var cap taskcli.Capability
		if err := json.Unmarshal(raw, &cap); err != nil {
			if cleanupCap != nil {
				cleanupCap()
			}
			log.Printf("runner claim capability decode failed task=%s attempt=%s raw_len=%d err=%v", resp.Task.ID, resp.Attempt.ID, len(raw), err)
			s.releaseFailedClaim(r.Context(), resp, req.RunnerID, "could not decode task capability")
			respondJSONError(w, http.StatusInternalServerError, "could not encode task capability")
			return
		}
		resp.TaskAgent = &runner.TaskAgentCapability{API: cap.API, Token: cap.Token, TaskID: cap.TaskID, AttemptID: cap.AttemptID, ArtifactsDir: cap.ArtifactsDir, ReportFile: cap.ReportFile}
		resp.AgentPrompt = prompt + s.runnerRecoveryContext(r.Context(), resp.Task.ID, resp.Attempt.ID)
		_ = os.Remove(capPath)
		_ = os.Remove(filepath.Dir(capPath))
	}

	respondJSON(w, http.StatusOK, resp)
}

func (s *Server) releaseFailedClaim(ctx context.Context, resp *runner.ClaimTaskResponse, runnerID, reason string) {
	if s == nil || s.runnerSvc == nil || resp == nil || resp.Attempt == nil || resp.Attempt.ID == "" {
		return
	}
	_, err := s.runnerSvc.Complete(ctx, resp.Attempt.ID, runner.CompleteAttemptRequest{
		RunnerID:     runnerID,
		Status:       task.AttemptStatusFailed,
		ExitCode:     1,
		ErrorMessage: reason + "; attempt released immediately instead of waiting for lease expiry.",
	})
	if err != nil {
		log.Printf("runner claim release failed attempt=%s err=%v", resp.Attempt.ID, err)
	}
}

func (s *Server) runnerRecoveryContext(ctx context.Context, taskID, currentAttemptID string) string {
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || detail == nil {
		return ""
	}
	var b strings.Builder
	for _, attempt := range detail.Attempts {
		if attempt == nil || attempt.ID == currentAttemptID {
			continue
		}
		b.WriteString("\n\n## Previous attempt context\n")
		fmt.Fprintf(&b, "Attempt %s: status=%s", attempt.ID, attempt.Status)
		if attempt.ErrorMessage != "" {
			fmt.Fprintf(&b, "; error=%s", attempt.ErrorMessage)
		}
		b.WriteString("\n")
		previous := *detail
		previous.LatestAttempt = attempt
		b.WriteString(taskRecoveryContext(&previous))
		break
	}
	for i := len(detail.Activities) - 1; i >= 0; i-- {
		activity := detail.Activities[i]
		if activity == nil || activity.AttemptID == nil || *activity.AttemptID == currentAttemptID || activity.ActivityType != "agent_report" {
			continue
		}
		message := strings.TrimSpace(activity.Message)
		if len([]rune(message)) > 4000 {
			message = string([]rune(message)[:4000]) + "…"
		}
		b.WriteString("Previous agent report:\n")
		b.WriteString(message)
		b.WriteString("\nContinue from this evidence; re-check it before relying on it.\n")
		break
	}
	if roomID := strings.TrimSpace(detail.SourceRoomID); roomID != "" && s.projectStudioRepo != nil {
		b.WriteString("\n\n## Source conversation (read-only cross-chat context enabled for internal tasks)\n")
		fmt.Fprintf(&b, "Room ID: %s — use `cuan chat messages %s --limit 50 [--before <msg-id>]` (or `--all` for full history, `cuan chat list` for other rooms including customer support chats).\n", roomID, roomID)
		if msgs, msgErr := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID); msgErr == nil && len(msgs) > 0 {
			var recentUser []string
			budget := 2400
			for i := len(msgs) - 1; i >= 0 && len(recentUser) < 6 && budget > 0; i-- {
				m := msgs[i]
				if m.AuthorType != "user" {
					continue
				}
				text := strings.TrimSpace(m.Content)
				if text == "" {
					continue
				}
				clipped := truncateProjectText(text, 600)
				if len(clipped) > budget && len(recentUser) > 0 {
					break
				}
				budget -= len(clipped)
				recentUser = append(recentUser, clipped)
			}
			if len(recentUser) > 0 {
				b.WriteString("Latest PO messages:\n")
				for i := len(recentUser) - 1; i >= 0; i-- {
					b.WriteString("- ")
					b.WriteString(recentUser[i])
					b.WriteString("\n")
				}
			}
		}
	}
	var revisions []string
	seenRev := make(map[string]bool)
	revBudget := 5000
	for i := len(detail.Activities) - 1; i >= 0 && len(revisions) < 6 && revBudget > 0; i-- {
		a := detail.Activities[i]
		if a == nil || a.ActivityType != "comment" || !strings.HasPrefix(strings.TrimSpace(a.Message), "Revision requested:") {
			continue
		}
		text := strings.TrimSpace(a.Message)
		body := strings.TrimLeft(strings.TrimPrefix(text, "Revision requested:"), "\r\n ")
		if text == "" || seenRev[text] || isTypedSystemLaunchRevision(body) || strings.HasPrefix(body, "Scope: read-only repository") {
			continue
		}
		seenRev[text] = true
		clipped := truncateProjectText(text, 1200)
		if len(clipped) > revBudget && len(revisions) > 0 {
			break
		}
		revBudget -= len(clipped)
		revisions = append(revisions, clipped)
	}
	if len(revisions) > 0 {
		b.WriteString("\n\n## Retained revision directions (latest PO & coordinator updates)\n")
		for i := len(revisions) - 1; i >= 0; i-- {
			b.WriteString(revisions[i])
			b.WriteString("\n\n")
		}
	}
	for i := len(detail.Activities) - 1; i >= 0; i-- {
		a := detail.Activities[i]
		if a != nil && strings.HasPrefix(a.Message, "Auto-Requeue:") {
			b.WriteString("\nSaved revision feedback (not new authorization):\n" + truncateProjectText(a.Message, 6000) + "\n")
			break
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String()
}

func (s *Server) handleRunnerStreamLogs(w http.ResponseWriter, r *http.Request) {
	attemptID := chi.URLParam(r, "id")
	var req runner.StreamLogsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if err := s.taskSvc.AppendAttemptLogs(r.Context(), attemptID, req.Logs, s.cfg.RunnerMaxLogLines); err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to append logs: %v", err))
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":   "ok",
		"appended": len(req.Logs),
	})
}

func (s *Server) handleRunnerGetStreamLogs(w http.ResponseWriter, r *http.Request) {
	attemptID := chi.URLParam(r, "id")
	att, err := s.taskSvc.GetAttempt(r.Context(), attemptID)
	if err != nil || att == nil {
		respondJSONError(w, http.StatusNotFound, "Attempt not found")
		return
	}

	afterID, _ := strconv.ParseInt(r.URL.Query().Get("after_id"), 10, 64)
	if afterID == 0 {
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if offset > 0 {
			afterID = offset
		}
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}

	logs, err := s.taskSvc.GetAttemptLogs(r.Context(), attemptID, afterID, limit)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get logs: %v", err))
		return
	}
	if logs == nil {
		logs = []*task.LogRecord{}
	}

	nextOffset := afterID
	if len(logs) > 0 {
		nextOffset = logs[len(logs)-1].ID
	}

	isFinal := att.Status != task.AttemptStatusQueued && att.Status != task.AttemptStatusRunning

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"attempt_id": attemptID,
		"status":     att.Status,
		"is_final":   isFinal,
		"offset":     nextOffset,
		"total":      len(logs),
		"logs":       logs,
	})
}

func (s *Server) handleRunnerSteer(w http.ResponseWriter, r *http.Request) {
	attemptID := chi.URLParam(r, "id")
	var req runner.SteerAttemptRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if strings.TrimSpace(req.Prompt) == "" {
		respondJSONError(w, http.StatusBadRequest, "prompt is required")
		return
	}

	if req.Author == "" {
		if owner := auth.GetOwnerFromContext(r.Context()); owner != nil && owner.Email != "" {
			req.Author = owner.Email
		} else {
			req.Author = "user"
		}
	}

	if s.runnerSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "runner service not available")
		return
	}

	resp, err := s.runnerSvc.Steer(r.Context(), attemptID, req)
	if err != nil {
		if errors.Is(err, task.ErrAttemptNotFound) {
			respondJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRunnerComplete(w http.ResponseWriter, r *http.Request) {
	attemptID := chi.URLParam(r, "id")
	var req runner.CompleteAttemptRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	att, err := s.runnerSvc.Complete(r.Context(), attemptID, req)
	if err != nil {
		log.Printf("[runner-completion] attempt=%s runner=%s rejected: %v", attemptID, req.RunnerID, err)
		if errors.Is(err, task.ErrAttemptFinal) {
			saved, _ := s.taskSvc.GetAttempt(r.Context(), attemptID)
			respondJSON(w, http.StatusOK, map[string]any{"ignored": true, "attempt": saved})
			return
		}
		if errors.Is(err, task.ErrRequestConflict) || errors.Is(err, task.ErrInvalidTaskInput) {
			if s.runnerSvc != nil {
				if settled, settleErr := s.runnerSvc.FailRejectedCompletion(r.Context(), attemptID, req, err.Error()); settleErr == nil && settled && s.taskSvc != nil {
					s.kickTaskLaunches()
				}
			}
			respondJSONError(w, http.StatusConflict, "The execution context changed. Saved work was preserved; completion was not accepted.")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to complete attempt: %v", err))
		return
	}

	// Clean up task/attempt terminal sessions cleanly without disturbing the project's interactive terminal.
	if att != nil {
		if s.terminalManager != nil {
			_ = s.terminalManager.CloseSession(att.TaskID)
			_ = s.terminalManager.CloseSession(att.ID)
			// Do NOT call ResetProjectSession here: the interactive Project Terminal
			// must stay alive when a runner attempt completes. Only the task's own
			// terminal session (att.TaskID / att.ID) is closed above.
		}
		if s.taskSvc != nil {
			t, tErr := s.taskSvc.GetTaskDetail(r.Context(), att.TaskID)
			if tErr == nil && t != nil && (t.Status == task.TaskStatusDone || t.Status == "cancelled" || t.Status == "canceled" || t.Status == "failed") {
				if err := s.taskSvc.FinishTaskLaunches(r.Context(), att.TaskID, "stopped"); err != nil {
					log.Printf("[runner] finish launches failed task=%s: %v", att.TaskID, err)
				}
			} else {
				_ = s.taskSvc.StopActiveLaunches(r.Context(), att.TaskID, "stopped")
			}
			s.kickTaskLaunches()
		}
	}

	// Trigger autonomous scrum engine for attempt completion
	s.onRunnerAttemptCompleted(r.Context(), att)

	respondJSON(w, http.StatusOK, att)
}

func (s *Server) handleListRunners(w http.ResponseWriter, r *http.Request) {
	_, _ = s.runnerSvc.ReconcileExpiredLeases(r.Context())

	runners, err := s.runnerSvc.ListRunners(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to list runners: %v", err))
		return
	}
	if runners == nil {
		runners = []*runner.RunnerInfo{}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"runners": runners,
		"total":   len(runners),
	})
}

func (s *Server) handleGetRunner(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rInfo, err := s.runnerSvc.GetRunner(r.Context(), id)
	if err != nil {
		if errors.Is(err, runner.ErrRunnerNotFound) {
			respondJSONError(w, http.StatusNotFound, "Runner not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get runner: %v", err))
		return
	}

	respondJSON(w, http.StatusOK, rInfo)
}

func (s *Server) handleReconcileLeases(w http.ResponseWriter, r *http.Request) {
	interrupted, err := s.runnerSvc.ReconcileExpiredLeases(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("reconcile leases failed: %v", err))
		return
	}
	if interrupted == nil {
		interrupted = []*task.TaskAttempt{}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"interrupted_count": len(interrupted),
		"attempts":          interrupted,
	})
}
