package task

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const InspectionPublicationPreparationError = "verification snapshot could not be published; existing files were preserved"
const InspectionPredecessorPreparationError = "The saved inspection is no longer current. Existing results and work were preserved."
const InspectionScopePreparationError = "The live result inspection scope could not be validated."
const InspectionSnapshotPreparationError = "The inspection snapshot could not be prepared. Existing results and work were preserved."

// Launches written before ancestry became an admission check stored the runner's
// raw repository error as the stop reason. It names the same impossible
// source/target pair, so recovery may revalidate it instead of leaving the task
// with an unreadable, permanent stop. internal/git owns the message; a test in
// internal/server keeps this legacy copy identical to that sentinel.
const InspectionLegacySnapshotPreparationError = "verification target does not contain the task source commit"

// Only known failures before attempt reservation may use this single repair.
// Eligibility alone is not authorization: the original intent must parse now,
// source/owner/scope must still validate, and no attempt may exist for its request.
func IsInspectionPreparationFailure(parent *TaskLaunch) bool {
	return parent != nil && IsInspectionPreparationStop(parent.State, parent.SafeError)
}

// IsInspectionPreparationStop is the same contract for projections that only
// retain the persisted state and safe reason.
func IsInspectionPreparationStop(state, safeError string) bool {
	return state == "stopped" && (safeError == InspectionPublicationPreparationError || safeError == InspectionScopePreparationError || safeError == InspectionPredecessorPreparationError || safeError == InspectionSnapshotPreparationError || safeError == InspectionLegacySnapshotPreparationError)
}

// A failed preparation has no execution to retry. Preserve that durable intent
// and permit one separately identified preparation, never a chain of attempts.
func ValidateInspectionPreparationRecovery(ctx context.Context, store Store, t *Task, proof *LiveInspectionIntent) error {
	reader, ok := store.(LaunchStore)
	if !ok || t == nil || proof == nil || proof.PreparationLaunchID == "" || proof.PreviousAttemptID != "" || proof.ReviewRequestID != "" || len(proof.ReviewPaths) != 0 {
		return ErrInvalidTaskInput
	}
	parent, err := reader.GetLaunch(ctx, proof.PreparationLaunchID)
	if err != nil {
		return err
	}
	if !IsInspectionPreparationFailure(parent) || !parent.ExpiresAt.After(time.Now().UTC()) {
		return ErrInvalidTaskInput
	}
	old, err := LiveInspectionForLaunch(t, parent)
	if err != nil || old == nil || old.PreparationLaunchID != "" || old.PreviousAttemptID != "" || old.ReviewRequestID != "" || len(old.ReviewPaths) != 0 {
		return ErrInvalidTaskInput
	}
	expected := *proof
	if parent.SafeError == InspectionPredecessorPreparationError {
		// Repair only the legacy missing supplemental predecessor. The original
		// grant never reached a worker and retains its single preparation budget.
		if old.Purpose != CurrentOutcomeInspection || old.SourceVerifierAttemptID != "" || proof.SourceVerifierAttemptID == "" {
			return ErrInvalidTaskInput
		}
		if err := validateInspectionSourceVerifier(ctx, store, t, proof); err != nil {
			return err
		}
		expected.SourceVerifierAttemptID = ""
	}
	expected.PreparationLaunchID = ""
	expected.TargetCommit = old.TargetCommit
	expected.ObservedAt = old.ObservedAt
	expectedRaw, _ := json.Marshal(expected)
	oldRaw, _ := json.Marshal(old)
	if string(expectedRaw) != string(oldRaw) || proof.ObservedAt.Before(parent.UpdatedAt) {
		return ErrInvalidTaskInput
	}
	if _, err := store.GetAttempt(ctx, attemptRequestID(t.ID, parent.RequestID)); !errors.Is(err, ErrAttemptNotFound) {
		return ErrInvalidTaskInput
	}
	return nil
}
