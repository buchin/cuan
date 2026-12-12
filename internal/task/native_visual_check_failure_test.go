package task

import (
	"testing"
	"time"
)

// A native inspection that dies in the runner-owned registered visual
// checks before any model starts has no final report and no check credit.
// It is recoverable exactly once on a superseding release, never on the
// same target and never when the model actually reported.
func TestNativeVisualCheckFailure(t *testing.T) {
	started := time.Now().UTC().Add(-time.Minute)
	finished := time.Now().UTC()
	exit1 := 1
	attempt := func() *TaskAttempt {
		return &TaskAttempt{
			ID: "att-visual", TaskID: "task", RunnerID: "runner-01",
			Status: AttemptStatusFailed, ExitCode: &exit1,
			ErrorMessage: "native visual verification incomplete: Project verification failed; output retained in session:native-visual/check-output.log",
			StartedAt:    &started, FinishedAt: &finished,
		}
	}
	verification := &TaskActivity{
		ID: "verification:att-visual", TaskID: "task", AttemptID: func() *string { id := "att-visual"; return &id }(),
		ActivityType: ActivityTypeRunnerVerification, Author: "runner-01", CreatedAt: finished,
	}
	valid := []*TaskActivity{verification}

	if !NativeVisualCheckFailure(attempt(), valid) {
		t.Fatal("pre-model visual check failure must be recognised")
	}

	stalled := attempt()
	stalled.ErrorMessage = "native visual verification incomplete: Project verification stalled after 5m0s without output; output retained in session:native-visual/check-output.log"
	if !NativeVisualCheckFailure(stalled, valid) {
		t.Fatal("stalled visual check must be recognised")
	}

	reported := attempt()
	report := &TaskActivity{
		ID: "report", TaskID: "task", AttemptID: func() *string { id := "att-visual"; return &id }(),
		ActivityType: "agent_report", NewStatus: TaskStatusReview, CreatedAt: started,
	}
	if NativeVisualCheckFailure(reported, append([]*TaskActivity{verification}, report)) {
		t.Fatal("an attempt with a final report is review evidence, not a pre-model visual death")
	}

	if NativeVisualCheckFailure(attempt(), nil) {
		t.Fatal("a missing runner verification record must not be recognised")
	}

	foreign := attempt()
	foreignEvents := []*TaskActivity{{
		ID: "verification:att-visual", TaskID: "task", AttemptID: func() *string { id := "att-visual"; return &id }(),
		ActivityType: ActivityTypeRunnerVerification, Author: "someone-else", CreatedAt: finished,
	}}
	if NativeVisualCheckFailure(foreign, foreignEvents) {
		t.Fatal("a verification record authored by another runner must not be recognised")
	}

	wrongExit := attempt()
	zero := 0
	wrongExit.ExitCode = &zero
	if NativeVisualCheckFailure(wrongExit, valid) {
		t.Fatal("only the runner's exit-1 visual failure shape may be recognised")
	}

	other := attempt()
	other.ErrorMessage = "native visual verification incomplete: native visual manifest is missing; output retained in session:native-visual/check-output.log"
	if NativeVisualCheckFailure(other, valid) {
		t.Fatal("non-verification visual failures keep their existing contracts")
	}
}
