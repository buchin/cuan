package server

import (
	"context"
	"log"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func (s *Server) recoverCapacityInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	proof, code := s.planCapacityInspection(ctx, d, origin)
	if proof == nil {
		if d != nil && task.QuotaStoppedVerification(d.LatestAttempt) && ctx.Value(inboxDeliveryDiagnosticKey{}) == true {
			log.Printf("inbox inspection checkpoint task=%s code=%s", d.ID, code)
		}
		return false
	}
	return s.startLiveResultInspection(ctx, d, origin, proof, proof.Purpose == task.CurrentOutcomeInspection)
}

// Shared read-only planning keeps execution and Owner diagnostics on the same gates.
func (s *Server) planCapacityInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) (*task.LiveInspectionIntent, string) {
	if d == nil || d.Status != task.TaskStatusBlocked || !task.QuotaStoppedVerification(d.LatestAttempt) || d.SourceRoomID != origin.RoomID || d.SourceMessageID != origin.MessageID || !s.sameRuntimeAgent(ctx, origin.AgentID, d.AssignedAgent) || !s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) || !s.taskContinuationAfterCancel(ctx, origin, d) {
		return nil, "capacity_authorization_unavailable"
	}
	previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || previous == nil || (previous.Purpose != task.CurrentOutcomeInspection && previous.Purpose != task.NativeReleaseInspection) || previous.CapacityRecoveryAttemptID != "" || previous.OwnerID != origin.OwnerID || previous.RoomID != origin.RoomID || previous.SourceRequestID != origin.RequestID || !s.liveInspectionReadScopeAllowed(ctx, d, previous.SourceAttemptID) {
		return nil, "capacity_parent_intent_invalid"
	}
	if previous.Purpose == task.NativeReleaseInspection && (previous.ReportingRecoveryAttemptID != "" || previous.VerifierRecoveryAttemptID != "" || previous.PreviousAttemptID != "" || previous.RevalidationKind != "") {
		return nil, "capacity_parent_intent_invalid"
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != previous.Repository {
		return nil, "capacity_running_release_unavailable"
	}
	if previous.Purpose == task.NativeReleaseInspection && observed.Commit != previous.TargetCommit {
		if s.projectSvc == nil {
			return nil, "capacity_running_release_unavailable"
		}
		contained, cErr := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, previous.TargetCommit, observed.Commit)
		if cErr != nil || !contained {
			return nil, "capacity_target_not_contained"
		}
	}
	if observed.Commit != previous.TargetCommit && previous.PreparedPublicationAttemptID != "" && !s.preparedSourceAlreadyPublished(ctx, d) {
		return nil, "capacity_prepared_publication_unverified"
	}
	proof := *previous
	proof.CapacityRecoveryAttemptID = d.LatestAttempt.ID
	proof.TargetCommit, proof.ObservedAt = observed.Commit, observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil {
		return nil, "capacity_source_binding_invalid"
	}
	return &proof, "capacity_ready"
}

// Resume the preparation of an already authorized inspection, not a new model
// grant. Cancellation and all current source checks apply.
func (s *Server) recoverUnstartedLiveInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest, sourceID string) bool {
	if d.Launch == nil || !task.IsInspectionPreparationStop(d.Launch.State, d.Launch.SafeError) {
		return false
	}
	parent, err := s.taskSvc.LatestLaunch(ctx, d.ID)
	if err != nil || !task.IsInspectionPreparationFailure(parent) {
		return false
	}
	old, err := task.LiveInspectionForLaunch(&d.Task, parent)
	if err != nil || old == nil || old.SourceAttemptID != sourceID || old.SourceCommit != d.CommitSHA || old.OwnerID != origin.OwnerID || old.RoomID != origin.RoomID || old.SourceRequestID != origin.RequestID || old.PreparationLaunchID != "" {
		return false
	}
	limits, err := s.taskSvc.AttemptPublicationPolicy(ctx, d.ID, sourceID)
	if err != nil || limits.ReadOnlyRepository {
		return false
	}
	if !s.liveInspectionReadScopeAllowed(ctx, d, sourceID) {
		return false
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != old.Repository {
		return false
	}
	proof := *old
	proof.PreparationLaunchID, proof.TargetCommit, proof.ObservedAt = parent.ID, observed.Commit, observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil {
		return false
	}
	_, authorized, err := s.authorizeSavedTaskLaunch(ctx, task.TaskLaunch{OwnerID: origin.OwnerID, RoomID: origin.RoomID, SourceRequestID: origin.RequestID, CreatedAt: time.Now().UTC()}, d)
	if err != nil || !authorized || !s.taskContinuationAfterCancel(ctx, origin, d) {
		return false
	}
	return s.startLiveResultInspection(ctx, d, origin, &proof, proof.Purpose == task.CurrentOutcomeInspection)
}

func (s *Server) liveInspectionReadScopeAllowed(ctx context.Context, d *task.TaskDetailResponse, sourceID string) bool {
	checkScope := project.TaskScopeInstructions(d.Instructions)
	if s.taskSvc != nil {
		if launches, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
			launch, err := launches.LaunchForAttempt(ctx, sourceID)
			if err != nil {
				return false
			}
			if launch != nil {
				checkScope += "\n" + launch.Revision
			}
		}
	}
	continuation, err := s.ownerContinuationLaunch(ctx, d)
	if err != nil {
		return false
	}
	if continuation != nil {
		checkScope += "\n" + continuation.Revision
	}
	return !liveInspectionCheckProhibition.MatchString(checkScope)
}

func (s *Server) recoverInspectionVerifier(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	if d == nil || d.LatestAttempt == nil || (d.LatestAttempt.Status != task.AttemptStatusFailed && d.LatestAttempt.Status != task.AttemptStatusInterrupted) {
		return false
	}
	previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	// Both inspection purposes share this bounded exact-result recovery: each
	// validator admits only its own proven shapes (infrastructure failure,
	// platform interruption, stale succeeded/claim). Refusing the native
	// purpose here left interrupted native-release inspections with no driver
	// at all, although the watchdog routes them here by design.
	if err != nil || previous == nil || (previous.Purpose != "" && previous.Purpose != task.CurrentOutcomeInspection && previous.Purpose != task.NativeReleaseInspection) || previous.VerifierRecoveryAttemptID != "" || previous.OwnerID != origin.OwnerID || previous.RoomID != origin.RoomID || previous.SourceRequestID != origin.RequestID {
		return false
	}
	proof := *previous
	proof.VerifierRecoveryAttemptID = d.LatestAttempt.ID
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != proof.Repository {
		return false
	}
	if observed.Commit != proof.TargetCommit {
		if !task.InspectionInfrastructureFailure(d.LatestAttempt, d.Activities) && !task.PlatformInterruptedAttempt(d.LatestAttempt) {
			return false
		}
		if proof.PreparedPublicationAttemptID != "" && !s.preparedSourceAlreadyPublished(ctx, d) {
			return false
		}
		proof.TargetCommit = observed.Commit
	}
	proof.ObservedAt = observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil || !s.liveInspectionReadScopeAllowed(ctx, d, proof.SourceAttemptID) || !s.taskContinuationAfterCancel(ctx, origin, d) {
		return false
	}
	return s.startLiveResultInspection(ctx, d, origin, &proof, proof.Purpose != task.NativeReleaseInspection)
}
