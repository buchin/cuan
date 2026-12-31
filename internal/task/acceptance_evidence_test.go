package task

import (
	"testing"

	"github.com/buchin/cuan/internal/executionpolicy"
)

func publicationChecklist() []DoDItem {
	return []DoDItem{
		{ID: "impl", Text: "Implementasikan fitur dan pastikan pengujian lulus.", Completed: true, Evidence: "go test ./... lulus"},
		{ID: "pub", Text: "Perubahan di-commit dan di-push ke branch task.", Completed: false},
	}
}

func TestAcceptanceGapsForDefersCoordinatorPublication(t *testing.T) {
	task := &Task{Summary: "Selesai", CompleteNote: "Bukti pengujian dilampirkan.", DoDChecklist: publicationChecklist()}

	// The same task, graded without an ownership boundary, still reports the
	// publication criterion as a gap. This is the legacy behavior and it is
	// correct for an attempt that is allowed to publish.
	if gaps := AcceptanceGaps(task); len(gaps) != 1 {
		t.Fatalf("unowned gaps = %v, want exactly the publication gap", gaps)
	}

	owned := AcceptanceOwnership{CoordinatorOwnsPublication: true}
	if gaps := AcceptanceGapsFor(task, owned); len(gaps) != 0 {
		t.Fatalf("coordinator-owned publication was graded against the attempt: %v", gaps)
	}

	// A non-publication criterion without evidence remains this attempt's gap.
	task.DoDChecklist[0].Completed = false
	if gaps := AcceptanceGapsFor(task, owned); len(gaps) != 1 {
		t.Fatalf("non-publication gap was waived: %v", gaps)
	}
}

func TestAcceptanceGapsForStillRequiresReportEvidence(t *testing.T) {
	owned := AcceptanceOwnership{CoordinatorOwnsPublication: true}
	task := &Task{Summary: "Selesai", DoDChecklist: publicationChecklist()}
	if gaps := AcceptanceGapsFor(task, owned); len(gaps) != 1 {
		t.Fatalf("missing verification evidence was waived for an owned attempt: %v", gaps)
	}
}

func TestAcceptanceGapsForNotApplicableRequiresReasonAndNoConflictingState(t *testing.T) {
	task := &Task{Summary: "Audit selesai", CompleteNote: "Hasil dibandingkan dengan ruang lingkup read-only.", DoDChecklist: []DoDItem{{
		Text: "Publish perubahan kode", NotApplicable: true, Evidence: "Audit bersifat read-only dan tidak menghasilkan perubahan kode.",
	}}}
	if gaps := AcceptanceGaps(task); len(gaps) != 0 {
		t.Fatalf("reasoned not-applicable criterion should be satisfied: %v", gaps)
	}
	task.DoDChecklist[0].Evidence = "  "
	if gaps := AcceptanceGaps(task); len(gaps) != 1 {
		t.Fatalf("not-applicable criterion without a reason must remain a gap: %v", gaps)
	}
	task.DoDChecklist[0].Completed = true
	task.DoDChecklist[0].Evidence = "Observed"
	if gaps := AcceptanceGaps(task); len(gaps) != 1 {
		t.Fatalf("conflicting completed and not-applicable state must remain a gap: %v", gaps)
	}
}

func TestDedupeDoDChecklistPrefersResolvedAndEvidencedItem(t *testing.T) {
	items := []DoDItem{
		{ID: "1", Text: "Run focused tests", Completed: false},
		{ID: "2", Text: "  run  FOCUSED tests ", Completed: true, Evidence: "go test PASS"},
		{ID: "3", Text: "Verify mobile UI", NotApplicable: true, Evidence: "Deferred per Owner"},
		{ID: "4", Text: "Verify mobile UI", Completed: false},
		{ID: "5", Text: "Check syntax", Completed: true, Evidence: "ok"},
		{ID: "6", Text: "Check syntax", Completed: true, Evidence: "go vet & tsc exit 0"},
	}
	got := dedupeDoDChecklist(items)
	if len(got) != 3 {
		t.Fatalf("expected 3 deduplicated items, got %d: %+v", len(got), got)
	}
	if !got[0].Completed || got[0].Evidence != "go test PASS" {
		t.Fatalf("expected resolved item to win, got %+v", got[0])
	}
	if !got[1].NotApplicable || got[1].Evidence != "Deferred per Owner" {
		t.Fatalf("expected not_applicable item to win, got %+v", got[1])
	}
	if got[2].Evidence != "go vet & tsc exit 0" {
		t.Fatalf("expected richer evidence to win, got %+v", got[2])
	}
}

func TestPublicationOwnedByCoordinatorUsesScopeAndAttemptPolicy(t *testing.T) {
	permitted := &Task{Instructions: "Implementasikan fitur lalu push ke branch task."}
	restricted := &Task{Instructions: "Audit read-only. Jangan push atau deploy."}

	if PublicationOwnedByCoordinator(restricted, executionpolicy.PublicationPolicy{DenyPush: true, DenyDeploy: true}) {
		t.Fatal("a scope that forbids publication has no coordinator publication stage")
	}
	if PublicationOwnedByCoordinator(permitted, executionpolicy.PublicationPolicy{}) {
		t.Fatal("an attempt allowed to publish does not transfer ownership")
	}
	if !PublicationOwnedByCoordinator(permitted, executionpolicy.PublicationPolicy{ReadOnlyRepository: true, DenyPush: true, DenyDeploy: true}) {
		t.Fatal("a read-only attempt on a publishable task must defer publication to the coordinator")
	}
}

// Ops and read-only tasks have no release surface, so neither they nor their
// read-only attempts can owe the coordinator a publication stage. Treating them
// as publishable parked a live ops task as blocked behind a release target that
// cannot exist for it.
func TestOpsAndReadOnlyTasksHaveNoCoordinatorPublication(t *testing.T) {
	for _, category := range []string{ExecutionCategoryOps, ExecutionCategoryReadOnly} {
		ops := &Task{Instructions: "Bersihkan cache build di host.", ExecutionCategory: category}
		if PublicationPermittedByScope(ops) {
			t.Fatalf("%s task must not be graded as publishable", category)
		}
		if PublicationOwnedByCoordinator(ops, executionpolicy.PublicationPolicy{ReadOnlyRepository: true, DenyPush: true, DenyDeploy: true}) {
			t.Fatalf("%s task must not transfer publication to the coordinator", category)
		}
	}
	var nilTask *Task
	if PublicationPermittedByScope(nilTask) {
		t.Fatal("a nil task cannot be publishable")
	}
}

func TestDetailAcceptanceOwnershipRecognizesReadOnlyAttemptKinds(t *testing.T) {
	permitted := Task{Instructions: "Implementasikan fitur lalu push ke branch task."}
	for _, kind := range []string{"verification", "inspection", "native_release"} {
		d := &TaskDetailResponse{Task: permitted, LatestAttempt: &TaskAttempt{ID: "a1", TaskID: permitted.ID, Kind: kind}}
		if !DetailAcceptanceOwnership(d).CoordinatorOwnsPublication {
			t.Fatalf("%s attempt on a publishable task must defer publication", kind)
		}
	}
	d := &TaskDetailResponse{Task: Task{Instructions: "Audit read-only. Jangan push."}, LatestAttempt: &TaskAttempt{ID: "a1", Kind: "verification"}}
	if DetailAcceptanceOwnership(d).CoordinatorOwnsPublication {
		t.Fatal("a read-only task must not invent a coordinator publication stage")
	}
}
