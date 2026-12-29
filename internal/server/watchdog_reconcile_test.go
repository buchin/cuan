package server

import (
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestRecentlyRestoredToBlocked(t *testing.T) {
	now := time.Now().UTC()
	recent := now.Add(-2 * time.Minute)
	old := now.Add(-20 * time.Minute)
	olderAttempt := recent.Add(-5 * time.Minute)
	newerAttempt := recent.Add(time.Minute)

	cases := []struct {
		name   string
		detail *task.TaskDetailResponse
		want   bool
	}{
		{
			name:   "nil detail",
			detail: nil,
			want:   false,
		},
		{
			name: "review task never backed off",
			detail: &task.TaskDetailResponse{
				Task: task.Task{Status: task.TaskStatusReview},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: false,
		},
		{
			name: "recent review->blocked with no newer attempt backs off",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: olderAttempt, FinishedAt: &olderAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: true,
		},
		{
			name: "old review->blocked allows retry",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: olderAttempt, FinishedAt: &olderAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: old},
				},
			},
			want: false,
		},
		{
			name: "newer attempt after block allows immediate reconcile",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: newerAttempt, FinishedAt: &newerAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recentlyRestoredToBlocked(tc.detail, now); got != tc.want {
				t.Fatalf("recentlyRestoredToBlocked() = %v, want %v", got, tc.want)
			}
		})
	}
}
