package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// transitionReviewFixture seeds a code task in review with a busy project lane so
// the review request resolves to an internal coordinator continuation.
func transitionReviewFixture(t *testing.T) (*Server, *task.TaskDetailResponse, cuanDB.InboxRequest) {
	t.Helper()
	s, d, _ := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: d.ProjectID, Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	d.ExecutionCategory = task.ExecutionCategoryOps
	if err := s.taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps}); err != nil {
		t.Fatal(err)
	}
	current, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := reviewRequests(t, s, d.SourceRoomID)[0]
	return s, current, q
}

func applyTransition(t *testing.T, s *Server, q cuanDB.InboxRequest, finding, explanation string) string {
	t.Helper()
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "revise", Finding: finding, Explanation: explanation, RemainingWork: "verification", Revision: "Inspect the retained evidence in a separate read-only session.", ManagerAction: "continue", ManagerReason: "An in-scope check remains."})
	return s.applyInboxReviewEvaluation(context.Background(), q, string(raw))
}

// The defect: a separate-session verification transition and an additional
// verification transition were persisted as Inbox chat replies, so they became
// chat bubbles, the Inbox list preview and a push notification. They must be
// classified as internal orchestration, kept in task activity history, and must
// not be written into the room.
func TestInternalReviewTransitionsStayOutOfInboxChat(t *testing.T) {
	for _, scenario := range []struct{ name, finding, want string }{
		{"separate verification pending", "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.", "verifikasi terpisah"},
		{"additional verification prepared", "Screenshot aplikasi belum tersedia.", "verifikasi tambahan"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, d, q := transitionReviewFixture(t)
			ctx := context.Background()
			out := applyTransition(t, s, q, scenario.finding, "Cuan menyiapkan verifikasi tambahan pada hasil yang sama.")

			if !s.isInternalReviewTransition(ctx, q) {
				t.Fatalf("internal verification transition was not classified as internal: %q", out)
			}
			// Suppress exactly as the chat persistence boundary does.
			s.recordInternalReviewTransition(ctx, q, out)

			messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range messages {
				if strings.Contains(m.Content, scenario.want) {
					t.Fatalf("internal transition leaked into Inbox chat: %q", m.Content)
				}
			}
			if p := clientPreviewMessage(messages); p != nil && strings.Contains(p.Content, scenario.want) {
				t.Fatalf("internal transition replaced the Inbox preview: %q", p.Content)
			}
			after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, a := range after.Activities {
				if a != nil && a.ActivityType == internalReviewTransitionActivity {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("verification/retry transition was not retained in task activity history")
			}
		})
	}
}

// The completion report (summary + render gallery) that the owner likes must not
// be mistaken for an internal transition and must remain visible.
func TestCompletedReviewReportIsNotAnInternalTransition(t *testing.T) {
	s, _, q := transitionReviewFixture(t)
	ctx := context.Background()
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "pass", Finding: "Laporan hasil render selesai.", Explanation: "Pekerjaan selesai; galeri hasil render disertakan.", RemainingWork: "none", Revision: ""})
	out := s.applyInboxReviewEvaluation(ctx, q, string(raw))
	if s.isInternalReviewTransition(ctx, q) {
		t.Fatalf("passing completion report was misclassified as internal: %q", out)
	}
	if out == "" {
		t.Fatal("completion report produced no user-facing message")
	}
}

// A genuine request for an owner decision must also stay visible.
func TestOwnerDecisionRequestIsNotAnInternalTransition(t *testing.T) {
	s, _, q := transitionReviewFixture(t)
	ctx := context.Background()
	raw, _ := json.Marshal(inboxReviewEvaluation{Decision: "blocked", RequestedOutcome: "needs_input", Finding: "Perlu konfirmasi akun.", Explanation: "Akun dan produk mana yang dimaksud?", RemainingWork: "external", Revision: "", ManagerAction: "needs_owner"})
	_ = s.applyInboxReviewEvaluation(ctx, q, string(raw))
	if s.isInternalReviewTransition(ctx, q) {
		t.Fatal("owner decision request was misclassified as internal")
	}
}
