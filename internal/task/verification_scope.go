package task

import (
	"context"
	"encoding/json"
	"time"
)

const ActivityVerificationScopeRecovery = "verification_scope_recovery"

// ScopeAuditPolicy names the read-only audit contract that computes and compares
// the repository fingerprint. It is runner-owned evidence: an audit can only be
// retried once the capability that failed it is not the capability now offered,
// which is what makes a platform fix reachable without retrying a known bug.
const ScopeAuditPolicy = "readonly-scope-v2"

// ScopeAuditRuntime is the capability a runner actually executes for read-only
// repository audits, reported through its authenticated heartbeat like browser
// and dependency readiness. It is readiness evidence, never approval.
type ScopeAuditRuntime struct {
	Policy    string    `json:"policy"`
	CheckedAt time.Time `json:"checked_at"`
}

func (r *ScopeAuditRuntime) Fresh(now time.Time) bool {
	return r != nil && r.Policy != "" && len(r.Policy) <= 64 &&
		!r.CheckedAt.Before(now.Add(-2*time.Minute)) && !r.CheckedAt.After(now.Add(5*time.Second))
}

// ScopeAuditFingerprint is the capability identity carried by a recovery intent.
// It is hashed so an intent can bind a capability without embedding runner text.
func ScopeAuditFingerprint(policy string) string {
	return VerificationSummaryHash("scope-audit:" + policy)
}

// VerificationScopeRecovery is the coordinator's durable authorization for one
// re-run of a failed read-only audit: it observed a different audit capability
// after the failed verifier finished. It is not acceptance or a new budget.
type VerificationScopeRecovery struct {
	OwnerID     string    `json:"owner_id"`
	Fingerprint string    `json:"fingerprint"`
	CheckedAt   time.Time `json:"checked_at"`
}

// ObservedScopeAuditFingerprint returns the capability a failed attempt recorded
// for the audit it ran. An attempt from before the typed policy (or one that
// failed before producing an observation) has no fingerprint: its capability is
// unknown, so the first typed recovery is the only honest way to change it once.
func ObservedScopeAuditFingerprint(activities []*TaskActivity, attempt *TaskAttempt) string {
	if attempt == nil {
		return ""
	}
	for _, event := range activities {
		if event == nil || event.TaskID != attempt.TaskID || event.AttemptID == nil || *event.AttemptID != attempt.ID || event.Author != attempt.RunnerID || event.ActivityType != "repository_scope_observed" {
			continue
		}
		var observation struct {
			Policy string `json:"policy"`
		}
		if json.Unmarshal([]byte(event.Message), &observation) == nil && observation.Policy != "" {
			return ScopeAuditFingerprint(observation.Policy)
		}
	}
	return ""
}

// ValidateVerificationScopeRecovery rechecks the durable authorization at claim:
// the parent verifier failed only on its own read-only scope, the coordinator
// recorded the new capability after that failure, and the capability is not the
// one that already failed. A repeat failure under the same capability stops here.
func ValidateVerificationScopeRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	if proof == nil || proof.RecoveryCause != "scope_audit" || proof.RecoveryAttemptID == "" || !validVerificationHash(proof.ScopeAuditFingerprint) {
		return ErrInvalidTaskInput
	}
	parent, err := store.GetAttempt(ctx, proof.RecoveryAttemptID)
	if err != nil {
		return err
	}
	if parent == nil || parent.TaskID != t.ID || parent.CancelRequested || parent.CanceledAt != nil || !ReadOnlyScopeStoppedVerification(parent) {
		return ErrInvalidTaskInput
	}
	now := time.Now().UTC()
	for _, event := range activities {
		if event == nil || event.TaskID != t.ID || event.AttemptID == nil || *event.AttemptID != parent.ID || event.ActivityType != ActivityVerificationScopeRecovery || event.Author != "coordinator" || event.NewStatus != "ready" {
			continue
		}
		var receipt VerificationScopeRecovery
		if json.Unmarshal([]byte(event.Message), &receipt) != nil || receipt.OwnerID != proof.OwnerID || receipt.Fingerprint != proof.ScopeAuditFingerprint {
			continue
		}
		if parent.FinishedAt == nil || receipt.CheckedAt.Before(*parent.FinishedAt) || receipt.CheckedAt.After(now.Add(5*time.Second)) || event.CreatedAt.After(now.Add(5*time.Second)) || event.CreatedAt.Before(receipt.CheckedAt) || event.CreatedAt.Sub(receipt.CheckedAt) > time.Minute {
			continue
		}
		// The authorized capability must differ from the one that failed the
		// parent. Without a recorded capability the attempt predates the typed
		// contract, which is exactly the case a newer audit capability fixes.
		if failed := ObservedScopeAuditFingerprint(activities, parent); failed != "" && failed == proof.ScopeAuditFingerprint {
			return ErrInvalidTaskInput
		}
		return nil
	}
	return ErrInvalidTaskInput
}
