package server

import (
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestMergeRevisedDoDChecklist_PreservesVerifiedAndDefersOmitted(t *testing.T) {
	existing := []task.DoDItem{
		{ID: "d1", Text: "Full Phase 0-5 migration", Completed: false},
		{ID: "d2", Text: "Resource Broker search/read/invoke", Completed: true, Evidence: "broker tests pass"},
		{ID: "d3", Text: "Postgres append-only trigger", Completed: false},
		{ID: "d4", Text: "Akses & bahan UI verified", Completed: true, Evidence: "screenshots inspected"},
	}

	got := mergeRevisedDoDChecklist(existing, []string{
		"Resource Broker search/read/invoke",
		"Akses & bahan UI verified",
		"Release core checkpoint to dev",
	})

	if len(got) != 5 {
		t.Fatalf("expected 5 items (4 existing + 1 new), got %d: %+v", len(got), got)
	}
	// Omitted unfinished items become not_applicable with an honest reason.
	if !got[0].NotApplicable || got[0].Completed || got[0].Evidence == "" {
		t.Fatalf("expected d1 marked not_applicable with reason, got %+v", got[0])
	}
	if !got[2].NotApplicable || got[2].Completed || got[2].Evidence == "" {
		t.Fatalf("expected d3 marked not_applicable with reason, got %+v", got[2])
	}
	// Verified items retain Completed + Evidence untouched.
	if !got[1].Completed || got[1].Evidence != "broker tests pass" {
		t.Fatalf("expected d2 preserved, got %+v", got[1])
	}
	if !got[3].Completed || got[3].Evidence != "screenshots inspected" {
		t.Fatalf("expected d4 preserved, got %+v", got[3])
	}
	// New item appended.
	if got[4].Text != "Release core checkpoint to dev" || got[4].Completed {
		t.Fatalf("expected new item appended, got %+v", got[4])
	}
}
