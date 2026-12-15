package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// coordinatorPublicationDetail models the production loop: a read-only
// verification attempt graded against a publication checklist item it is
// forbidden to satisfy. Every other criterion carries evidence.
func coordinatorPublicationDetail() *task.TaskDetailResponse {
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "t1",
			Status:       task.TaskStatusReview,
			Instructions: "Implementasikan fitur lalu push ke branch task.",
			Summary:      "Fitur selesai.",
			CompleteNote: "go test ./... lulus.",
			DoDChecklist: []task.DoDItem{
				{ID: "impl", Text: "Implementasikan fitur dan pastikan pengujian lulus.", Completed: true, Evidence: "go test ./... lulus"},
				{ID: "pub", Text: "Perubahan di-commit dan di-push ke branch task.", Completed: false},
			},
		},
		LatestAttempt: &task.TaskAttempt{ID: "a1", TaskID: "t1", Kind: "verification", Status: task.AttemptStatusSucceeded},
	}
	return d
}

func TestDetailAcceptanceGapsDefersOnlyCoordinatorPublication(t *testing.T) {
	d := coordinatorPublicationDetail()
	if gaps := detailAcceptanceGaps(d); len(gaps) != 0 {
		t.Fatalf("verification attempt was graded on coordinator publication: %v", gaps)
	}
	// The same checklist still fails a developer attempt that may publish.
	d.LatestAttempt.Kind = "execution"
	if gaps := detailAcceptanceGaps(d); len(gaps) != 1 {
		t.Fatalf("publishing attempt lost its publication gap: %v", gaps)
	}
}

func TestRerouteCoordinatorPublicationGapSendsUnfinishedWorkToPublication(t *testing.T) {
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil)}
	d := coordinatorPublicationDetail()
	decision := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "implementation",
		SourceReview:  "revise",
		Explanation:   "Publication is not complete yet.",
		Revision:      "Push the branch and release the result.",
	}
	got := s.rerouteCoordinatorPublicationGap(context.Background(), d, decision)
	if got.RemainingWork != "publication" || got.SourceReview != "pass" || got.Decision != "revise" {
		t.Fatalf("revise on an owned publication criterion was not re-routed: %+v", got)
	}
	if got.Explanation == "" || got.Finding == "" {
		t.Fatalf("re-routed decision lost its explanation: %+v", got)
	}
}

func TestRerouteCoordinatorPublicationGapKeepsRealGaps(t *testing.T) {
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil)}

	d := coordinatorPublicationDetail()
	d.DoDChecklist[0].Completed = false
	decision := inboxReviewEvaluation{Decision: "revise", RemainingWork: "implementation"}
	if got := s.rerouteCoordinatorPublicationGap(context.Background(), d, decision); got.RemainingWork != "implementation" {
		t.Fatalf("a genuine implementation gap was re-routed to publication: %+v", got)
	}

	// A missing independent code review is the verifier's authorized work.
	code := coordinatorPublicationDetail()
	code.ExecutionCategory = task.ExecutionCategoryCode
	code.ProjectID = "p1"
	code.DoDChecklist[0].Evidence = "go test ./... lulus"
	if got := s.rerouteCoordinatorPublicationGap(context.Background(), code, decision); got.RemainingWork != "implementation" {
		t.Fatalf("independent code review admission was suppressed: %+v", got)
	}

	// A pass verdict is never rewritten into a revise verdict.
	d = coordinatorPublicationDetail()
	pass := inboxReviewEvaluation{Decision: "pass", RemainingWork: "publication"}
	if got := s.rerouteCoordinatorPublicationGap(context.Background(), d, pass); got.SourceReview != "" {
		t.Fatalf("pass decision was rewritten: %+v", got)
	}

	// A blocked outcome must keep routing to the owner, not to publication.
	d = coordinatorPublicationDetail()
	needsInput := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "needs_input", RemainingWork: "implementation"}
	if got := s.rerouteCoordinatorPublicationGap(context.Background(), d, needsInput); got.RemainingWork != "implementation" {
		t.Fatalf("needs_input decision was re-routed: %+v", got)
	}
}

func TestRerouteCoordinatorPublicationGapIgnoresTasksWithoutPublication(t *testing.T) {
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil)}
	d := coordinatorPublicationDetail()
	// The task itself forbids publication, so no coordinator stage exists and a
	// contradictory checklist item stays a planning finding.
	d.Instructions = "Audit read-only. Jangan push atau deploy."
	decision := inboxReviewEvaluation{Decision: "revise", RemainingWork: "implementation"}
	if got := s.rerouteCoordinatorPublicationGap(context.Background(), d, decision); got.RemainingWork != "implementation" {
		t.Fatalf("a non-publishing task invented a publication stage: %+v", got)
	}
}
