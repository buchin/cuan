package inboxreview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/task"
)

func TestReviewTextExcerptAndMediaTypes(t *testing.T) {
	for _, kind := range []string{"text/plain; charset=utf-8", "application/json", "application/ld+json", "application/xml", "application/vnd.example+xml"} {
		if !ReviewableTextMediaType(kind) {
			t.Fatalf("text excluded: %s", kind)
		}
	}
	for _, kind := range []string{"application/pdf", "application/zip", "application/octet-stream", "image/png", "invalid"} {
		if ReviewableTextMediaType(kind) {
			t.Fatalf("nontext included: %s", kind)
		}
	}

	path := filepath.Join(t.TempDir(), "report.md")
	data := "HEAD\n" + strings.Repeat("padding ", 1200) + "\nTAIL"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	excerpt, scope, err := ReviewTextExcerpt(path, 2000)
	if err != nil || scope != "head_and_tail" || !utf8.ValidString(excerpt) || !strings.HasPrefix(excerpt, "HEAD") || !strings.HasSuffix(excerpt, "TAIL") {
		t.Fatalf("unexpected excerpt: scope=%q err=%v", scope, err)
	}
}

func TestReportEvidenceProvenance(t *testing.T) {
	att1, att2 := "att-1", "att-2"
	d := &task.TaskDetailResponse{
		Task:          task.Task{ID: "t1", Summary: "old", CompleteNote: "old note"},
		Attempts:      []*task.TaskAttempt{{ID: att1}, {ID: att2}},
		LatestAttempt: &task.TaskAttempt{ID: att2, Status: task.AttemptStatusSucceeded},
		Activities: []*task.TaskActivity{
			{ID: "r1", TaskID: "t1", AttemptID: &att1, ActivityType: "agent_report", NewStatus: task.TaskStatusReview, Message: "historical report"},
		},
	}
	if !ReviewNeedsProvenanceRepair(d) {
		t.Fatal("expected provenance repair when only historical attempt reported")
	}
	got := ReportEvidence(d)
	if got.Provenance != "no_current_attempt_report" || got.HistoricalAttemptID != att1 {
		t.Fatalf("unexpected evidence: %+v", got)
	}
}
