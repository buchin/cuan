package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

// freshScopeAuditRuntime reads the audit capability a healthy runner currently
// offers. The failed verifier's own runner identity may be gone (a restart can
// rename cuan-runner to runner-01), so the recovery is authorized by the
// capability the platform will execute now, not by a stale identity.
func (s *Server) freshScopeAuditRuntime(ctx context.Context, after time.Time) *task.ScopeAuditRuntime {
	runners, err := s.runnerSvc.ListRunners(ctx)
	if err != nil {
		return nil
	}
	now := time.Now().UTC()
	for _, r := range runners {
		if r == nil || r.Status == runner.StatusOffline || r.LastHeartbeatAt.After(now.Add(5*time.Second)) || now.Sub(r.LastHeartbeatAt) > 2*time.Minute {
			continue
		}
		if audit := s.runnerSvc.ScopeAuditRuntime(ctx, r.ID); audit != nil && audit.CheckedAt.After(after) {
			return audit
		}
	}
	return nil
}

// A read-only audit can fail after its agent already finished because the
// platform could not prove its own snapshot was unchanged. The agent's report
// may be complete; the failure describes the audit capability, not the work.
//
// Re-running immediately under the same capability only repeats the defect, and
// refusing forever strands an otherwise complete result. This authorizes exactly
// one re-run per original verifier, and only after the runner advertises a
// different audit capability than the one that failed. The durable receipt makes
// the decision auditable at claim time; it is evidence, never acceptance.
func (s *Server) verificationScopeRecoveryProof(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, prior *task.VerificationIntent) *task.VerificationIntent {
	if prior == nil || prior.RecoveryAttemptID != "" || prior.FinalizeAttemptID != "" || s.runnerSvc == nil || s.taskSvc == nil || d == nil || d.LatestAttempt == nil || prior.OwnerID != q.OwnerID || prior.RoomID != q.RoomID || !task.ReadOnlyScopeStoppedVerification(d.LatestAttempt) || d.LatestAttempt.FinishedAt == nil {
		return nil
	}
	runtime := s.freshScopeAuditRuntime(ctx, *d.LatestAttempt.FinishedAt)
	if runtime == nil {
		return nil
	}
	fingerprint := task.ScopeAuditFingerprint(runtime.Policy)
	// The capability that failed must not be offered again. An attempt from
	// before the typed contract has no observed capability; the typed contract
	// is then the honest change, and this remains a single authorized re-run.
	if failed := task.ObservedScopeAuditFingerprint(d.Activities, d.LatestAttempt); failed != "" && failed == fingerprint {
		return nil
	}
	recorded := false
	for _, a := range d.Activities {
		if a == nil || a.TaskID != d.ID || a.AttemptID == nil || *a.AttemptID != d.LatestAttempt.ID || a.ActivityType != task.ActivityVerificationScopeRecovery {
			continue
		}
		var existing task.VerificationScopeRecovery
		if json.Unmarshal([]byte(a.Message), &existing) != nil || existing.Fingerprint != fingerprint {
			// A different capability was already authorized for this verifier.
			// Never overwrite that durable decision with a later one.
			return nil
		}
		recorded = true
	}
	// Microsecond precision survives the database round trip: the validator
	// compares the event timestamp against the receipt it carries.
	receipt := task.VerificationScopeRecovery{OwnerID: q.OwnerID, Fingerprint: fingerprint, CheckedAt: time.Now().UTC().Truncate(time.Microsecond)}
	if !recorded {
		raw, _ := json.Marshal(receipt)
		event := &task.TaskActivity{ID: "scope-recovery:" + d.LatestAttempt.ID, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityVerificationScopeRecovery, Author: "coordinator", NewStatus: "ready", Message: string(raw), CreatedAt: receipt.CheckedAt}
		if err := s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
			// Confirm durable evidence even after an uncertain write.
			current, readErr := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if readErr != nil {
				return nil
			}
			found := false
			for _, a := range current.Activities {
				if a.ID == event.ID && a.Author == event.Author && a.Message == event.Message {
					found = true
					break
				}
			}
			if !found {
				return nil
			}
			d.Activities = current.Activities
		} else {
			d.Activities = append(d.Activities, event)
		}
	}
	proof := *prior
	proof.RecoveryAttemptID = d.LatestAttempt.ID
	proof.RecoveryCause = "scope_audit"
	proof.ScopeAuditFingerprint = fingerprint
	if err := task.ValidateVerificationScopeRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, d.Activities); err != nil {
		return nil
	}
	return &proof
}
