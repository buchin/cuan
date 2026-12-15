package task

import (
	"testing"
	"time"
)

func TestFinalAgentReportStateRequiresCurrentDurableEvidence(t *testing.T) {
	for _, scenario := range []string{"review", "done", "blocked", "progress", "missing-summary", "missing-evidence", "historical", "new-progress", "nil-activity", "missing-attempt", "no-report"} {
		t.Run(scenario, func(t *testing.T) {
			attempt := "current"
			state := scenario
			switch scenario {
			case "review", "done", "blocked", "progress":
			default:
				state = "review"
			}
			a := &TaskActivity{AttemptID: &attempt, ActivityType: "agent_report", NewStatus: state}
			d := &TaskDetailResponse{Task: Task{Summary: "Actual result", CompleteNote: "Observed evidence"}, Activities: []*TaskActivity{a}}
			want := state
			switch scenario {
			case "progress":
				want = ""
			case "missing-summary":
				d.Summary = " \n"
				want = ""
			case "missing-evidence":
				d.CompleteNote = " \n"
				want = ""
			case "historical":
				old := "previous"
				a.AttemptID = &old
				want = ""
			case "new-progress":
				d.Activities = append(d.Activities, &TaskActivity{AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "progress"})
				want = ""
			case "nil-activity":
				d.Activities = append(d.Activities, nil)
			case "missing-attempt":
				a.AttemptID = nil
				want = ""
			case "no-report":
				a.ActivityType = "status_change"
				want = ""
			}
			if got := d.FinalAgentReportState(attempt); got != want {
				t.Fatalf("state=%q want=%q", got, want)
			}
			if d.FinalAgentReportState("") != "" {
				t.Fatal("unbound report accepted")
			}
		})
	}
	var empty *TaskDetailResponse
	if empty.FinalAgentReportState("attempt") != "" {
		t.Fatal("nil evidence accepted")
	}
}

func TestLatestProgressReportAt(t *testing.T) {
	attempt := "current"
	other := "previous"
	at := func(hour int) time.Time { return time.Date(2026, 12, 10, hour, 41, 55, 0, time.UTC) }
	report := func(who *string, status string, created time.Time) *TaskActivity {
		return &TaskActivity{AttemptID: who, ActivityType: "agent_report", NewStatus: status, CreatedAt: created}
	}
	for _, scenario := range []struct {
		name       string
		activities []*TaskActivity
		want       time.Time
	}{
		{"latest is progress", []*TaskActivity{report(&attempt, "progress", at(6))}, at(6)},
		{"newest progress wins", []*TaskActivity{report(&attempt, "progress", at(1)), report(&attempt, "progress", at(6))}, at(6)},
		{"superseded by final review", []*TaskActivity{report(&attempt, "progress", at(1)), report(&attempt, "review", at(6))}, time.Time{}},
		{"superseded by final done", []*TaskActivity{report(&attempt, "progress", at(1)), report(&attempt, "done", at(6))}, time.Time{}},
		{"historical attempt only", []*TaskActivity{report(&other, "progress", at(6))}, time.Time{}},
		{"no agent report", []*TaskActivity{{AttemptID: &attempt, ActivityType: "status_change", NewStatus: "progress", CreatedAt: at(6)}}, time.Time{}},
		{"nil activity skipped", []*TaskActivity{nil, report(&attempt, "progress", at(6))}, at(6)},
		{"progress without summary still counts", []*TaskActivity{report(&attempt, "progress", at(6))}, at(6)},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			d := &TaskDetailResponse{Activities: scenario.activities}
			if got := d.LatestProgressReportAt(attempt); !got.Equal(scenario.want) {
				t.Fatalf("at=%v want=%v", got, scenario.want)
			}
			if got := d.LatestProgressReportAt(""); !got.IsZero() {
				t.Fatalf("unbound attempt accepted: %v", got)
			}
		})
	}
	var empty *TaskDetailResponse
	if got := empty.LatestProgressReportAt(attempt); !got.IsZero() {
		t.Fatalf("nil detail accepted: %v", got)
	}
}

func TestFinalAgentReportMarkerDistinguishesRepeatedStates(t *testing.T) {
	attempt := "attempt-1"
	t1 := time.Date(2026, 12, 15, 11, 56, 37, 0, time.UTC)
	t2 := time.Date(2026, 12, 15, 11, 58, 37, 0, time.UTC)
	first := &TaskDetailResponse{
		Task:         Task{Summary: "Initial fix", CompleteNote: "Report 1"},
		Activities:   []*TaskActivity{{ID: "act_1", AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "review", CreatedAt: t1}},
	}
	second := &TaskDetailResponse{
		Task: Task{Summary: "Initial fix", CompleteNote: "Report 2"},
		Activities: []*TaskActivity{
			{ID: "act_1", AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "review", CreatedAt: t1},
			{ID: "act_2", AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "review", CreatedAt: t2},
		},
	}
	if first.FinalAgentReportMarker(attempt) == "" {
		t.Fatal("expected non-empty marker for durable final report")
	}
	if first.FinalAgentReportMarker(attempt) == second.FinalAgentReportMarker(attempt) {
		t.Fatalf("marker collided across sequential same-state reports: %q", first.FinalAgentReportMarker(attempt))
	}
	superseded := &TaskDetailResponse{
		Task: Task{Summary: "Initial fix", CompleteNote: "Report 1"},
		Activities: []*TaskActivity{
			{ID: "act_1", AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "review", CreatedAt: t1},
			{ID: "act_2", AttemptID: &attempt, ActivityType: "agent_report", NewStatus: "progress", CreatedAt: t2},
		},
	}
	if superseded.FinalAgentReportMarker(attempt) != "" {
		t.Fatalf("expected empty marker when superseded by progress, got %q", superseded.FinalAgentReportMarker(attempt))
	}
}
