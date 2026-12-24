package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

func TestEffectiveIdleTimeout(t *testing.T) {
	for _, scenario := range []struct {
		name             string
		idle             time.Duration
		progressReported bool
		activeCommand    bool
		want             time.Duration
	}{
		{"no checkpoint keeps full budget", 7 * time.Minute, false, false, 7 * time.Minute},
		{"checkpoint without active command shortens to post-report threshold", 7 * time.Minute, true, false, postReportIdleThreshold},
		{"checkpoint with active I/O command keeps full budget", 7 * time.Minute, true, true, 7 * time.Minute},
		{"shorter configured budget is never lengthened", time.Minute, true, false, time.Minute},
		{"budget equal to threshold unchanged", postReportIdleThreshold, true, false, postReportIdleThreshold},
		{"no checkpoint short budget unchanged", time.Minute, false, false, time.Minute},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if got := effectiveIdleTimeout(scenario.idle, scenario.progressReported, scenario.activeCommand); got != scenario.want {
				t.Fatalf("idle=%v progress=%v active=%v: got=%v want=%v", scenario.idle, scenario.progressReported, scenario.activeCommand, got, scenario.want)
			}
		})
	}
	if postReportIdleThreshold != 2*time.Minute {
		t.Fatalf("post-report threshold drifted: %v", postReportIdleThreshold)
	}
}

func TestIsActiveCommandComm(t *testing.T) {
	for _, cmd := range []string{"ssh", "certbot", "curl", "mysqldump", "npm", "git"} {
		if !isActiveCommandComm(cmd) {
			t.Fatalf("expected %q to be treated as active command", cmd)
		}
	}
	for _, helper := range []string{"cuan", "bash", "sh", "node", ""} {
		if isActiveCommandComm(helper) {
			t.Fatalf("expected %q not to be treated as active command", helper)
		}
	}
}

func TestPTYReportTimingFitsShortAttemptDeadlines(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		timeout   time.Duration
		wantPoll  time.Duration
		wantDrain time.Duration
	}{
		{"default timing", 0, 2 * time.Second, 1500 * time.Millisecond},
		{"short task", 3 * time.Second, 375 * time.Millisecond, 750 * time.Millisecond},
		{"normal task", 10 * time.Minute, 2 * time.Second, 1500 * time.Millisecond},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			poll, drain := ptyReportTiming(scenario.timeout)
			if poll != scenario.wantPoll || drain != scenario.wantDrain {
				t.Fatalf("got poll=%v drain=%v, want poll=%v drain=%v", poll, drain, scenario.wantPoll, scenario.wantDrain)
			}
		})
	}
}

// The watchdog's fast-close only works if the snapshot read behind the PTY
// report ticker surfaces the newest progress checkpoint alongside the final
// state — one fetch, no second poll that could pair mismatched moments.
func TestAgentReportSnapshotCarriesProgressCheckpoint(t *testing.T) {
	checkpoint := time.Date(2026, 12, 10, 6, 41, 55, 0, time.FixedZone("+08", 8*3600))
	for _, scenario := range []struct {
		name     string
		body     string
		wantLive string
		wantAt   time.Time
	}{
		{
			"progress checkpoint is not a final state",
			`{"summary":"Working","complete_note":"Evidence","activities":[{"attempt_id":"att-1","activity_type":"agent_report","new_status":"progress","created_at":"2026-12-10T06:41:55+08:00"}]}`,
			"",
			checkpoint,
		},
		{
			"final review supersedes the checkpoint",
			`{"summary":"Done","complete_note":"Evidence","activities":[{"attempt_id":"att-1","activity_type":"agent_report","new_status":"progress","created_at":"2026-12-10T06:41:55+08:00"},{"attempt_id":"att-1","activity_type":"agent_report","new_status":"review","created_at":"2026-12-10T06:50:00+08:00"}]}`,
			task.TaskStatusReview,
			time.Time{},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var gotReportStatus string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotReportStatus = r.URL.Query().Get("report_status")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(scenario.body))
			}))
			defer api.Close()
			r := &Runner{cfg: &config.Config{}, httpClient: http.DefaultClient}
			claim := ClaimTaskResponse{
				Task:      &task.Task{ID: "task-1"},
				Attempt:   &task.TaskAttempt{ID: "att-1"},
				TaskAgent: &TaskAgentCapability{API: api.URL + "/report", Token: "fixture"},
			}
			snap := r.agentReportSnapshot(context.Background(), claim)
			if gotReportStatus != "1" {
				t.Fatalf("expected report_status=1 query parameter, got %q", gotReportStatus)
			}
			if snap.finalState != scenario.wantLive {
				t.Fatalf("finalState=%q want=%q", snap.finalState, scenario.wantLive)
			}
			if !snap.progressReportAt.Equal(scenario.wantAt) {
				t.Fatalf("progressReportAt=%v want=%v", snap.progressReportAt, scenario.wantAt)
			}
			if got := r.finalAgentReportState(context.Background(), claim); got != scenario.wantLive {
				t.Fatalf("wrapper finalAgentReportState=%q want=%q", got, scenario.wantLive)
			}
		})
	}
}

func TestReportedStopExitIncludesSIGHUP(t *testing.T) {
	for _, code := range []int{-1, 129, 137, 143} {
		if !reportedStopExit(code) {
			t.Fatalf("expected reportedStopExit(%d)=true", code)
		}
	}
	for _, code := range []int{0, 1, 2, 124} {
		if reportedStopExit(code) {
			t.Fatalf("expected reportedStopExit(%d)=false", code)
		}
	}
}
