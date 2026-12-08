package server

import (
	"context"
	"github.com/buchin/cuan/internal/project"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A completed live inspection validates one specific release. When that release
// is superseded, the receipt stops matching the running release and the
// coordinator legitimately asks for verification again — but before this fix the
// task had no reachable path back: the attempt had succeeded, so the planner
// answered "source_not_eligible", and the assessment key was already spent for
// the unchanged digest.
//
// Production msg_db31b89b: inspection verified c24bafb1, release advanced to
// c94e61aa, task stayed blocked with a succeeded attempt and passing checks.
func TestStaleLiveInspectionCanBeReplanned(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	now := time.Now().UTC()

	projectID := d.ProjectID
	inspected := strings.Repeat("a", 40)
	running := strings.Repeat("c", 40)

	// A succeeded attempt that already carries a live-inspection receipt for a
	// release that is no longer running.
	current := *d.LatestAttempt
	current.ID = "stale-inspection-attempt"
	current.Status = task.AttemptStatusSucceeded
	current.RunnerID = "fixture-runner"
	current.ExitCode = new(int)
	current.StartedAt = &now
	current.FinishedAt = &now
	current.CreatedAt = now
	current.ErrorMessage = ""
	d.LatestAttempt = &current
	if err := s.taskSvc.Store().CreateAttempt(ctx, &current); err != nil {
		t.Fatal(err)
	}
	receipt := task.LiveInspectionReceipt{
		Purpose:         task.NativeReleaseInspection,
		SourceAttemptID: "stale-inspection-source",
		SourceCommit:    inspected,
		TargetCommit:    inspected,
		Repository:      "buchin/cuan",
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID: "live-result:" + current.ID, TaskID: d.ID, AttemptID: &current.ID,
		ActivityType: task.ActivityLiveInspection, Author: current.RunnerID,
		Message: mustJSON(receipt), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = task.TaskStatusBlocked
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}

	// The attempt's own receipt identifies the release it proved.
	if got := liveInspectionTargetCommit(detail); got != inspected {
		t.Fatalf("inspection target not recoverable from the attempt: %q", got)
	}
	// A superseded release makes that receipt stale; the unchanged one does not.
	if !liveInspectionIsStale(detail, running) {
		t.Fatal("a moved release must be stale")
	}
	if liveInspectionIsStale(detail, inspected) {
		t.Fatal("an unchanged release must not be stale")
	}

	// Make the running release resolvable so staleness is observable: production
	// environment, matching source repository and a commit that differs from the
	// one the saved inspection proved.
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{ID: projectID, Name: "Fixture", RepoURL: "https://github.com/buchin/cuan"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "fixture", t.TempDir())
	s.cfg.Environment = "production"
	s.cfg.SourceRepository = "buchin/cuan"
	s.cfg.CommitSHA = running

	detail, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}

	// The planner is where a succeeded attempt is normally rejected outright. A
	// stale inspection must clear exactly that rejection so the task regains a
	// recovery path; before this fix it always answered "source_not_eligible".
	origin := s.inboxSourceRequest(ctx, detail)
	if origin == nil {
		t.Fatal("fixture has no origin request")
	}
	_, code := s.planLiveResultInspection(ctx, detail, *origin, &current)
	if code == "source_not_eligible" {
		t.Fatal("stale inspection left the task with no recovery path")
	}
}

func (s *Server) inboxSourceRequest(ctx context.Context, d *task.TaskDetailResponse) *db.InboxRequest {
	if d == nil || s.projectStudioRepo == nil {
		return nil
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return nil
	}
	requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return nil
	}
	for i := range requests {
		if requests[i].MessageID == d.SourceMessageID {
			return &requests[i]
		}
	}
	return nil
}
