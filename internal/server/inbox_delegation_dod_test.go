package server

import (
	"encoding/json"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestMergeRevisedDoDChecklist_ExplicitNotApplicableAndBackCompat(t *testing.T) {
	existing := []task.DoDItem{
		{ID: "d1", Text: "Full Phase 0-5 migration", Completed: false},
		{ID: "d2", Text: "Resource Broker search/read/invoke", Completed: true, Evidence: "broker tests pass"},
		{ID: "d3", Text: "Postgres append-only trigger", Completed: false},
		{ID: "d4", Text: "Akses & bahan UI verified", Completed: true, Evidence: "screenshots inspected"},
	}

	var d inboxDelegation
	payload := `{"task_id":"t1","revision":"Ship core","dod_checklist":[{"text":"Full Phase 0-5 migration","not_applicable":true,"evidence":"Deferred per PO"},{"text":"Postgres append-only trigger","not_applicable":true},"Resource Broker search/read/invoke","Release core checkpoint to dev"]}`
	if err := json.Unmarshal([]byte(payload), &d); err != nil {
		t.Fatalf("unmarshal structured dod_checklist: %v", err)
	}

	got := mergeRevisedDoDChecklist(existing, d.DoDChecklist)
	if len(got) != 5 {
		t.Fatalf("expected 5 items (4 existing + 1 new), got %d: %+v", len(got), got)
	}
	if !got[0].NotApplicable || got[0].Completed || got[0].Evidence != "Deferred per PO" {
		t.Fatalf("expected explicit d1 not_applicable with reason, got %+v", got[0])
	}
	if !got[2].NotApplicable || got[2].Completed || got[2].Evidence == "" {
		t.Fatalf("expected d3 not_applicable with default reason, got %+v", got[2])
	}
	if !got[1].Completed || got[1].Evidence != "broker tests pass" {
		t.Fatalf("expected verified d2 preserved, got %+v", got[1])
	}
	if !got[3].Completed || got[3].Evidence != "screenshots inspected" {
		t.Fatalf("expected untouched d4 preserved, got %+v", got[3])
	}
	if got[4].Text != "Release core checkpoint to dev" || got[4].Completed {
		t.Fatalf("expected new item appended uncompleted, got %+v", got[4])
	}
}
