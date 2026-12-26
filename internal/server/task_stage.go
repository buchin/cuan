package server

import (
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// taskStage represents the single canonical next stage for a task inside the
// linear delivery pipeline: implement -> verify -> publish -> (inspect_live) -> done.
type taskStage string

const (
	taskStageDone        taskStage = "done"
	taskStagePublish     taskStage = "publish"
	taskStageInspectLive taskStage = "inspect_live"
	taskStageVerify      taskStage = "verify"
	taskStageWait        taskStage = "wait"
)

// taskStageInput is the pure snapshot evaluated by resolveTaskCompletionStage.
// Keeping stage decisions pure and side-effect-free makes the lifecycle easy to
// reason about and table-test without piling up overlapping recover* guards.
type taskStageInput struct {
	TaskStatus                  string
	LatestAttemptKind           string
	LatestAttemptStatus         string
	AllDoDCompleted             bool
	AcceptanceGapCount          int
	HasSourceApproval           bool
	HasHealthyDeploy            bool
	IsNativeReleaseInspection   bool
	InspectionReportingFailure  bool
	ExplicitVerificationRequest bool
}

// resolveTaskCompletionStage determines the single next lifecycle stage from
// verified facts. It enforces that clean verified releases go straight to done
// and that a succeeded post-release inspection with complete DoD never loops
// into another inspection unless the review explicitly requested missing
// verification evidence or a reporting failure occurred.
func resolveTaskCompletionStage(in taskStageInput) taskStage {
	switch strings.ToLower(strings.TrimSpace(in.TaskStatus)) {
	case task.TaskStatusDone, "cancelled", "canceled":
		return taskStageDone
	}

	cleanCriteria := in.AllDoDCompleted && in.AcceptanceGapCount == 0

	// Post-release native_release succeeded with source review + healthy deploy.
	if in.LatestAttemptKind == "native_release" && in.LatestAttemptStatus == task.AttemptStatusSucceeded {
		if in.HasSourceApproval && in.HasHealthyDeploy && cleanCriteria {
			return taskStageDone
		}
		return taskStageInspectLive
	}

	// Post-release inspection already succeeded: terminal unless a reporting
	// failure occurred, acceptance gaps remain, or the review explicitly asked
	// for missing verification evidence.
	if in.IsNativeReleaseInspection && in.LatestAttemptStatus == task.AttemptStatusSucceeded {
		if !in.InspectionReportingFailure && !in.ExplicitVerificationRequest && cleanCriteria {
			return taskStageDone
		}
		return taskStageInspectLive
	}

	// Source review already approved without an active/succeeded release yet.
	if in.HasSourceApproval && !in.HasHealthyDeploy {
		return taskStagePublish
	}

	return taskStageWait
}

func allDoDItemsCompleted(items []task.DoDItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if !item.Completed {
			return false
		}
	}
	return true
}
