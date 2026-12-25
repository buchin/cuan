package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A verifier can die before any model work while preparing its isolated
// snapshot because the exact source commit is absent from the disposable task
// workspace it snapshots from (for example a server-applied commit that only
// ever existed in the project repository). That is a platform preparation
// fault, not a business revision and not evidence about the source: the
// verifier produced nothing and its failure remains historical. Exactly one
// typed recovery re-runs the same intent once a healthy brain slot exists,
// under a durable coordinator receipt the claim validator rechecks.
func (s *Server) verificationSnapshotRecoveryProof(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, prior *task.VerificationIntent) *task.VerificationIntent {
	if prior == nil || prior.RecoveryAttemptID != "" || prior.FinalizeAttemptID != "" || s.runnerSvc == nil || s.taskSvc == nil || d == nil || d.LatestAttempt == nil || prior.OwnerID != q.OwnerID || prior.RoomID != q.RoomID || !task.SnapshotStoppedVerification(d.LatestAttempt) || d.LatestAttempt.FinishedAt == nil {
		return nil
	}
	// Do not blindly re-queue snapshot_unavailable when the source commit was
	// created across the local/external runner boundary (e.g. instabox vs
	// runner-01): the other runner's project cache does not hold that commit,
	// so retrying immediately fails identically in ~0.1s.
	if prior.SourceAttemptID != "" && d.LatestAttempt.RunnerID != "" {
		if source, err := s.taskSvc.Store().GetAttempt(ctx, prior.SourceAttemptID); err == nil && source != nil &&
			source.RunnerID != "" && source.RunnerID != d.LatestAttempt.RunnerID &&
			(s.isExternalCodeRunner(source.RunnerID) || s.isExternalCodeRunner(d.LatestAttempt.RunnerID)) {
			return nil
		}
	}
	recorded := false
	for _, a := range d.Activities {
		if a != nil && a.ID == "snapshot-recovery:"+d.LatestAttempt.ID && a.ActivityType == task.ActivityVerificationSnapshotRecovery {
			recorded = true
			break
		}
	}
	if !recorded {
		revision := ""
		if reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore); ok {
			if previous, err := reader.LaunchForAttempt(ctx, d.LatestAttempt.ID); err == nil && previous != nil {
				revision = previous.Revision
			}
		}
		_, brain, release, err := agent.LeaseHealthyBrainForTask(q.OwnerID, nil, s.taskRequiresVision(ctx, q.OwnerID, d, "", revision))
		if err != nil || brain == nil {
			return nil
		}
		release()
		checked := time.Now().UTC().Truncate(time.Microsecond)
		receipt, _ := json.Marshal(task.VerificationCapacity{OwnerID: q.OwnerID, AccountID: brain.ID, CheckedAt: checked})
		event := &task.TaskActivity{ID: "snapshot-recovery:" + d.LatestAttempt.ID, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityVerificationSnapshotRecovery, Author: "coordinator", NewStatus: "ready", Message: string(receipt), CreatedAt: checked}
		if err := s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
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
	proof.RecoveryCause = "snapshot_unavailable"
	if err := task.ValidateVerificationSnapshotRecovery(ctx, s.taskSvc.Store(), &d.Task, &proof, d.Activities); err != nil {
		return nil
	}
	return &proof
}
