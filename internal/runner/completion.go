package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/taskfsm"
)

// Complete handles completion report from a runner daemon.
func (s *RunnerService) Complete(ctx context.Context, attemptID string, req CompleteAttemptRequest) (*task.TaskAttempt, error) {
	switch req.Status {
	case task.AttemptStatusSucceeded, task.AttemptStatusFailed, task.AttemptStatusCanceled, task.AttemptStatusInterrupted:
	default:
		return nil, task.ErrInvalidTaskInput
	}
	att, err := s.taskStore.GetAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}

	if att.RunnerID != req.RunnerID {
		return nil, task.ErrRequestConflict
	}
	if att.Status != task.AttemptStatusRunning && att.Status != task.AttemptStatusQueued {
		return nil, task.ErrAttemptFinal
	}
	latest, err := s.taskStore.GetLatestAttempt(ctx, att.TaskID)
	if err != nil {
		return nil, err
	}
	if latest == nil || latest.ID != att.ID {
		return nil, task.ErrAttemptFinal
	}
	currentTask, intentErr := s.taskStore.GetTask(ctx, att.TaskID)
	if intentErr != nil {
		return nil, intentErr
	}
	intent, intentErr := task.VerificationIntentForAttempt(ctx, s.taskStore, currentTask, att.ID)
	if intentErr != nil {
		return nil, intentErr
	}
	liveInspection, liveErr := task.LiveInspectionForAttempt(ctx, s.taskStore, currentTask, att.ID)
	if liveErr != nil {
		return nil, fmt.Errorf("completion inspection intent: %w", liveErr)
	}
	var effects []func()
	var completionActivities []*task.TaskActivity
	var nextAttempt *task.TaskAttempt
	readOnlyVerified := false

	now := time.Now().UTC()
	att.FinishedAt = &now
	att.PeakRSSBytes = req.PeakRSSBytes
	att.ExitCode = &req.ExitCode

	var managedBinding *ManagedReleaseClaim
	var managedHandoff *task.TaskActivity
	var nativeDelivery *task.TaskActivity
	// An attempt is only graded on acceptance evidence it is authorized to
	// produce. A managed-release developer owns implementation and a local
	// checkpoint; a read-only verifier owns inspection. Publication stays with
	// the coordinator, so a publication criterion cannot requeue this attempt.
	var acceptanceOwnership task.AcceptanceOwnership
	status := req.Status
	if IsInfraFault(status, req.ErrorMessage, req.ExitCode) {
		status = task.AttemptStatusInterrupted
	} else if req.ExitCode != 0 && status != task.AttemptStatusCanceled {
		status = task.AttemptStatusFailed
	}
	if status == task.AttemptStatusSucceeded {
		binding, bindingErr := s.managedReleaseClaimForCompletion(ctx, currentTask, att)
		if bindingErr == nil {
			bindingErr = validateManagedReleaseSource(binding, req)
		}
		managedBinding = binding
		if bindingErr != nil {
			status = task.AttemptStatusFailed
			att.ErrorMessage = "Managed release admission or source could not be verified; completion was not accepted"
		}
	}
	if status == task.AttemptStatusSucceeded && req.AgentReportRequired && !req.AgentReportConfirmed {
		status = task.AttemptStatusFailed
		att.ErrorMessage = "Agent finished without a confirmed final task report"
	}
	if status == task.AttemptStatusSucceeded {
		current, err := s.taskStore.GetTask(ctx, att.TaskID)
		if err != nil {
			return nil, err
		}
		if current == nil {
			return nil, task.ErrTaskNotFound
		}
		limits, err := task.AttemptPublicationPolicy(ctx, s.taskStore, current, att.ID)
		if err != nil {
			return nil, err
		}
		acceptanceOwnership.CoordinatorOwnsPublication = managedBinding != nil || task.PublicationOwnedByCoordinator(current, limits)
		activities, readErr := s.taskStore.ListActivities(ctx, att.TaskID)
		if readErr != nil {
			return nil, readErr
		}
		expected, recipeErr := task.BoundVisualRecipe(activities, current.ID, att.ID)
		if recipeErr != nil {
			return nil, recipeErr
		}
		if expected != nil || req.VisualVerification != nil {
			if expected == nil || liveInspection == nil || expected.SourceCommit != liveInspection.TargetCommit || !req.VisualVerification.Valid() || req.VisualVerification.Recipe != *expected || !req.RepositoryVerification.Unchanged() || req.VisualVerification.Baseline != req.RepositoryVerification.Baseline {
				status = task.AttemptStatusFailed
				att.ErrorMessage = "Registered visual verification lacks its bound recipe, capture manifest or unchanged source"
			} else {
				recorded := task.VisualVerificationForAttempt(activities, current.ID, att.ID, req.RunnerID)
				given, _ := json.Marshal(req.VisualVerification)
				saved, _ := json.Marshal(recorded)
				if recorded == nil || string(given) != string(saved) {
					status = task.AttemptStatusFailed
					att.ErrorMessage = "Native visual capture was not durably recorded before completion"
				}

			}
		}
		if liveInspection != nil {
			if _, err := task.ValidateLiveInspection(ctx, s.taskStore, current, att.ID); err != nil {
				return nil, fmt.Errorf("completion inspection source validation: %w", err)
			}
			identityVerified := req.SourceAncestryVerified && !req.CurrentOutcomeVerified
			if liveInspection.Purpose == task.CurrentOutcomeInspection {
				identityVerified = req.CurrentOutcomeVerified && !req.SourceAncestryVerified
			}
			if !limits.ReadOnlyRepository || !req.RepositoryVerification.Unchanged() || !identityVerified || req.LiveInspectionCommit != liveInspection.TargetCommit || !task.PassingProjectCheckSummary(req.TestSummary) || !req.AgentReportRequired || !req.AgentReportConfirmed || req.LiveDeploymentConfirmed || req.CommitSHA != "" || req.PRURL != "" || req.PRNumber != 0 || (req.HasCodeChanges != nil && *req.HasCodeChanges) {
				status = task.AttemptStatusFailed
				att.ErrorMessage = "Live result inspection lacks exact revision evidence, fresh project checks, final report or unchanged scope"
			} else {
				receipt := task.LiveInspectionReceipt{Purpose: liveInspection.Purpose, SourceAttemptID: liveInspection.SourceAttemptID, SourceCommit: liveInspection.SourceCommit, TargetCommit: liveInspection.TargetCommit, Repository: liveInspection.Repository, ProjectChecksHash: task.VerificationSummaryHash(req.TestSummary)}
				raw, _ := json.Marshal(receipt)
				completionActivities = append(completionActivities, &task.TaskActivity{ID: "live-result:" + att.ID, TaskID: att.TaskID, AttemptID: &att.ID, ActivityType: task.ActivityLiveInspection, Author: req.RunnerID, Message: string(raw), CreatedAt: now})
				req.DoDValidation = &DoDValidationResult{Passed: false, Action: "review"}
			}
		}

		proof, proofErr := task.ValidateVerificationSource(ctx, s.taskStore, current, att.ID)
		if proofErr != nil {
			return nil, proofErr
		}
		if proof != nil {
			if (proof.FinalizeAttemptID != "" && (req.FinalizationManifestHash != proof.ArtifactManifestHash || req.RepositoryVerification == nil || req.RepositoryVerification.Baseline != proof.RepositoryBaseline)) || (proof.FinalizeAttemptID == "" && proof.RuntimeFingerprint != "" && req.VerificationRuntimeFingerprint != proof.RuntimeFingerprint) || (proof.RecoveryCause == task.VerificationPHPRecoveryCause && (req.PHPVerificationVersion != task.ManagedVerificationPHPVersion || req.PHPVerificationDelivery != task.ManagedPHPPathDelivery)) || req.VerifiedSourceCommit != proof.SourceCommit || !limits.ReadOnlyRepository || !req.RepositoryVerification.Unchanged() || req.LiveDeploymentConfirmed || req.CommitSHA != "" || req.PRURL != "" || req.PRNumber != 0 || (req.HasCodeChanges != nil && *req.HasCodeChanges) {
				status = task.AttemptStatusFailed
				att.ErrorMessage = "Verification-only source or publication scope was not verified by the runner"
			} else {
				completionActivities = append(completionActivities, &task.TaskActivity{ID: "verification-source:" + att.ID, TaskID: att.TaskID, AttemptID: &att.ID, ActivityType: "verification_source_verified", Author: req.RunnerID, Message: proof.SourceCommit, CreatedAt: now})
			}
		}
		if limits.ReadOnlyRepository {
			if !req.RepositoryVerification.Unchanged() || req.CommitSHA != "" || req.PRURL != "" || req.PRNumber != 0 || (req.HasCodeChanges != nil && *req.HasCodeChanges) {
				status = task.AttemptStatusFailed
				att.ErrorMessage = "Read-only repository scope was not verified by the runner; no completion accepted. Preserve saved work and report the scope mismatch without repairing unrelated tests."
			} else {
				readOnlyVerified = true
				completionActivities = append(completionActivities, &task.TaskActivity{ID: "repository-scope:" + att.ID, TaskID: att.TaskID, AttemptID: &att.ID, ActivityType: "repository_scope_verified", Author: req.RunnerID, NewStatus: "read_only", Message: "Runner verified unchanged repository state: " + req.RepositoryVerification.Baseline, CreatedAt: now})
			}
		}
	}
	if status != task.AttemptStatusSucceeded && req.RepositoryVerification != nil {
		if current, err := s.taskStore.GetTask(ctx, att.TaskID); err == nil && current != nil {
			if limits, err := task.AttemptPublicationPolicy(ctx, s.taskStore, current, att.ID); err == nil && limits.ReadOnlyRepository {
				raw, _ := json.Marshal(req.RepositoryVerification)
				completionActivities = append(completionActivities, &task.TaskActivity{ID: "repository-observation:" + att.ID, TaskID: att.TaskID, AttemptID: &att.ID, ActivityType: "repository_scope_observed", Author: req.RunnerID, NewStatus: status, Message: string(raw), CreatedAt: now})
			}
		}
	}
	if status == task.AttemptStatusSucceeded && managedBinding != nil {
		var handoffErr error
		managedHandoff, handoffErr = s.prepareManagedReleaseHandoff(ctx, managedBinding, currentTask, att, req, now)
		if handoffErr != nil {
			status = task.AttemptStatusFailed
			att.ErrorMessage = task.ManagedReleaseHandoffFailureMessage
		}
	}
	if status == task.AttemptStatusSucceeded {
		var releaseErr error
		nativeDelivery, releaseErr = s.prepareNativeReleaseCompletion(ctx, currentTask, att, req, now)
		if releaseErr != nil {
			status = task.AttemptStatusFailed
			att.ErrorMessage = "Native release process and production observation could not be verified; completion was not accepted"
		}
	}
	var publicationRequired *bool
	if status == task.AttemptStatusSucceeded && s.projectFinder != nil {
		if t, err := s.taskStore.GetTask(ctx, att.TaskID); err == nil && t != nil && t.ProjectID != "" {
			if p, err := s.projectFinder.TaskContext(ctx, t.ProjectID, t.Instructions); err == nil && p != nil {
				settings := project.SettingsFromMetadata(p.Metadata)
				isCodeLane := t.ExecutionCategory == "" || t.ExecutionCategory == task.ExecutionCategoryCode
				requiresDeploy := isCodeLane
				// A declared stage list is authoritative: publication happens only
				// when the approved task actually asked for it. Without a
				// declaration the previous inference still applies.
				declared := task.StagesDeclared(t.RequiredStages)
				if declared {
					requiresDeploy = task.RequiresPublish(t.RequiredStages)
				} else if req.RequiresDeploy != nil {
					requiresDeploy = *req.RequiresDeploy
				} else if (req.HasCodeChanges != nil && !*req.HasCodeChanges) || (req.DiffSummary == "" && req.CommitSHA == "") {
					if isInvestigationOrNonCode(t.Title, t.Instructions, t.Summary, t.CompleteNote) {
						requiresDeploy = false
					}
				}
				// A caller's exemption cannot override observed code changes, but a
				// declaration that omits publish is an owner decision, not a bypass.
				if !declared && isCodeLane && req.HasCodeChanges != nil && *req.HasCodeChanges {
					requiresDeploy = true
				}

				limits, policyErr := task.AttemptPublicationPolicy(ctx, s.taskStore, t, att.ID)
				if policyErr != nil {
					return nil, policyErr
				}
				// An explicit auto_deploy setting or a declared publish stage is the
				// owner asking for deployment, and is honoured even with no channel.
				// The silent default is dropped where it cannot be satisfied, which is
				// what stranded every code task on the repo-less Default project. The
				// claim uses the same helper, so the two cannot disagree.
				// "explicit" only relaxes the channel requirement; it must not
				// override auto_deploy being switched off.
				owsDeployment := project.AutoDeployApplies(
					p.Metadata,
					declared || settings.AutoDeploy != nil,
					limits.DenyDeploy,
					settings.IsAutoDeployEnabled() && requiresDeploy,
					p.RepoURL,
					p.LocalPath,
				)
				// Persist the same native decision used here so later review
				// cannot revive a historical commit's deployment requirement.
				if declared || req.HasCodeChanges != nil || req.RequiresDeploy != nil {
					publicationRequired = &owsDeployment
				}
				hasDeployScript := project.EffectiveDeployScript(p.Metadata, p.LocalPath) != ""
				if owsDeployment && !hasDeployScript && managedHandoff == nil && nativeDelivery == nil {
					activities, receiptErr := s.taskStore.ListActivities(ctx, att.TaskID)
					if receiptErr != nil {
						return nil, receiptErr
					}
					if !req.LiveDeploymentConfirmed || !task.VerifiedDeployment(activities, att, req.CommitSHA, now) {
						status = task.AttemptStatusFailed
						att.ErrorMessage = task.PublicationReceiptRequiredMessage
					}
				}
			} else {
				status = task.AttemptStatusFailed
				att.ErrorMessage = "Saved task project context could not be verified; completion was not accepted"
			}
		}
	}
	att.Status = status
	if att.ErrorMessage == "" {
		att.ErrorMessage = req.ErrorMessage
	}

	// Update task status:
	t, err := s.taskStore.GetTask(ctx, att.TaskID)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, task.ErrTaskNotFound
	}
	{
		oldStatus := t.Status
		expectedUpdatedAt := t.UpdatedAt
		if status == task.AttemptStatusSucceeded && intent != nil && intent.FinalizeAttemptID != "" {
			report := task.FinalizationReport{Summary: "Saved verification outputs checked against the unchanged source.", Verification: "The exact source commit and repository fingerprint match the prior verified baseline. Saved outputs are linked from the interrupted attempt for independent visual review. No AI execution, project commands, code changes, push or deployment occurred. Original implementation checks and the prior timeout retain their own provenance.", OriginAttemptID: intent.FinalizeAttemptID, ManifestHash: intent.ArtifactManifestHash}
			raw, _ := json.Marshal(report)
			completionActivities = append(completionActivities, &task.TaskActivity{ID: "finalization:" + att.ID, TaskID: t.ID, AttemptID: &att.ID, ActivityType: task.ActivityRunnerFinalization, Author: req.RunnerID, NewStatus: task.TaskStatusReview, Message: string(raw), CreatedAt: now})
			t.Summary = report.Summary
			t.CompleteNote = report.Verification
			req.DoDValidation = &DoDValidationResult{Passed: false, Action: "review"}
		}

		// 1. Emisi internal event task:attempt_succeeded / task:attempt_completed
		completedEvt := AttemptCompletedEvent{
			EventID:       fmt.Sprintf("evt_%d", time.Now().UnixNano()),
			EventType:     EventTaskAttemptCompleted,
			TaskID:        t.ID,
			AttemptID:     att.ID,
			AttemptNumber: att.AttemptNumber,
			RunnerID:      req.RunnerID,
			ExitCode:      req.ExitCode,
			BranchName:    req.BranchName,
			CommitSHA:     req.CommitSHA,
			ExecutionLane: t.ExecutionCategory,
			Status:        status,
			Summary:       t.Summary,
			CompleteNote:  t.CompleteNote,
			ErrorMessage:  att.ErrorMessage,
			SourceRoomID:  t.SourceRoomID,
			EmittedAt:     now,
			Metadata: map[string]any{
				"runner_id":    req.RunnerID,
				"exit_code":    req.ExitCode,
				"test_summary": req.TestSummary,
			},
		}
		if status == task.AttemptStatusSucceeded {
			completedEvt.EventType = EventTaskAttemptSucceeded
		} else {
			completedEvt.EventType = EventTaskAttemptFailed
		}
		if s.eventBus != nil {
			effects = append(effects, func() { s.eventBus.PublishCompleted(ctx, completedEvt) })
		} else {
			effects = append(effects, func() { EmitAttemptCompleted(ctx, completedEvt) })
		}

		// 2. Evaluasi DoD Otonom & Logika Auto-Mark Done / Auto-Requeue
		dodVal := req.DoDValidation
		if t.SourceRoomID != "" {
			// Inbox owns semantic acceptance and scoped continuation. A detached
			// worker may run an older evaluator: retain its assessment as data,
			// never let it inject unrelated requirements or create a new attempt.
			if dodVal != nil {
				raw, _ := json.Marshal(dodVal)
				completionActivities = append(completionActivities, &task.TaskActivity{
					ID: "worker-dod:" + att.ID, TaskID: t.ID, AttemptID: &att.ID,
					ActivityType: "worker_dod_assessment", Author: req.RunnerID,
					Message: string(raw), CreatedAt: now,
				})
			}
			dodVal = &DoDValidationResult{Action: "review"}
		}
		if dodVal == nil && status == task.AttemptStatusSucceeded && s.dodEvaluator != nil {
			workingDir := ""
			if s.projectFinder != nil && t.ProjectID != "" {
				if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
					workingDir = p.LocalPath
				}
			}
			valReq := DoDValidationRequest{
				RepositoryReadOnlyVerified: readOnlyVerified,
				CoordinatorOwnsPublication: acceptanceOwnership.CoordinatorOwnsPublication,
				Checklist:                  t.DoDChecklist, TaskID: t.ID,
				AttemptID:     att.ID,
				AttemptNumber: att.AttemptNumber,
				WorkingDir:    workingDir,
				TaskTitle:     t.Title,
				Instructions:  t.Instructions,
				Summary:       t.Summary,
				CompleteNote:  t.CompleteNote,
				ExecutionLane: t.ExecutionCategory,
			}
			dodVal, _ = s.dodEvaluator.EvaluateDoD(ctx, valReq)
		}

		if dodVal != nil && dodVal.Passed {
			if gaps := task.AcceptanceGapsFor(t, acceptanceOwnership); len(gaps) > 0 {
				dodVal = &DoDValidationResult{Passed: false, Action: "review", Gaps: gaps}
			}
		}
		autoRequeued := false
		if status == task.AttemptStatusSucceeded {
			if dodVal != nil && dodVal.Passed {
				// Lolos 100%: Otomatis ubah status task menjadi 'done' dan catat verifikasi
				t.Status = task.TaskStatusDone
				if dodVal.Details != "" && strings.TrimSpace(t.CompleteNote) == "" {
					t.CompleteNote = dodVal.Details
				}
				// Inbox owns final acceptance and the final result announcement.
				// A successful worker report is ready for review, not yet accepted.
				if t.SourceRoomID != "" {
					t.Status = task.TaskStatusReview
				}
				// Proactive messenger di Chat/Inbox: lapor tugas tuntas dalam bahasa bisnis ramah
				if s.chatNotifier != nil && t.SourceRoomID == "" {
					pName := ""
					if s.projectFinder != nil && t.ProjectID != "" {
						if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
							pName = p.Name
						}
					}
					for _, rID := range uniqueRooms(t.SourceRoomID, req.RoomID) {
						if pn, ok := s.chatNotifier.(ProjectAwareNotifier); ok && pName != "" {
							effects = append(effects, func() {
								_ = pn.SendTaskCompletedBusinessMessageWithContext(ctx, rID, t.ID, t.ProjectID, t.Title, t.Summary, pName)
							})
						} else {
							effects = append(effects, func() { _ = s.chatNotifier.SendTaskCompletedBusinessMessage(ctx, rID, t.ID, t.Title, t.Summary) })
						}
					}
				}
			} else if intent == nil && dodVal != nil && dodVal.Action == "auto_requeue" && dodVal.Fixable && req.AgentReportConfirmed && len(task.AcceptanceGapsFor(t, acceptanceOwnership)) == 0 && CanRequeue(att.AttemptNumber) {
				// Ada gap fixable & attempt < 3: Requeue otomatis dengan alokasi waktu adaptif
				t.Status = task.TaskStatusQueued
				autoRequeued = true
				nextAttNum := dodVal.NextAttemptNumber
				if nextAttNum <= 0 {
					nextAttNum = att.AttemptNumber + 1
				}
				nextTimeout := dodVal.NextTimeout
				if nextTimeout <= 0 {
					nextTimeout = CalculateAdaptiveTimeout(nextAttNum)
				}

				newAttempt := &task.TaskAttempt{
					ID:            fmt.Sprintf("att_%d", time.Now().UnixNano()),
					TaskID:        t.ID,
					AttemptNumber: nextAttNum,
					RunnerID:      req.RunnerID,
					AgentName:     att.AgentName,
					Status:        task.AttemptStatusQueued,
					CreatedAt:     now,
				}
				nextAttempt = newAttempt

				requeueMsg := fmt.Sprintf("Auto-Requeue: Celah DoD terdeteksi pada attempt #%d. Task otomatis dikembalikan ke antrean untuk perbaikan pada attempt #%d (alokasi timeout adaptif: %v).\n\nInstruksi Revisi:\n%s",
					att.AttemptNumber, nextAttNum, nextTimeout, dodVal.RequeueInstructions)
				requeueAct := &task.TaskActivity{
					ID:           "requeue:" + newAttempt.ID,
					TaskID:       t.ID,
					AttemptID:    &newAttempt.ID,
					ActivityType: task.ActivityTypeAttempt,
					Author:       "cuan_dod_evaluator",
					OldStatus:    oldStatus,
					NewStatus:    task.TaskStatusQueued,
					Message:      requeueMsg,
					CreatedAt:    now,
				}
				completionActivities = append(completionActivities, requeueAct)
			} else {
				t.Status = task.TaskStatusReview
				// Inbox owns acceptance and can supply pending evidence through
				// its separate verifier. A successful handoff awaits that review;
				// incomplete criteria alone do not mean execution is blocked.
				if t.SourceRoomID == "" && len(task.AcceptanceGapsFor(t, acceptanceOwnership)) > 0 {
					t.Status = task.TaskStatusBlocked
				}
				if s.chatNotifier != nil && t.SourceRoomID == "" {
					var gaps []string
					if dodVal != nil {
						gaps = dodVal.Gaps
					}
					pName := ""
					if s.projectFinder != nil && t.ProjectID != "" {
						if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
							pName = p.Name
						}
					}
					for _, rID := range uniqueRooms(t.SourceRoomID, req.RoomID) {
						if pn, ok := s.chatNotifier.(ProjectAwareNotifier); ok && pName != "" {
							effects = append(effects, func() {
								_ = pn.SendTaskReviewBusinessMessageWithContext(ctx, rID, t.ID, t.ProjectID, t.Title, t.Summary, pName, gaps, att.AttemptNumber)
							})
						} else {
							effects = append(effects, func() {
								_ = s.chatNotifier.SendTaskReviewBusinessMessage(ctx, rID, t.ID, t.Title, t.Summary, gaps, att.AttemptNumber)
							})
						}
					}
				}
			}
		} else if status == task.AttemptStatusInterrupted || IsInfraFault(status, att.ErrorMessage, req.ExitCode) {
			t.Status = task.TaskStatusBlocked
			if s.chatNotifier != nil && t.SourceRoomID == "" {
				errMsg := att.ErrorMessage
				if errMsg == "" {
					errMsg = "Koneksi runner terputus saat eksekusi (Needs Attention). Konteks dan pekerjaan tersimpan aman."
				}
				pName := ""
				if s.projectFinder != nil && t.ProjectID != "" {
					if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
						pName = p.Name
					}
				}
				for _, rID := range uniqueRooms(t.SourceRoomID, req.RoomID) {
					if pn, ok := s.chatNotifier.(ProjectAwareNotifier); ok && pName != "" {
						effects = append(effects, func() {
							_ = pn.SendTaskReviewBusinessMessageWithContext(ctx, rID, t.ID, t.ProjectID, t.Title, t.Summary, pName, []string{errMsg}, att.AttemptNumber)
						})
					} else {
						effects = append(effects, func() {
							_ = s.chatNotifier.SendTaskReviewBusinessMessage(ctx, rID, t.ID, t.Title, t.Summary, []string{errMsg}, att.AttemptNumber)
						})
					}
				}
			}
		} else if status == task.AttemptStatusFailed || status == task.AttemptStatusCanceled {
			if status == task.AttemptStatusFailed && strings.TrimSpace(req.RequeueFeedback) != "" && task.CanRequeue(att.AttemptNumber) && !att.CancelRequested && att.CanceledAt == nil {
				feedback := strings.TrimSpace(req.RequeueFeedback)
				newAttempt := &task.TaskAttempt{
					ID:            generateRandomID("att"),
					TaskID:        t.ID,
					RunnerID:      req.RunnerID,
					AgentName:     att.AgentName,
					Status:        task.AttemptStatusQueued,
					AttemptNumber: att.AttemptNumber + 1,
					CreatedAt:     now,
				}
				nextAttempt = newAttempt
				t.Status = task.TaskStatusQueued
				autoRequeued = true
				completionActivities = append(completionActivities, &task.TaskActivity{
					ID:           "requeue:" + newAttempt.ID,
					TaskID:       t.ID,
					AttemptID:    &newAttempt.ID,
					ActivityType: task.ActivityTypeRetried,
					Author:       "runner_reconcile",
					OldStatus:    oldStatus,
					NewStatus:    task.TaskStatusQueued,
					Message:      fmt.Sprintf("Attempt %s auto-requeued (attempt #%d) for worktree conflict resolution. Reason: %s", newAttempt.ID, newAttempt.AttemptNumber, feedback),
					CreatedAt:    now,
				})
			} else {
				t.Status = task.TaskStatusBlocked
				if s.chatNotifier != nil && t.SourceRoomID == "" {
					errMsg := att.ErrorMessage
					if errMsg == "" {
						errMsg = "Pekerjaan terhenti dan memerlukan peninjauan lebih lanjut."
					}
					pName := ""
					if s.projectFinder != nil && t.ProjectID != "" {
						if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
							pName = p.Name
						}
					}
					for _, rID := range uniqueRooms(t.SourceRoomID, req.RoomID) {
						if pn, ok := s.chatNotifier.(ProjectAwareNotifier); ok && pName != "" {
							effects = append(effects, func() {
								_ = pn.SendTaskReviewBusinessMessageWithContext(ctx, rID, t.ID, t.ProjectID, t.Title, t.Summary, pName, []string{errMsg}, att.AttemptNumber)
							})
						} else {
							effects = append(effects, func() {
								_ = s.chatNotifier.SendTaskReviewBusinessMessage(ctx, rID, t.ID, t.Title, t.Summary, []string{errMsg}, att.AttemptNumber)
							})
						}
					}
				}
			}
		}

		if status == task.AttemptStatusSucceeded && managedHandoff != nil {
			t.Status = task.TaskStatusReview
			completionActivities = append(completionActivities, managedHandoff)
		}
		if status == task.AttemptStatusSucceeded && nativeDelivery != nil {
			t.Status = task.TaskStatusReview
			completionActivities = append(completionActivities, nativeDelivery)
		}
		// Enforce state machine transition guardrails via pkg/taskfsm
		if srcState, errSrc := taskfsm.FromCuanTaskStatus(oldStatus); errSrc == nil {
			if dstState, errDst := taskfsm.FromCuanTaskStatus(t.Status); errDst == nil {
				if !taskfsm.CanTransition(srcState, dstState) && srcState != dstState {
					return nil, fmt.Errorf("completion task transition %s to %s is not allowed: %w", oldStatus, t.Status, task.ErrRequestConflict)
				}
			}
		}

		if req.BranchName != "" {
			t.BranchName = req.BranchName
		}
		if req.PRURL != "" {
			t.PRURL = req.PRURL
		}
		if req.PRNumber > 0 {
			t.PRNumber = req.PRNumber
		}
		if req.CommitSHA != "" {
			t.CommitSHA = req.CommitSHA
		}
		if req.DiffSummary != "" {
			t.DiffSummary = req.DiffSummary
		}
		if req.TestSummary != "" {
			t.TestSummary = req.TestSummary
		}

		t.UpdatedAt = now
		// Record activity
		msg := fmt.Sprintf("Attempt %s selesai dengan status '%s' (exit code: %d, peak RSS: %d bytes).", att.ID, status, req.ExitCode, req.PeakRSSBytes)
		if autoRequeued {
			msg = fmt.Sprintf("Attempt %s selesai: %s (auto-requeued untuk perbaikan celah DoD).", att.ID, status)
		} else if t.PRURL != "" {
			msg = fmt.Sprintf("Attempt %s selesai: %s. Branch: %s, PR: %s (commit: %s).", att.ID, status, t.BranchName, t.PRURL, t.CommitSHA)
		}

		act := &task.TaskActivity{
			ID:           "finish:" + att.ID,
			TaskID:       t.ID,
			AttemptID:    &att.ID,
			ActivityType: task.ActivityTypeAttempt,
			Author:       req.RunnerID,
			OldStatus:    oldStatus,
			NewStatus:    t.Status,
			Message:      msg,
			CreatedAt:    now,
		}
		completionActivities = append(completionActivities, act)
		if handoff := task.NewWorkflowHandoff(t, att, now); handoff != nil {
			completionActivities = append(completionActivities, handoff)
		}
		var changes *task.RunnerChangeRecord
		if req.DiffSummary != "" && req.CommitSHA != "" {
			changes = task.NewRunnerChangeRecord(req.CommitSHA, req.DiffSummary)
		}
		record := task.RunnerVerificationRecord{Summary: req.TestSummary, Changes: changes, PublicationRequired: publicationRequired}
		if req.PHPVerificationVersion == task.ManagedVerificationPHPVersion {
			record.PHPVerificationVersion = req.PHPVerificationVersion
			if req.PHPVerificationDelivery == task.ManagedPHPPathDelivery {
				record.PHPVerificationDelivery = req.PHPVerificationDelivery
			}
		}
		if req.ExecutionTiming.ValidFor(att.StartedAt, &now) {
			record.Timing = req.ExecutionTiming
		}
		if publicationRequired != nil {
			record.PublicationInstructionsHash = task.LaunchInstructionsHash(t.Instructions)
		}
		verification, _ := json.Marshal(record)
		completionActivities = append(completionActivities, &task.TaskActivity{
			ID: "verification:" + att.ID, TaskID: t.ID, AttemptID: &att.ID,
			ActivityType: task.ActivityTypeRunnerVerification, Author: req.RunnerID,
			Message: string(verification), CreatedAt: now,
		})
		completionStore, ok := s.taskStore.(task.CompletionStore)
		if !ok {
			return nil, fmt.Errorf("atomic execution completion unavailable")
		}
		if err := completionStore.CompleteExecution(ctx, att, t, nextAttempt, expectedUpdatedAt, req.RunnerID, true, completionActivities...); err != nil {
			return nil, err
		}
		for _, effect := range effects {
			effect()
		}

	}

	if assignments, ok := s.store.(interface {
		ReleaseAssignment(context.Context, string, string) error
	}); ok {
		_ = assignments.ReleaseAssignment(ctx, req.RunnerID, att.ID)
	}

	return att, nil
}

