package task

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const ActivityVerificationCapacityRecovery = "verification_capacity_recovery"
const ActivityVerificationPreparationRecovery = "verification_setup_recovery"
const ActivityVerificationInterruptionRecovery = "verification_interruption_recovery"
const ActivityVerificationTransportRecovery = "verification_transport_recovery"
const ActivityVerificationReportingRecovery = "verification_reporting_recovery"
const ActivityVerificationSnapshotRecovery = "verification_snapshot_recovery"
const ActivityVerificationPHPRecovery = "verification_php_runtime_recovery"
const VerificationPHPRecoveryCause = "php_runtime"
const ManagedVerificationPHPVersion = "8.4"
const ManagedPHPPathDelivery = "profile-path-v2"
const PHPPreparationPolicy = "locked-php-owner-cache-v1"

type DependencyPreparationRuntime struct {
	Policy    string    `json:"policy"`
	CheckedAt time.Time `json:"checked_at"`
}

func (r *DependencyPreparationRuntime) Fresh(now time.Time) bool {
	return r != nil && r.Policy == PHPPreparationPolicy && !r.CheckedAt.Before(now.Add(-2*time.Minute)) && !r.CheckedAt.After(now.Add(5*time.Second))
}

// Recognize only the legacy two-minute cold-download boundary with no native
// checks or model result. New preparation errors include an explicit diagnosis;
// the same policy cannot manufacture another retry after its own failure.
func PHPPreparationStoppedVerification(a *TaskAttempt, events []*TaskActivity) bool {
	return a != nil && a.StartedAt != nil && a.FinishedAt != nil && a.FinishedAt.Sub(*a.StartedAt) >= 2*time.Minute && a.FinishedAt.Sub(*a.StartedAt) <= 140*time.Second && strings.HasPrefix(a.ErrorMessage, InspectionDependencyFailurePrefix+": PHP locked dependency preparation: ") && strings.Contains(a.ErrorMessage, "- Downloading ") && InspectionInfrastructureFailure(a, events)
}

// Admission evidence from the coordinator's actual account-slot lease. It is
// not provider execution/quota success, source integrity, or task acceptance.
type VerificationCapacity struct {
	PreparationPolicy string    `json:"preparation_policy,omitempty"`
	OwnerID           string    `json:"owner_id"`
	AccountID         string    `json:"account_id"`
	CheckedAt         time.Time `json:"checked_at"`
}

func QuotaStoppedVerification(a *TaskAttempt) bool {
	return a != nil && a.Status == AttemptStatusFailed && !a.CancelRequested && a.CanceledAt == nil && a.FinishedAt != nil && a.ExitCode != nil && *a.ExitCode == 75 && strings.HasPrefix(a.ErrorMessage, "The AI provider reported a usage limit. The run was stopped;")
}

// TransportStoppedVerification reports whether an attempt failed solely due to
// a transient provider transport or DNS error before producing a model answer.
func TransportStoppedVerification(a *TaskAttempt) bool {
	if a == nil || a.Status != AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.ExitCode == nil || *a.ExitCode != 1 {
		return false
	}
	msg := strings.ToLower(a.ErrorMessage)
	if !strings.Contains(msg, "stream failed:") {
		return false
	}
	for _, pattern := range []string{
		"dial tcp:",
		"no such host",
		"connection refused",
		"connection reset by peer",
		"unexpected eof",
		"tls handshake timeout",
		"context deadline exceeded",
	} {
		if strings.Contains(msg, pattern) {
			return true
		}
	}
	return false
}

// ValidateVerificationCapacityRecovery shares the one-per-source identity with
// runtime repair. It cannot chain, change source/scope or accept its failed parent.
func ValidateVerificationCapacityRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "capacity")
}

func ValidateVerificationPreparationRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "php_preparation")
}

func ValidateVerificationPHPRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, VerificationPHPRecoveryCause)
}

func VerificationNeedsManagedPHP(t *Task, attempt *TaskAttempt, activities []*TaskActivity) bool {
	if t == nil || attempt == nil || attempt.Status != AttemptStatusSucceeded || attempt.CancelRequested || attempt.CanceledAt != nil || attempt.FinishedAt == nil {
		return false
	}
	evidence := AttemptVerificationEvidence(&TaskDetailResponse{Task: *t, LatestAttempt: attempt, Activities: activities})
	return evidence.Author != "" && evidence.Author == attempt.RunnerID && evidence.PHPVerificationDelivery != ManagedPHPPathDelivery
}

func ValidateVerificationInterruptionRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "interrupted")
}

func ValidateVerificationTransportRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "provider_transport")
}

func ValidateVerificationReportingRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "reporting_timeout")
}

func ValidateVerificationSnapshotRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity) error {
	return validateVerificationAdmissionRecovery(ctx, store, t, proof, activities, "snapshot_unavailable")
}

// VerificationSnapshotUnavailableMessage is the exact runner-persisted error
// for git.ErrVerificationCommitUnavailable. The runner records err.Error() on
// the attempt, so this text is the durable identity of a verifier that died
// while preparing its isolated snapshot because the exact source commit was
// not present in the task workspace it snapshots from.
const VerificationSnapshotUnavailableMessage = "verification source or target commit is unavailable in the project cache"
const VerificationSourceTransferUnavailableMessage = "verification source bundle could not be transferred"
const legacyVerificationSourceUnavailableMessage = "verification source repository is unavailable"

// SnapshotStoppedVerification reports whether a verifier failed solely because
// its exact source commit was unavailable in the snapshot source repository,
// before any model execution. That is a platform preparation fault, not a
// business revision: the verifier produced nothing, so one typed recovery
// under the same source and scope is honest once a newer platform release can
// fetch the commit from the project repository.
func SnapshotStoppedVerification(a *TaskAttempt) bool {
	if a == nil || a.Status != AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.ExitCode == nil || *a.ExitCode != 1 {
		return false
	}
	return a.ErrorMessage == legacyVerificationSourceUnavailableMessage ||
		strings.HasPrefix(a.ErrorMessage, VerificationSnapshotUnavailableMessage) ||
		strings.HasPrefix(a.ErrorMessage, VerificationSourceTransferUnavailableMessage)
}

func validateVerificationAdmissionRecovery(ctx context.Context, store Store, t *Task, proof *VerificationIntent, activities []*TaskActivity, cause string) error {
	if t == nil || proof == nil || proof.RecoveryCause != cause || proof.RecoveryAttemptID == "" || proof.RuntimeFingerprint != "" || proof.FinalizeAttemptID != "" {
		return ErrInvalidTaskInput
	}
	parent, err := store.GetAttempt(ctx, proof.RecoveryAttemptID)
	if err != nil {
		return err
	}
	eligible := QuotaStoppedVerification(parent)
	eventType, eventID := ActivityVerificationCapacityRecovery, "capacity-recovery:"
	switch cause {
	case VerificationPHPRecoveryCause:
		eligible = VerificationNeedsManagedPHP(t, parent, activities)
		eventType, eventID = ActivityVerificationPHPRecovery, "php-runtime-recovery:"
	case "php_preparation":
		eligible = PHPPreparationStoppedVerification(parent, activities)
		eventType, eventID = ActivityVerificationPreparationRecovery, "preparation-recovery:"
	case "interrupted":
		eligible = parent != nil && parent.Status == AttemptStatusInterrupted
		eventType, eventID = ActivityVerificationInterruptionRecovery, "interruption-recovery:"
	case "provider_transport":
		eligible = TransportStoppedVerification(parent)
		eventType, eventID = ActivityVerificationTransportRecovery, "transport-recovery:"
	case "reporting_timeout":
		eligible = InspectionReportingFailure(parent, activities)
		eventType, eventID = ActivityVerificationReportingRecovery, "reporting-recovery:"
	case "snapshot_unavailable":
		eligible = SnapshotStoppedVerification(parent)
		eventType, eventID = ActivityVerificationSnapshotRecovery, "snapshot-recovery:"
	}
	if !eligible || parent.TaskID != t.ID {
		return ErrInvalidTaskInput
	}
	original, err := VerificationIntentForAttempt(ctx, store, t, parent.ID)
	if err != nil || original == nil || original.FinalizeAttemptID != "" {
		return ErrInvalidTaskInput
	}
	origScope := *original
	if (cause == "interrupted" || cause == VerificationPHPRecoveryCause) && origScope.RecoveryCause == cause {
		origScope.RecoveryAttemptID, origScope.RecoveryCause = "", ""
	} else if origScope.RecoveryAttemptID != "" || origScope.RecoveryCause != "" {
		return ErrInvalidTaskInput
	}
	expected := *proof
	expected.RecoveryAttemptID, expected.RecoveryCause = "", ""
	// The original review remains the authority for the missing evidence.
	left, _ := json.Marshal(expected)
	right, _ := json.Marshal(origScope)
	if string(left) != string(right) {
		return ErrInvalidTaskInput
	}
	for _, event := range activities {
		if event == nil || event.ID != eventID+parent.ID || event.TaskID != t.ID || event.AttemptID == nil || *event.AttemptID != parent.ID || event.ActivityType != eventType || event.Author != "coordinator" || event.NewStatus != "ready" {
			continue
		}
		var receipt VerificationCapacity
		if json.Unmarshal([]byte(event.Message), &receipt) != nil || receipt.OwnerID != proof.OwnerID {
			continue
		}
		validAccountID := (strings.HasPrefix(receipt.AccountID, "acct_") || strings.HasPrefix(receipt.AccountID, "byok_")) && len(receipt.AccountID) > 5
		if !validAccountID || receipt.CheckedAt.Before(*parent.FinishedAt) || receipt.CheckedAt.After(time.Now().UTC().Add(5*time.Second)) || event.CreatedAt.After(time.Now().UTC().Add(5*time.Second)) || event.CreatedAt.Before(receipt.CheckedAt) || event.CreatedAt.Sub(receipt.CheckedAt) > time.Minute {
			continue
		}
		if (cause == VerificationPHPRecoveryCause && receipt.PreparationPolicy != ManagedVerificationPHPVersion) ||
			(cause == "php_preparation" && receipt.PreparationPolicy != PHPPreparationPolicy) || ((cause == "capacity" || cause == "snapshot_unavailable") && receipt.PreparationPolicy != "") {
			continue
		}
		return nil
	}
	return ErrInvalidTaskInput
}

