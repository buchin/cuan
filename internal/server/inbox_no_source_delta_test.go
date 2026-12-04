package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// The independent code review exists to check a source change. When the runner's
// saved native comparison already established that the result carries no code
// change, demanding a source verification can never be satisfied — no verifier
// can produce evidence about a delta that does not exist — so the task stays
// blocked forever. Production: a Daily Ship Log drafting task whose pinned commit
// had no delta remained blocked for days while the runner sat idle.
func TestTaskHasNoSourceDelta(t *testing.T) {
	for _, tc := range []struct {
		name string
		diff string
		want bool
	}{
		{
			name: "runner recorded no code change",
			diff: "Native comparison found no code changes relative to the execution baseline; existing clean source retained for independent verification.",
			want: true,
		},
		{
			name: "real source delta must stay reviewable",
			diff: "internal/server/inbox_lifecycle.go | 10 +++--\n 1 file changed, 7 insertions(+), 3 deletions(-)",
			want: false,
		},
		{
			name: "no comparison recorded must stay reviewable",
			diff: "",
			want: false,
		},
		{
			name: "unrelated prose never matches",
			diff: "Diff summary unavailable for this attempt.",
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := taskHasNoSourceDelta(&task.TaskDetailResponse{Task: task.Task{DiffSummary: tc.diff}})
			if got != tc.want {
				t.Fatalf("taskHasNoSourceDelta=%v want %v (diff=%q)", got, tc.want, tc.diff)
			}
		})
	}
	if taskHasNoSourceDelta(nil) {
		t.Fatal("a nil detail must never waive the code review")
	}
}