// FailRejectedCompletion cleanly settles an active running/queued attempt when
// runner completion is rejected due to a changed execution context (e.g. stale
// instructions hash on 409 Conflict) so the attempt does not remain stuck
// until lease expiry and any pending valid queued launch can start immediately.
func (s *RunnerService) FailRejectedCompletion(ctx context.Context, attemptID string, req CompleteAttemptRequest, reason string) (bool, error) {
	if s == nil || s.taskStore == nil {
		return false, nil
	}
	att, err := s.taskStore.GetAttempt(ctx, attemptID)
	if err != nil {
		return false, err
	}
	if att.RunnerID != req.RunnerID {
		return false, nil
	}
	if att.Status != task.AttemptStatusRunning && att.Status != task.AttemptStatusQueued {
		return false, nil
	}
	latest, err := s.taskStore.GetLatestAttempt(ctx, att.TaskID)
	if err != nil {
		return false, err
	}
	if latest == nil || latest.ID != att.ID {
		return false, nil
	}
	t, err := s.taskStore.GetTask(ctx, att.TaskID)
	if err != nil {
		return false, err
	}
	completionStore, ok := s.taskStore.(task.CompletionStore)
	if !ok {
		return false, fmt.Errorf("atomic execution completion unavailable")
	}

	now := time.Now().UTC()
	expectedUpdatedAt := t.UpdatedAt
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "Execution context changed before completion acceptance."
	}
	att.Status = task.AttemptStatusInterrupted
	att.FinishedAt = &now
	att.InterruptedAt = &now
	att.ExitCode = &req.ExitCode
	att.ErrorMessage = msg

	ls, hasLaunchStore := s.taskStore.(task.LaunchStore)
	hasValidQueuedLaunch := false
	if hasLaunchStore {
		if latestLaunch, lErr := ls.LatestLaunch(ctx, t.ID); lErr == nil && latestLaunch != nil && latestLaunch.State == "queued" && latestLaunch.InstructionsHash == task.LaunchInstructionsHash(t.Instructions) {
			hasValidQueuedLaunch = true
		}
	}
	if t.Status != task.TaskStatusDone && t.Status != "cancelled" && t.Status != "canceled" && t.Status != "failed" {
		if hasValidQueuedLaunch {
			t.Status = task.TaskStatusQueued
		} else {
			t.Status = task.TaskStatusBlocked
		}
		t.UpdatedAt = now
	}

	act := &task.TaskActivity{
		ID:           generateRandomID("act"),
		TaskID:       t.ID,
		AttemptID:    &att.ID,
		ActivityType: task.ActivityTypeInterrupted,
		Author:       "system",
		OldStatus:    task.AttemptStatusRunning,
		NewStatus:    task.AttemptStatusInterrupted,
		Message:      fmt.Sprintf("Attempt %s interrupted cleanly on stale completion rejection (%s); task moved to '%s'.", att.ID, msg, t.Status),
		CreatedAt:    now,
	}
	if err := completionStore.CompleteExecution(ctx, att, t, nil, expectedUpdatedAt, req.RunnerID, true, act); err != nil {
		return false, err
	}
	if hasLaunchStore {
		_ = ls.StopActiveLaunches(ctx, t.ID, "stopped")
	}
	if assignments, ok := s.store.(interface {
		ReleaseAssignment(context.Context, string, string) error
	}); ok {
		_ = assignments.ReleaseAssignment(ctx, req.RunnerID, att.ID)
	}
	return true, nil
}

