package task

import (
	"context"
	"encoding/json"
	"reflect"
)

// validateNativeInspectionCapacityRecovery is the native-release counterpart
// of ValidateInspectionCapacityRecovery. A plain native inspection that died
// on a provider quota (exit 75) used to have no recovery at all: the
// current-outcome capacity validator refused its purpose, the verifier
// recovery validator refused the quota shape, and the task parked blocked
// forever (production Menu Media, 2026-12-12). The recovery is single-use:
// the saved parent intent must carry no earlier recovery allowance, the new
// intent must differ only in capacity parent and observed target, and the
// parent intent is fully revalidated. Containment of a moved target over
// the previous target is proven by the coordinator at plan time, mirroring
// reporting/verifier recovery.
func validateNativeInspectionCapacityRecovery(ctx context.Context, store Store, t *Task, proof *LiveInspectionIntent) error {
	if proof.Purpose != NativeReleaseInspection || proof.CapacityRecoveryAttemptID == "" || proof.CapacityRecoveryAttemptID == proof.SourceAttemptID || proof.ReportingRecoveryAttemptID != "" || proof.VerifierRecoveryAttemptID != "" || proof.PreviousAttemptID != "" || proof.PreviousCommit != "" || proof.RevalidationKind != "" || proof.ReviewRequestID != "" || len(proof.ReviewPaths) != 0 || proof.PreparedPublicationAttemptID != "" || proof.PreparationLaunchID != "" || !fullObjectID(proof.TargetCommit) {
		return ErrInvalidTaskInput
	}
	parent, err := store.GetAttempt(ctx, proof.CapacityRecoveryAttemptID)
	if err != nil {
		return err
	}
	if !QuotaStoppedVerification(parent) || parent.TaskID != t.ID || proof.ObservedAt.Before(*parent.FinishedAt) {
		return ErrInvalidTaskInput
	}
	previous, err := LiveInspectionForAttempt(ctx, store, t, parent.ID)
	if err != nil || previous == nil || previous.Purpose != NativeReleaseInspection || previous.CapacityRecoveryAttemptID != "" || previous.ReportingRecoveryAttemptID != "" || previous.VerifierRecoveryAttemptID != "" || previous.PreviousAttemptID != "" || previous.PreviousCommit != "" || previous.RevalidationKind != "" || previous.ReviewRequestID != "" || len(previous.ReviewPaths) != 0 {
		return ErrInvalidTaskInput
	}
	expected := *proof
	expected.CapacityRecoveryAttemptID = ""
	expected.TargetCommit, expected.ObservedAt = previous.TargetCommit, previous.ObservedAt
	if !reflect.DeepEqual(expected, *previous) {
		return ErrInvalidTaskInput
	}
	return ValidateLiveInspectionSource(ctx, store, t, previous)
}

// Capacity recovery creates one durable waiting launch for the exact approved
// inspection. Queueing is not evidence of available capacity or successful work;
// the native task pool is leased again before publishing a claimable attempt.
func ValidateInspectionCapacityRecovery(ctx context.Context, store Store, t *Task, proof *LiveInspectionIntent) error {
	if t == nil || proof == nil || proof.Purpose != CurrentOutcomeInspection || proof.CapacityRecoveryAttemptID == "" || !fullObjectID(proof.TargetCommit) {
		return ErrInvalidTaskInput
	}
	parent, err := store.GetAttempt(ctx, proof.CapacityRecoveryAttemptID)
	if err != nil {
		return err
	}
	if !QuotaStoppedVerification(parent) || parent.TaskID != t.ID || proof.ObservedAt.Before(*parent.FinishedAt) {
		return ErrInvalidTaskInput
	}
	previous, err := LiveInspectionForAttempt(ctx, store, t, parent.ID)
	if err != nil || previous == nil || previous.CapacityRecoveryAttemptID != "" {
		return ErrInvalidTaskInput
	}
	expected := *proof
	expected.CapacityRecoveryAttemptID = ""
	expected.ObservedAt, expected.TargetCommit = previous.ObservedAt, previous.TargetCommit
	left, _ := json.Marshal(expected)
	right, _ := json.Marshal(previous)
	if string(left) != string(right) {
		return ErrInvalidTaskInput
	}
	return nil
}