// ReadOnlyScopeStoppedVerification reports whether an attempt failed solely
// because the read-only audit could not prove its own workspace was unchanged.
//
// That is a runner/workspace fault, not a business revision: the agent's answer
// may have been perfectly good. Counting it against the revision budget is what
// permanently locked two production audits after three attempts, when a later
// release had already fixed the underlying cause.
//
// Both typed failures come from the same read-only workspace contract:
//   - the audit finished and then its scope check found the snapshot changed;
//   - the private snapshot could not be prepared, so no agent ever ran.
//
// The second one used to be omitted, so every retry of a broken snapshot still
// spent the owner's correction budget and production audits locked at seven
// attempts (msg_c848687d) without a single business revision.
func ReadOnlyScopeStoppedVerification(a *TaskAttempt) bool {
	if a == nil || a.Status != AttemptStatusFailed {
		return false
	}
	if a.CancelRequested || a.CanceledAt != nil {
		return false
	}
	return strings.HasPrefix(a.ErrorMessage, "Read-only scope verification failed:") ||
		strings.HasPrefix(a.ErrorMessage, "read-only audit snapshot could not be prepared:")
}

// ReadOnlyVerificationAttemptCompleted reports whether an attempt actually ran
// and produced its result, failing afterwards only because the platform could
// not prove its read-only workspace was unchanged.
//
// The agent's answer may be perfectly good; the failure describes the local
// checkout, not the delivered work. For a non-publishing task whose report and
// DoD are complete this is an approvable result. Snapshot-preparation failures
// are deliberately excluded: no agent ran, so there is no result to approve.
func ReadOnlyVerificationAttemptCompleted(a *TaskAttempt) bool {
	return a != nil && a.Status == AttemptStatusFailed && !a.CancelRequested && a.CanceledAt == nil &&
		a.ExitCode != nil && *a.ExitCode == 0 &&
		strings.HasPrefix(a.ErrorMessage, "Read-only scope verification failed:")
}

// ReadOnlyObservationAttempt reports whether an attempt only observed an
// isolated snapshot (typed verification or live inspection) instead of
// producing approved work.
//
// A verification belongs to the revision it checks. Counting it as its own
// business revision made every correction cycle cost two budget units
// (implementation + verification), so the third authorized correction was
// unreachable and tasks were blocked after ~1.5 real revisions.
func ReadOnlyObservationAttempt(a *TaskAttempt) bool {
	if a == nil {
		return false
	}
	return a.Kind == "verification" || a.Kind == "inspection"
}
