package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// A read-only verifier attempt is admitted without publication rights, so its
// completion necessarily records publication_required=false. That receipt spoke
// for the verifier, not for the code task whose merge had already been
// published: the task-level deploy-evidence check was skipped and the task
// stayed in review forever even though a deployment of its merge commit
// succeeded (production msg_36036dc9).
func TestVerificationAttemptReceiptDoesNotWaiveCodeTaskPublication(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := inboxFixture(t)
	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "verifier-waiver-project", Title: "Verifier waiver room"}); err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{
		ID:        "verifier-waiver-project",
		Name:      "Verifier Waiver Project",
		RepoURL:   "https://github.com/buchin/cloke",
		LocalPath: t.TempDir(),
		Metadata:  []byte(`{"auto_deploy":true,"deploy_branch":"main"}`),
	}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	mergedCommit := strings.Repeat("1", 40)
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		Content:    "Tolong perbaiki dan rilis",
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	depRepo := db.NewMemoryProjectDeploymentRepository()
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:        "dep-verifier-waiver",
		ProjectID: "verifier-waiver-project",
		CommitSHA: mergedCommit,
		Branch:    "main",
		Status:    db.DeploymentStatusSuccess,
	}); err != nil {
		t.Fatal(err)
	}
	s.projectDeploymentRepo = depRepo

	now := time.Now().UTC()
	instructions := "Implement the approved change.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false"
	item := &task.Task{
		ID:                "task-verifier-waiver",
		ProjectID:         "verifier-waiver-project",
		SourceRoomID:      roomID,
		Title:             "Perbaiki perilaku rilis",
		Instructions:      instructions,
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		RequiredStages:    []string{"implement", "verify", "publish"},
		CommitSHA:         mergedCommit,
		Summary:           "Perubahan selesai dan sudah diperiksa independen.",
		CompleteNote:      "🚀 Perubahan telah berhasil diterapkan (Commit " + mergedCommit + "). Verifikasi deployment production belum dikonfirmasi.",
		DoDChecklist:      []task.DoDItem{{ID: "dod_1", Text: "Perilaku rilis benar", Completed: true}},
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	store := s.taskSvc.Store()
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	sourceCommit := strings.Repeat("a", 40)
	source := &task.TaskAttempt{ID: "att-verifier-waiver-source", TaskID: item.ID, AttemptNumber: 1, Status: task.AttemptStatusSucceeded, CreatedAt: now}
	if err := store.CreateAttempt(ctx, source); err != nil {
		t.Fatal(err)
	}

	proof := task.VerificationIntent{
		SourceAttemptID:        source.ID,
		SourceCommit:           sourceCommit,
		InstructionsHash:       task.LaunchInstructionsHash(instructions),
		OwnerID:                "owner-verifier-waiver",
		RoomID:                 roomID,
		SourceRequestID:        "request-verifier-waiver",
		AssessmentRequestID:    "assessment-verifier-waiver",
		SourceVerificationHash: strings.Repeat("b", 64),
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           item.ID,
		ProjectID:        item.ProjectID,
		RequestID:        task.VerificationRequestID(item.ID, proof.SourceCommit, proof.SourceAttemptID),
		OwnerID:          proof.OwnerID,
		RoomID:           proof.RoomID,
		SourceRequestID:  proof.SourceRequestID,
		AgentID:          "agent-verifier-waiver",
		InstructionsHash: proof.InstructionsHash,
		Revision:         "Scope: read-only repository. Do not push. Do not deploy.\n" + task.VerificationIntentMarker + string(raw),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.ClaimLaunch(ctx, now, "runner-verifier-waiver", saved.ID); err != nil {
		t.Fatal(err)
	}
	verifier, err := s.taskSvc.CreateAttempt(ctx, item.ID, proof.OwnerID, task.CreateAttemptRequest{
		RunnerID:  "runner-verifier-waiver",
		AgentName: "agent-verifier-waiver",
		RequestID: saved.RequestID,
	})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	verifier.Status = task.AttemptStatusSucceeded
	verifier.ExitCode = &zero
	verifier.FinishedAt = &now
	if err := store.UpdateAttempt(ctx, verifier); err != nil {
		t.Fatal(err)
	}

	// The verifier is read-only, so it honestly reports that no publication was
	// required from its own execution. This is the receipt that used to waive
	// the task's deploy-evidence gate.
	notRequired := false
	receipt, err := json.Marshal(task.RunnerVerificationRecord{
		Summary:                     "Independent verification passed",
		PublicationRequired:         &notRequired,
		PublicationInstructionsHash: task.LaunchInstructionsHash(instructions),
	})
	if err != nil {
		t.Fatal(err)
	}
	verifierID := verifier.ID
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID:           "verification:" + verifier.ID,
		TaskID:       item.ID,
		AttemptID:    &verifierID,
		Author:       "runner-verifier-waiver",
		ActivityType: task.ActivityTypeRunnerVerification,
		Message:      string(receipt),
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LatestAttempt == nil || detail.LatestAttempt.ID != verifier.ID {
		t.Fatalf("fixture did not bind the verifier as latest attempt: %+v", detail.LatestAttempt)
	}

	observed := s.inboxReviewPublication(ctx, detail)
	if observed == nil {
		t.Fatal("verifier attempt should not waive task-level publication review")
	}
	if !observed.Required {
		t.Fatalf("verifier's read-only receipt waived task publication: %+v", observed)
	}
	if !observed.Verified || observed.Provenance != "project_deployment_success_exact_commit" {
		t.Fatalf("expected the successful deployment of the merge commit to verify publication, got %+v", observed)
	}

	s.reconcileVerifiedPublicationTasks(ctx)
	after, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone {
		t.Fatalf("published code task stayed in %q instead of done; note=%q", after.Status, after.CompleteNote)
	}
	if strings.Contains(after.CompleteNote, "Verifikasi deployment production belum dikonfirmasi") {
		t.Fatalf("stale unconfirmed-deploy note survived verified publication: %q", after.CompleteNote)
	}
}
