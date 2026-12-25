package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const VerificationIntentMarker = "Cuan verification-only intent v1: "

// readOnlyIntentScope is the exact system envelope prefix typed launches carry
// before their intent marker. It must stay byte-identical with the server's
// readOnlyLaunchScope construction.
const readOnlyIntentScope = "Scope: read-only repository. Do not push. Do not deploy.\n"

// AnchoredIntentOffset returns the offset of marker when it heads a launch
// revision: at the very start, or immediately after the read-only scope
// banner every typed construction puts before it. A marker quoted later in
// execution prose (basis continuations, recovery context, agent reports) is
// content, not intent: recognizing it there made an ordinary execution launch
// permanently unparseable, so every recovery path that consulted the intent
// parsers refused the task forever (production: a progress-stalled execution
// whose basis-wrapped revision quoted the marker text).
func AnchoredIntentOffset(revision, marker string) int {
	if strings.HasPrefix(revision, marker) {
		return 0
	}
	if strings.HasPrefix(revision, readOnlyIntentScope+marker) {
		return len(readOnlyIntentScope)
	}
	return -1
}

// HasAnchoredIntent reports whether marker heads the revision.
func HasAnchoredIntent(revision, marker string) bool {
	return AnchoredIntentOffset(revision, marker) >= 0
}

// anchoredIntentPhrase reports whether a (possibly malformed) intent phrase
// heads the revision at a position where a genuine intent would stand.
func anchoredIntentPhrase(revision, phrase string) bool {
	return strings.HasPrefix(revision, phrase) || strings.HasPrefix(revision, readOnlyIntentScope+phrase)
}

// VerificationIntent permits one immutable-source evidence run, not another
// implementation cycle or publication permission. It lives in its exact launch.
type VerificationIntent struct {
	IsolatedWorkspace      bool   `json:"isolated_workspace,omitempty"`
	FinalizeAttemptID      string `json:"finalize_attempt_id,omitempty"`
	ArtifactManifestHash   string `json:"artifact_manifest_hash,omitempty"`
	RepositoryBaseline     string `json:"repository_baseline,omitempty"`
	RecoveryAttemptID      string `json:"recovery_attempt_id,omitempty"`
	RecoveryCause          string `json:"recovery_cause,omitempty"`
	ScopeAuditFingerprint  string `json:"scope_audit_fingerprint,omitempty"`
	RuntimeFingerprint     string `json:"runtime_fingerprint,omitempty"`
	SourceAttemptID        string `json:"source_attempt_id"`
	SourceCommit           string `json:"source_commit"`
	InstructionsHash       string `json:"instructions_hash"`
	OwnerID                string `json:"owner_id"`
	RoomID                 string `json:"room_id"`
	SourceRequestID        string `json:"source_request_id"`
	AssessmentRequestID    string `json:"assessment_request_id"`
	SourceVerificationHash string `json:"source_verification_hash"`
}

