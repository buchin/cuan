package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// Quota and legacy cold-setup failures share the original verifier recovery
// allowance with browser runtime repair. Reconcile effects and inspect the original source;
// never rerun implementation or assert that the failed provider did no work.
func (s *Server) recoverSourceVerifier(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	if d == nil || (d.Status != task.TaskStatusBlocked && d.Status != task.TaskStatusReview) || d.SourceRoomID != origin.RoomID || d.SourceMessageID != origin.MessageID || !s.sameRuntimeAgent(ctx, origin.AgentID, d.AssignedAgent) || !s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) || !s.taskContinuationAfterCancel(ctx, origin, d) || s.runnerSvc == nil {
		return false
	}
	cause, eventType, eventPrefix := "capacity", task.ActivityVerificationCapacityRecovery, "capacity-recovery:"
	policy := ""
	if !task.QuotaStoppedVerification(d.LatestAttempt) {
		if s.managedPHPRecoveryRequested(ctx, d) {
			cause, eventType, eventPrefix, policy = task.VerificationPHPRecoveryCause, task.ActivityVerificationPHPRecovery, "php-runtime-recovery:", task.ManagedVerificationPHPVersion
		} else if task.PHPPreparationStoppedVerification(d.LatestAttempt, d.Activities) {
			runtime := s.runnerSvc.DependencyPreparationRuntime(ctx, d.LatestAttempt.RunnerID)
			if runtime == nil || runtime.CheckedAt.Before(*d.LatestAttempt.FinishedAt) {
				return false
			}
			cause, eventType, eventPrefix, policy = "php_preparation", task.ActivityVerificationPreparationRecovery, "preparation-recovery:", runtime.Policy
		} else if d.LatestAttempt != nil && d.LatestAttempt.Status == task.AttemptStatusInterrupted {
			cause, eventType, eventPrefix = "interrupted", task.ActivityVerificationInterruptionRecovery, "interruption-recovery:"
		} else if task.TransportStoppedVerification(d.LatestAttempt) {
			cause, eventType, eventPrefix = "provider_transport", task.ActivityVerificationTransportRecovery, "transport-recovery:"
		} else if task.ReadOnlyScopeStoppedVerification(d.LatestAttempt) {
			// The read-only workspace audit is platform code in the runner: either
			// it could not prepare its private snapshot or it could not prove the
			// snapshot stayed unchanged. The agent's answer may already be complete,
			// so this is never a business revision. Both failures belong to the one
			// read-only-scope contract named by task.ScopeAuditPolicy.
			cause, eventType, eventPrefix = "scope_audit", task.ActivityVerificationScopeRecovery, "scope-recovery:"
		} else if task.SnapshotStoppedVerification(d.LatestAttempt) {
			// The verifier died while preparing its isolated snapshot
			// because the exact source commit was absent from the task
			// workspace. No model work happened, so this is the same
			// one-shot typed recovery as the other preparation faults.
			cause, eventType, eventPrefix = "snapshot_unavailable", task.ActivityVerificationSnapshotRecovery, "snapshot-recovery:"
		} else if task.InspectionReportingFailure(d.LatestAttempt, d.Activities) {
			cause, eventType, eventPrefix = "reporting_timeout", task.ActivityVerificationReportingRecovery, "reporting-recovery:"
		} else {
			return false
		}
	}
	prior, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || prior == nil || (prior.RecoveryAttemptID != "" && !((cause == "interrupted" || cause == task.VerificationPHPRecoveryCause) && prior.RecoveryCause == cause)) || prior.FinalizeAttemptID != "" || prior.OwnerID != origin.OwnerID || prior.RoomID != origin.RoomID || prior.SourceRequestID != origin.RequestID {
		log.Printf("[recoverSourceVerifier] skip task=%s attempt=%s cause=%s: validateSource err=%v priorNil=%v", d.ID, d.LatestAttempt.ID, cause, err, prior == nil)
		return false
	}
	if cause == "php_preparation" {
		worker, err := s.runnerSvc.GetRunner(ctx, d.LatestAttempt.RunnerID)
		if err != nil || worker == nil || worker.Status == "offline" || worker.LastHeartbeatAt.After(time.Now().Add(5*time.Second)) || time.Since(worker.LastHeartbeatAt) > 2*time.Minute {
			log.Printf("[recoverSourceVerifier] skip task=%s attempt=%s cause=%s: runner=%s offline/stale err=%v", d.ID, d.LatestAttempt.ID, cause, d.LatestAttempt.RunnerID, err)
			return false
		}
	} else {
		// For capacity/interrupted recovery, any healthy online runner can execute the verification intent
		// even if the original runner_id changed across restarts (e.g. cuan-runner -> runner-01).
		runners, rErr := s.runnerSvc.ListRunners(ctx)
		hasOnline := false
		if rErr == nil {
			for _, w := range runners {
				if w != nil && w.Status != "offline" && !w.LastHeartbeatAt.After(time.Now().Add(5*time.Second)) && time.Since(w.LastHeartbeatAt) <= 2*time.Minute {
					hasOnline = true
					break
				}
			}
		}
		if !hasOnline {
			log.Printf("[recoverSourceVerifier] skip task=%s attempt=%s cause=%s: no online runner available", d.ID, d.LatestAttempt.ID, cause)
			return false
		}
	}
	requestID := task.VerificationRecoveryRequestID(d.ID, prior.SourceCommit)
	if saved, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID)); err == nil && saved != nil {
		if saved.State == "queued" || saved.State == "claimed" || saved.State == "started" {
			proof, err := task.VerificationIntentForLaunch(&d.Task, saved)
			return err == nil && proof != nil && proof.RecoveryCause == cause && proof.RecoveryAttemptID == d.LatestAttempt.ID
		}
		if (cause == "interrupted" || (cause == task.VerificationPHPRecoveryCause && prior.RecoveryCause == cause)) &&
			(saved.State == "stopped" || saved.State == "cancelled") {
			requestID = task.VerificationRecoveryRequestID(d.ID, prior.SourceCommit, d.LatestAttempt.ID)
			if saved2, err2 := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID)); err2 == nil && saved2 != nil {
				proof2, pErr2 := task.VerificationIntentForLaunch(&d.Task, saved2)
				return pErr2 == nil && proof2 != nil && proof2.RecoveryCause == cause && proof2.RecoveryAttemptID == d.LatestAttempt.ID && (saved2.State == "queued" || saved2.State == "claimed" || saved2.State == "started")
			} else if err2 != nil && !errors.Is(err2, task.ErrTaskNotFound) {
				return false
			}
		} else {
			return false
		}
	} else if err != nil && !errors.Is(err, task.ErrTaskNotFound) {
		return false
	}
	reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore)
	if !ok {
		return false
	}
	previous, err := reader.LaunchForAttempt(ctx, d.LatestAttempt.ID)
	if err != nil || previous == nil {
		return false
	}
	// Readiness is observed by native code holding a real task-class slot.
	// The runner still leases capacity again when executing this saved intent.
	proof := *prior
	proof.RecoveryAttemptID = d.LatestAttempt.ID
	proof.RecoveryCause = cause
	if cause == "scope_audit" {
		// The scope authorization already recorded and validated its own durable
		// receipt; it needs no account slot because the audit fault is local to
		// the runner build, not provider capacity.
		authorized := s.verificationScopeRecoveryProof(ctx, origin, d, prior)
		if authorized == nil {
			return false
		}
		proof = *authorized
	} else {
		_, brain, release, err := agent.LeaseHealthyBrainForTask(origin.OwnerID, nil, s.taskRequiresVision(ctx, origin.OwnerID, d, "", previous.Revision))
		if err != nil {
			return false
		}
		release()
		checked := time.Now().UTC().Truncate(time.Microsecond)
		receipt, _ := json.Marshal(task.VerificationCapacity{OwnerID: origin.OwnerID, AccountID: brain.ID, CheckedAt: checked, PreparationPolicy: policy})
		event := &task.TaskActivity{ID: eventPrefix + d.LatestAttempt.ID, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: eventType, Author: "coordinator", NewStatus: "ready", Message: string(receipt), CreatedAt: checked}
		_ = s.taskSvc.Store().CreateActivity(ctx, event)
		// Confirm durable evidence even after an uncertain write or duplicate ID.
		events, readErr := s.taskSvc.Store().ListActivities(ctx, d.ID)
		if readErr != nil {
			return false
		}
		validationErr := task.ValidateVerificationCapacityRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		switch cause {
		case task.VerificationPHPRecoveryCause:
			validationErr = task.ValidateVerificationPHPRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		case "php_preparation":
			validationErr = task.ValidateVerificationPreparationRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		case "interrupted":
			validationErr = task.ValidateVerificationInterruptionRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		case "provider_transport":
			validationErr = task.ValidateVerificationTransportRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		case "reporting_timeout":
			validationErr = task.ValidateVerificationReportingRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		case "snapshot_unavailable":
			validationErr = task.ValidateVerificationSnapshotRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, events)
		}
		if validationErr != nil {
			return false
		}
	}
	raw, _ := json.Marshal(proof)
	// The intent JSON must head the previous revision (optionally after the
	// read-only scope banner); a marker quoted in prose is not a verifier
	// launch to rebuild.
	at := task.AnchoredIntentOffset(previous.Revision, task.VerificationIntentMarker)
	if at < 0 {
		return false
	}
	start := at + len(task.VerificationIntentMarker)
	end := strings.IndexByte(previous.Revision[start:], '\n')
	if end < 0 {
		end = len(previous.Revision) - start
	}
	reason := "Capacity recovery: the previous verifier stopped on a provider limit; its effects remain uncertain and its failure remains historical."
	switch cause {
	case task.VerificationPHPRecoveryCause:
		reason = "The project now provides its requested PHP 8.4 runtime. Use it to verify the remaining behavior in this isolated workspace."
	case "php_preparation":
		reason = "Preparation recovery: the previous verifier exhausted its cold Composer setup deadline before model execution. The runner now retains owner-scoped locked archives, isolates vendor/auth and reserves verification time. The failed attempt remains historical."
	case "interrupted":
		reason = "Interruption recovery: the previous verifier was interrupted during a server restart or lease expiration; its effects remain uncertain and its interrupted attempt remains historical."
	case "provider_transport":
		reason = "Transport recovery: the previous verifier hit a transient provider transport failure; its effects remain uncertain and its failure remains historical."
	case "reporting_timeout":
		reason = "Reporting recovery: the previous verifier observed repository scope without changes and timed out before emitting its structured inspection report; its incomplete attempt remains historical."
	case "scope_audit":
		reason = "Scope-audit recovery: the previous verifier's read-only workspace audit failed in the runner, not in the reviewed work; it may have produced a complete report that the platform could not prove was unchanged. The audit capability now offered differs from the one that failed. Inspect the retained report and previous output before repeating checks; the failed attempt remains historical."
	case "snapshot_unavailable":
		reason = "Snapshot recovery: the previous verifier stopped before any model execution because its exact source commit was unavailable in the snapshot source repository. No verifier work happened; the failed attempt remains historical. Verify only the original exact source and missing evidence."
	}
	revision := previous.Revision[:start] + string(raw) + previous.Revision[start+end:] + "\n" + reason + " Inspect retained files and previous output before repeating checks. Verify only the original exact source and missing evidence. Do not change implementation, publish, perform external writes, waive original criteria or assume the failed provider performed no actions. For required visual evidence use actual application screenshots, never HTML audit mockups."
	s.startAuthorizedLaunch(ctx, origin, d, requestID, prior.SourceRequestID, revision)
	saved, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID))
	return err == nil && saved != nil && (saved.State == "queued" || saved.State == "claimed" || saved.State == "started")
}

func (s *Server) managedPHPRecoveryRequested(ctx context.Context, d *task.TaskDetailResponse) bool {
	if s.projectSvc == nil || d.ProjectID == "" || !task.VerificationNeedsManagedPHP(&d.Task, d.LatestAttempt, d.Activities) {
		return false
	}
	saved, ok := reviewAssessment(d, "")
	if !ok || saved.Decision != "revise" || saved.RemainingWork != "verification" || saved.RequestedOutcome == "needs_input" ||
		saved.ManagerAction == "wait" || saved.ManagerAction == "needs_owner" {
		return false
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	return err == nil && p != nil &&
		project.ParseEnvironment(project.SettingsFromMetadata(p.Metadata).Environment)[project.VerificationPHPVersionSetting] == task.ManagedVerificationPHPVersion
}
