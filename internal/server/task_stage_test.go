package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestResolveTaskCompletionStage(t *testing.T) {
	cases := []struct {
		name string
		in   taskStageInput
		want taskStage
	}{
		{
			name: "already done stays done",
			in:   taskStageInput{TaskStatus: task.TaskStatusDone},
			want: taskStageDone,
		},
		{
			name: "clean native_release with approval and healthy deploy goes straight to done",
			in: taskStageInput{
				TaskStatus:          task.TaskStatusReview,
				LatestAttemptKind:   "native_release",
				LatestAttemptStatus: task.AttemptStatusSucceeded,
				AllDoDCompleted:     true,
				AcceptanceGapCount:  0,
				HasSourceApproval:   true,
				HasHealthyDeploy:    true,
			},
			want: taskStageDone,
		},
		{
			name: "native_release with incomplete DoD falls through to inspect_live",
			in: taskStageInput{
				TaskStatus:          task.TaskStatusReview,
				LatestAttemptKind:   "native_release",
				LatestAttemptStatus: task.AttemptStatusSucceeded,
				AllDoDCompleted:     false,
				AcceptanceGapCount:  1,
				HasSourceApproval:   true,
				HasHealthyDeploy:    true,
			},
			want: taskStageInspectLive,
		},
		{
			name: "succeeded native_release inspection with complete DoD is terminal done (no Attempt #5 loop)",
			in: taskStageInput{
				TaskStatus:                task.TaskStatusReview,
				LatestAttemptKind:         "inspection",
				LatestAttemptStatus:       task.AttemptStatusSucceeded,
				IsNativeReleaseInspection: true,
				AllDoDCompleted:           true,
				AcceptanceGapCount:        0,
			},
			want: taskStageDone,
		},
		{
			name: "succeeded native_release inspection with explicit verification request still allows inspection",
			in: taskStageInput{
				TaskStatus:                  task.TaskStatusReview,
				LatestAttemptKind:           "inspection",
				LatestAttemptStatus:         task.AttemptStatusSucceeded,
				IsNativeReleaseInspection:   true,
				AllDoDCompleted:             true,
				AcceptanceGapCount:          0,
				ExplicitVerificationRequest: true,
			},
			want: taskStageInspectLive,
		},
		{
			name: "succeeded native_release inspection with reporting failure still allows recovery",
			in: taskStageInput{
				TaskStatus:                 task.TaskStatusReview,
				LatestAttemptKind:          "inspection",
				LatestAttemptStatus:        task.AttemptStatusSucceeded,
				IsNativeReleaseInspection:  true,
				InspectionReportingFailure: true,
				AllDoDCompleted:            true,
			},
			want: taskStageInspectLive,
		},
		{
			name: "source approval without deploy routes to publish",
			in: taskStageInput{
				TaskStatus:          task.TaskStatusReview,
				LatestAttemptKind:   "verification",
				LatestAttemptStatus: task.AttemptStatusSucceeded,
				HasSourceApproval:   true,
				HasHealthyDeploy:    false,
			},
			want: taskStagePublish,
		},
		{
			name: "default incomplete task waits",
			in: taskStageInput{
				TaskStatus:          task.TaskStatusDoing,
				LatestAttemptKind:   "execution",
				LatestAttemptStatus: task.AttemptStatusRunning,
			},
			want: taskStageWait,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTaskCompletionStage(tc.in)
			if got != tc.want {
				t.Fatalf("resolveTaskCompletionStage() = %q, want %q", got, tc.want)
			}
		})
	}
}