func VerificationRequestID(taskID, commit string, sourceAttempt ...string) string {
	if len(sourceAttempt) > 0 && sourceAttempt[0] != "" {
		return verificationRequestID("verification-only:v2:"+sourceAttempt[0]+":", taskID, commit)
	}
	return verificationRequestID("verification-only:v1:", taskID, commit)
}
func VerificationRecoveryRequestID(taskID, commit string, recoveryAttempt ...string) string {
	if len(recoveryAttempt) > 0 && recoveryAttempt[0] != "" {
		return verificationRequestID("verification-runtime-recovery:v2:"+recoveryAttempt[0]+":", taskID, commit)
	}
	return verificationRequestID("verification-runtime-recovery:v1:", taskID, commit)
}
func VerificationFinalizeRequestID(taskID, commit string) string {
	return verificationRequestID("verification-finalize:v1:", taskID, commit)
}
func verificationRequestID(prefix, taskID, commit string) string {
	hash := sha256.Sum256([]byte(prefix + taskID + ":" + commit))
	hash[6] = (hash[6] & 0x0f) | 0x50
	hash[8] = (hash[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", hash[:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16])
}
func fullObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
func VerificationIntentForLaunch(t *Task, j *TaskLaunch) (*VerificationIntent, error) {
	if j == nil {
		return nil, nil
	}
	at := AnchoredIntentOffset(j.Revision, VerificationIntentMarker)
	if at < 0 {
		if anchoredIntentPhrase(j.Revision, "Cuan verification-only intent") {
			return nil, ErrInvalidTaskInput
		}
		return nil, nil
	}
	if strings.Count(j.Revision, VerificationIntentMarker) != 1 {
		return nil, ErrInvalidTaskInput
	}
	line := strings.SplitN(j.Revision[at+len(VerificationIntentMarker):], "\n", 2)[0]
	var proof VerificationIntent
	if json.Unmarshal([]byte(line), &proof) != nil || t == nil || !fullObjectID(proof.SourceCommit) || t.SourceRoomID != proof.RoomID || proof.OwnerID == "" || proof.RoomID == "" || proof.SourceRequestID == "" || proof.SourceAttemptID == "" || proof.AssessmentRequestID == "" || len(proof.SourceVerificationHash) != 64 || proof.InstructionsHash != LaunchInstructionsHash(t.Instructions) || j.InstructionsHash != proof.InstructionsHash || j.TaskID != t.ID || j.ProjectID != t.ProjectID || j.SourceRequestID != proof.SourceRequestID || j.OwnerID != proof.OwnerID || j.RoomID != proof.RoomID {
		return nil, ErrInvalidTaskInput
	}
	expected := VerificationRequestID(t.ID, proof.SourceCommit)
	bound := VerificationRequestID(t.ID, proof.SourceCommit, proof.SourceAttemptID)
	if proof.RecoveryAttemptID != "" || proof.RuntimeFingerprint != "" || proof.ScopeAuditFingerprint != "" || proof.RecoveryCause != "" {
		if proof.RecoveryAttemptID == "" || proof.RecoveryAttemptID == proof.SourceAttemptID {
			return nil, ErrInvalidTaskInput
		}
		switch proof.RecoveryCause {
		case "capacity", VerificationPHPRecoveryCause, "php_preparation", "interrupted", "provider_transport", "reporting_timeout", "snapshot_unavailable":
			if proof.RuntimeFingerprint != "" || proof.ScopeAuditFingerprint != "" || proof.FinalizeAttemptID != "" {
				return nil, ErrInvalidTaskInput
			}
		case "scope_audit":
			if proof.RuntimeFingerprint != "" || proof.FinalizeAttemptID != "" || !validVerificationHash(proof.ScopeAuditFingerprint) {
				return nil, ErrInvalidTaskInput
			}
		default:
			// Legacy browser-runtime recovery: no cause, bound to a runtime
			// fingerprint, and never a scope audit capability.
			if proof.RecoveryCause != "" || proof.ScopeAuditFingerprint != "" || len(proof.RuntimeFingerprint) != 64 {
				return nil, ErrInvalidTaskInput
			}
			if _, err := hex.DecodeString(proof.RuntimeFingerprint); err != nil {
				return nil, ErrInvalidTaskInput
			}
		}
		expected = VerificationRecoveryRequestID(t.ID, proof.SourceCommit)
		bound = VerificationRecoveryRequestID(t.ID, proof.SourceCommit, proof.RecoveryAttemptID)
	}
	if proof.FinalizeAttemptID != "" || proof.ArtifactManifestHash != "" || proof.RepositoryBaseline != "" {
		if proof.FinalizeAttemptID == "" || proof.FinalizeAttemptID == proof.SourceAttemptID || proof.FinalizeAttemptID == proof.RecoveryAttemptID || proof.RecoveryAttemptID == "" || !validVerificationHash(proof.ArtifactManifestHash) || !validVerificationHash(proof.RepositoryBaseline) {
			return nil, ErrInvalidTaskInput
		}
		expected = VerificationFinalizeRequestID(t.ID, proof.SourceCommit)
		bound = expected
	}
	if j.RequestID != expected && j.RequestID != bound {
		return nil, ErrInvalidTaskInput
	}
	if _, err := hex.DecodeString(proof.SourceVerificationHash); err != nil {
		return nil, ErrInvalidTaskInput
	}
	return &proof, nil
}
func VerificationIntentForAttempt(ctx context.Context, store Store, t *Task, attemptID string) (*VerificationIntent, error) {
	reader, ok := store.(AttemptLaunchStore)
	if !ok {
		return nil, nil
	}
	j, err := reader.LaunchForAttempt(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	return VerificationIntentForLaunch(t, j)
}

// ProjectChecksPassed recognizes fixed-command runner output, never generic
// successful/unsupported checks. This also reads legacy records before typed
// project-check outcomes were available.
func ProjectChecksPassed(d *TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != AttemptStatusSucceeded || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil {
		return false
	}
	evidence := AttemptVerificationEvidence(d)
	if evidence.AttemptID != d.LatestAttempt.ID {
		return false
	}
	return evidence.Author != "" && evidence.Author == d.LatestAttempt.RunnerID && PassingProjectCheckSummary(evidence.Current)
}

// These are the exact summaries the runner writes when its native verification
// stage finished and detected no project-local verifier. The attempt only
// succeeds when the stage is accepted, so the text is authoritative evidence
// that no native check exists for this source, never that checks passed.
const (
	NoSupportedProjectVerifierSummary = "No supported project verifier was available; agent report evidence retained."
	NoProjectVerifierSummary          = "No project verifier was available; agent report evidence retained."
)

// ProjectVerificationUnavailable recognizes runner-authored evidence that the
// native stage settled because no supported project verifier was detected. It
// is admission evidence for the independent read-only verifier, not acceptance
// and not a passed check.
func ProjectVerificationUnavailable(d *TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != AttemptStatusSucceeded || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil {
		return false
	}
	evidence := AttemptVerificationEvidence(d)
	if evidence.AttemptID != d.LatestAttempt.ID {
		return false
	}
	if evidence.Author == "" || evidence.Author != d.LatestAttempt.RunnerID {
		return false
	}
	return evidence.Current == NoSupportedProjectVerifierSummary || evidence.Current == NoProjectVerifierSummary
}

// DocumentationSourceVerificationSettled binds the runner’s Markdown check
// to the source commit. The independent verifier still checks task behavior.
func DocumentationSourceVerificationSettled(d *TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != AttemptStatusSucceeded ||
		d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil {
		return false
	}
	evidence := AttemptVerificationEvidence(d)
	if evidence.Author == "" || evidence.Author != d.LatestAttempt.RunnerID || !IsDocumentationVerificationSummary(evidence.Current) {
		return false
	}
	changes := AttemptChangeEvidence(d)
	return changes.RunnerChangeRecord != nil && changes.ResultCommit != "" && !changes.Truncated
}

// ProjectChecksSettled reports an accepted terminal state for the native
// verification stage. A native Markdown check or an authoritative absence of
// a project verifier still requires independent verification.
func ProjectChecksSettled(d *TaskDetailResponse) bool {
	return ProjectChecksPassed(d) || ProjectVerificationUnavailable(d) || DocumentationSourceVerificationSettled(d)
}

// VerificationSourceChecksPassed admits a clean, natively tested source whose
// only failed completion gate was publication, after a saved verification review.
// This never changes the failed attempt or establishes deployment/acceptance.
func VerificationSourceChecksPassed(d *TaskDetailResponse) bool {
	return ProjectChecksPassed(d) || (d != nil && IsPublicationReconciliationOutcome(&d.Task, d.LatestAttempt, d.Activities))
}

// VerificationSourceSettled extends the exact-source admission to a source
// whose native stage authoritatively found no supported verifier. Demanding a
// project-check summary that can never exist for such a stack would strand the
// independent verifier forever; this admits that verifier, never accepts work.
func VerificationSourceSettled(d *TaskDetailResponse) bool {
	return ProjectChecksSettled(d) || (d != nil && IsPublicationReconciliationOutcome(&d.Task, d.LatestAttempt, d.Activities))
}

func PassingProjectCheckSummary(summary string) bool {
	first := strings.SplitN(summary, "\n", 2)[0]
	if !strings.HasPrefix(first, "Project verification: ") || !strings.HasSuffix(first, " (exit 0)") {
		return false
	}
	if strings.HasPrefix(first, "Project verification incomplete:") {
		return false
	}
	return true
}
func VerificationSummaryHash(summary string) string {
	sum := sha256.Sum256([]byte(summary))
	return hex.EncodeToString(sum[:])
}

func shortVerificationSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// ValidateVerificationSource rechecks persisted runner evidence at claim and
// completion. A launch marker alone never establishes that its source passed.
func ValidateVerificationSource(ctx context.Context, store Store, t *Task, attemptID string) (*VerificationIntent, error) {
	proof, err := VerificationIntentForAttempt(ctx, store, t, attemptID)
	if err != nil || proof == nil {
		return proof, err
	}
	if t.CommitSHA != proof.SourceCommit {
		return nil, fmt.Errorf("verification source commit changed (task=%s expected=%s): %w", shortVerificationSHA(t.CommitSHA), shortVerificationSHA(proof.SourceCommit), ErrInvalidTaskInput)
	}
	if proof.SourceAttemptID == attemptID {
		return nil, fmt.Errorf("verification attempt matches source attempt: %w", ErrInvalidTaskInput)
	}
	source, err := store.GetAttempt(ctx, proof.SourceAttemptID)
	if err != nil {
		return nil, err
	}
	if source == nil || source.TaskID != t.ID {
		return nil, fmt.Errorf("verification source attempt missing or wrong task: %w", ErrInvalidTaskInput)
	}
	activities, err := store.ListActivities(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	d := &TaskDetailResponse{Task: *t, LatestAttempt: source, Activities: activities}
	if !VerificationSourceSettled(d) {
		return nil, fmt.Errorf("verification source attempt is not settled: %w", ErrInvalidTaskInput)
	}
	if VerificationSummaryHash(AttemptVerificationEvidence(d).Current) != proof.SourceVerificationHash {
		return nil, fmt.Errorf("verification source evidence hash changed: %w", ErrInvalidTaskInput)
	}
	if proof.RecoveryAttemptID != "" {
		if err := validateVerificationRuntimeRecovery(ctx, store, t, proof, activities); err != nil {
			return nil, err
		}
	}
	if proof.FinalizeAttemptID != "" {
		if err := validateVerificationFinalization(ctx, store, t, proof, activities); err != nil {
			return nil, err
		}
	}
	return proof, nil
}