func isInvestigationOrNonCode(texts ...string) bool {
	combined := strings.ToLower(strings.Join(texts, " "))
	for _, term := range []string{
		"investigasi", "investigation", "rca", "root cause",
		"analisis", "analysis", "klarifikasi", "audit", "pemadaman", "outage",
	} {
		if strings.Contains(combined, term) {
			return true
		}
	}
	return false
}

func uniqueRooms(rooms ...string) []string {
	seen := make(map[string]bool)
	var list []string
	for _, r := range rooms {
		trimmed := strings.TrimSpace(r)
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			list = append(list, trimmed)
		}
	}
	return list
}

// IsInfraFault returns true if the attempt status, error message, or exit code indicates
// an infrastructure or technical connection issue (runner disconnected, heartbeat lost,
// lease expired, runner killed/restarted) rather than a business task criteria failure.
func IsInfraFault(status, errorMessage string, exitCode int) bool {
	// A guardrail stop is a resource decision, not a lost lease. Its signal exit
	// must not be replayed automatically as a platform interruption.
	if strings.HasPrefix(errorMessage, AgentMemoryGuardrailPrefix) {
		return false
	}
	if status == task.AttemptStatusInterrupted {
		return true
	}
	if exitCode == 137 || exitCode == 143 {
		return true
	}
	// The progress watchdog stops an attempt that produced no new output and
	// explicitly preserves its work for the next attempt. That is the platform's
	// own resume signal, not a business failure, so it must classify as an
	// infrastructure interruption everywhere (budget, recovery, release sweeps).
	if exitCode == 124 && strings.TrimSpace(errorMessage) == task.ProgressStalledMessage {
		return true
	}
	lower := strings.ToLower(errorMessage)
	return strings.Contains(lower, "lease expired") ||
		strings.Contains(lower, "heartbeat lost") ||
		strings.Contains(lower, "runner killed") ||
		strings.Contains(lower, "runner restart") ||
		strings.Contains(lower, "runner context") ||
		strings.Contains(lower, "connection lost") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "runner disconnected") ||
		strings.Contains(lower, "interrupted")
}
