package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestPrerequisiteFailureClassBlocksWatchdogRetry(t *testing.T) {
	cases := []struct {
		name  string
		msg   string
		block bool
	}{
		{
			name:  "empty workspace",
			msg:   "Registered PHPUnit checks cannot run because the project workspace is empty (no repository files present); reconnect or re-clone the project repository before running this task.",
			block: true,
		},
		{
			name:  "missing phpunit target",
			msg:   "Registered PHPUnit target tests/Unit/EmailAddressHeuristicValidatorTest.php is missing from this project; fix the project's declared checks before running this task.",
			block: true,
		},
		{
			name:  "ordinary verification failure remains retryable",
			msg:   "Project verification failed",
			block: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := !task.RetryWorthy(tc.msg) && task.ClassifyAttemptFailure(tc.msg) == task.FailurePrerequisite
			if got != tc.block {
				t.Fatalf("got block=%v, want %v for %q", got, tc.block, tc.msg)
			}
		})
	}
}
