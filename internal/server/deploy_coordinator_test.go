package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestDeployCoordinatorSuccessAndFailureLifecycle(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	p := &project.Project{ID: "proj_lp", Name: "cuan-landing", RepoName: "cuan-landing", DefaultBranch: "main"}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	depRepo := cuanDB.NewMemoryProjectDeploymentRepository()
	s.projectDeploymentRepo = depRepo

	commitOK := strings.Repeat("a", 40)
	tOK := &task.Task{
		ID:           "task-deploy-ok",
		ProjectID:    p.ID,
		Title:        "Deploy OK",
		Status:       task.TaskStatusReview,
		CommitSHA:    commitOK,
		CompleteNote: "🚀 Perubahan telah berhasil diterapkan (Commit " + commitOK + "). Verifikasi deployment production belum dikonfirmasi.",
	}
	if err := s.taskSvc.Store().CreateTask(ctx, tOK); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Minute)
	attOK := &task.TaskAttempt{ID: "att-ok", TaskID: tOK.ID, RunnerID: "r1", Status: task.AttemptStatusSucceeded, CreatedAt: started, StartedAt: &started}
	if err := s.taskSvc.Store().CreateAttempt(ctx, attOK); err != nil {
		t.Fatal(err)
	}

	s.handleDeployCoordinatorSuccess(ctx, DeployJob{
		ProjectID:  p.ID,
		TaskID:     tOK.ID,
		Branch:     "main",
		CommitSHA:  commitOK,
		EnqueuedAt: started,
	})

	gotOK, err := s.taskSvc.GetTaskDetail(ctx, tOK.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotOK.Status != task.TaskStatusDone {
		t.Fatalf("expected task status done after deploy success, got %s", gotOK.Status)
	}
	if strings.Contains(gotOK.CompleteNote, "Verifikasi deployment production belum dikonfirmasi") {
		t.Fatalf("expected pending verification note to be cleared, got %q", gotOK.CompleteNote)
	}
	if !strings.Contains(gotOK.CompleteNote, "telah diverifikasi aktif pada rilis live") {
		t.Fatalf("expected live verification marker in CompleteNote, got %q", gotOK.CompleteNote)
	}
	if !task.VerifiedDeployment(gotOK.Activities, gotOK.LatestAttempt, commitOK, time.Now().UTC()) {
		t.Fatal("expected deployment_verified activity to be recorded on deploy success")
	}
	depOK, err := depRepo.GetByID(ctx, "dep_"+commitOK[:16])
	if err != nil || depOK == nil || depOK.Status != cuanDB.DeploymentStatusSuccess {
		t.Fatalf("expected success ProjectDeployment record, got %+v (err=%v)", depOK, err)
	}

	commitFail := strings.Repeat("b", 40)
	tFail := &task.Task{
		ID:        "task-deploy-fail",
		ProjectID: p.ID,
		Title:     "Deploy Fail",
		Status:    task.TaskStatusReview,
		CommitSHA: commitFail,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, tFail); err != nil {
		t.Fatal(err)
	}
	s.handleDeployCoordinatorFailure(ctx, DeployJob{
		ProjectID:  p.ID,
		TaskID:     tFail.ID,
		Branch:     "main",
		CommitSHA:  commitFail,
		EnqueuedAt: started,
	}, errors.New("wrangler exit 1"))

	gotFail, err := s.taskSvc.GetTaskDetail(ctx, tFail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotFail.Status != task.TaskStatusBlocked {
		t.Fatalf("expected task status blocked after deploy failure, got %s", gotFail.Status)
	}
	if !strings.Contains(gotFail.CompleteNote, "Deploy production gagal") {
		t.Fatalf("expected failure note in CompleteNote, got %q", gotFail.CompleteNote)
	}
	depFail, err := depRepo.GetByID(ctx, "dep_"+commitFail[:16])
	if err != nil || depFail == nil || depFail.Status != cuanDB.DeploymentStatusFailed {
		t.Fatalf("expected failed ProjectDeployment record, got %+v (err=%v)", depFail, err)
	}
	if strings.TrimSpace(depFail.ErrorMessage) == "" {
		t.Fatalf("expected failed ProjectDeployment ErrorMessage to be persisted, got empty string")
	}
}

func TestApplyInboxReviewEvaluation_AutoApplyPendingReleaseForDeployScript(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	autoDeploy := true
	meta, _ := json.Marshal(map[string]any{
		"cuan_settings": project.Settings{
			AutoDeploy:   &autoDeploy,
			DeployBranch: "main",
			DeployScript: "./scripts/deploy.sh",
		},
	})
	p := &project.Project{ID: "proj_lp_test", Name: "cuan-landing", RepoName: "cuan-landing", DefaultBranch: "main", Metadata: meta}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	room := &cuanDB.ProjectRoom{ID: "11111111-1111-4111-8111-111111111111", ProjectID: p.ID, Title: "Test LP Room"}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	ownerMsg := &cuanDB.ProjectMessage{ID: "22222222-2222-4222-8222-222222222222", RoomID: room.ID, AuthorType: "user", AuthorID: "owner", Content: "Approved: fix LP"}
	if err := s.projectStudioRepo.CreateMessage(ctx, ownerMsg); err != nil {
		t.Fatal(err)
	}

	commit := strings.Repeat("e", 40)
	tk, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", ownerMsg.ID, task.CreateTaskRequest{
		SourceRoomID: room.ID,
		ProjectID:    p.ID,
		Title:        "Fix LP Hero",
		Instructions: "Cuan managed delegation v1.\nApproval message: " + ownerMsg.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, tk.ID, "owner", task.CreateAttemptRequest{RunnerID: "r1", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	reviewStatus := task.TaskStatusReview
	branch := "task/" + tk.ID
	prNum := 6
	if _, err := s.taskSvc.UpdateTask(ctx, tk.ID, "runner", task.UpdateTaskRequest{Status: &reviewStatus, CommitSHA: &commit, BranchName: &branch, PRNumber: &prNum}); err != nil {
		t.Fatal(err)
	}

	key := "task-review:" + att.ID
	reqID := delegationMessageID(key)
	inputMsgID := delegationMessageID(key + ":input")
	replyMsgID := delegationMessageID(key + ":reply")
	reviewMsg := &cuanDB.ProjectMessage{
		ID:         inputMsgID,
		RoomID:     room.ID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    "Review result for [/tasks/" + tk.ID + "]",
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, reviewMsg); err != nil {
		t.Fatal(err)
	}

	q := cuanDB.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_cuan",
		RoomID:    room.ID,
		RequestID: reqID,
		MessageID: inputMsgID,
		ReplyID:   replyMsgID,
		CreatedAt: time.Now().UTC(),
		Deadline:  time.Now().UTC().Add(10 * time.Minute),
	}
	raw := `{"decision":"revise","source_review":"not_checked","requested_outcome":"unfinished","remaining_work":"verification","finding":"Bukti rilis hasil pekerjaan belum lengkap.","explanation":"Bukti rilis hasil pekerjaan belum lengkap.","revision":"Publish to cuan.work"}`
	out := s.applyInboxReviewEvaluation(ctx, q, raw)
	t.Logf("applyInboxReviewEvaluation output: %s", out)
	if strings.Contains(out, "Bukti rilis hasil pekerjaan belum lengkap") {
		t.Fatalf("expected autoApplyAndDeployTask to be attempted, but got: %s", out)
	}
}

func TestApplyInboxReviewEvaluation_AutoApplyPendingReleaseForUncontainedCommit(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	autoDeploy := true
	meta, _ := json.Marshal(map[string]any{
		"cuan_settings": project.Settings{
			AutoDeploy:   &autoDeploy,
			DeployBranch: "main",
			DeployScript: "./scripts/deploy.sh",
		},
	})
	p := &project.Project{ID: "proj_uncontained_test", Name: "dojo", RepoName: "dojo", DefaultBranch: "main", Metadata: meta}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	room := &cuanDB.ProjectRoom{ID: "33333333-3333-4333-8333-333333333333", ProjectID: p.ID, Title: "Test Dojo Room"}
	if err := s.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	ownerMsg := &cuanDB.ProjectMessage{ID: "44444444-4444-4444-8444-444444444444", RoomID: room.ID, AuthorType: "user", AuthorID: "owner", Content: "Approved: fix sponsor logo"}
	if err := s.projectStudioRepo.CreateMessage(ctx, ownerMsg); err != nil {
		t.Fatal(err)
	}

	commit := strings.Repeat("a", 40)
	tk, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", ownerMsg.ID, task.CreateTaskRequest{
		SourceRoomID: room.ID,
		ProjectID:    p.ID,
		Title:        "Fix Sponsor Logo",
		Instructions: "Cuan managed delegation v1.\nApproval message: " + ownerMsg.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, tk.ID, "owner", task.CreateAttemptRequest{RunnerID: "r1", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	reviewStatus := task.TaskStatusReview
	branch := "task/" + tk.ID
	if _, err := s.taskSvc.UpdateTask(ctx, tk.ID, "runner", task.UpdateTaskRequest{Status: &reviewStatus, CommitSHA: &commit, BranchName: &branch}); err != nil {
		t.Fatal(err)
	}

	key := "task-review:" + att.ID
	reqID := delegationMessageID(key)
	inputMsgID := delegationMessageID(key + ":input")
	replyMsgID := delegationMessageID(key + ":reply")
	reviewMsg := &cuanDB.ProjectMessage{
		ID:         inputMsgID,
		RoomID:     room.ID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		Content:    "Review result for [/tasks/" + tk.ID + "]",
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, reviewMsg); err != nil {
		t.Fatal(err)
	}

	q := cuanDB.InboxRequest{
		OwnerID:   "owner",
		AgentID:   "agent_cuan",
		RoomID:    room.ID,
		RequestID: reqID,
		MessageID: inputMsgID,
		ReplyID:   replyMsgID,
		CreatedAt: time.Now().UTC(),
		Deadline:  time.Now().UTC().Add(10 * time.Minute),
	}
	raw := `{"decision":"revise","source_review":"not_checked","requested_outcome":"unfinished","remaining_work":"verification","finding":"Rilis hasil yang diperiksa belum tuntas.","explanation":"Rilis hasil yang diperiksa belum tuntas.","revision":"Publish to production"}`
	out := s.applyInboxReviewEvaluation(ctx, q, raw)
	t.Logf("applyInboxReviewEvaluation output: %s", out)
	if strings.Contains(out, "Rilis hasil yang diperiksa belum tuntas") {
		t.Fatalf("expected autoApplyAndDeployTask to be attempted, but got: %s", out)
	}
}

func TestRecoverPendingAutoApplyRelease_SkipsAlreadyFailedAutoApply(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	autoDeploy := true
	meta, _ := json.Marshal(map[string]any{
		"cuan_settings": project.Settings{
			AutoDeploy:   &autoDeploy,
			DeployBranch: "main",
			DeployScript: "./scripts/deploy.sh",
		},
	})
	p := &project.Project{ID: "proj_recover_test", Name: "dojo", RepoName: "dojo", DefaultBranch: "main", Metadata: meta}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	blockedStatus := task.TaskStatusBlocked
	note := "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (merge conflict)."
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_recover_skip",
			ProjectID:    p.ID,
			Status:       blockedStatus,
			BranchName:   "task/msg_recover_skip",
			CommitSHA:    strings.Repeat("b", 40),
			CompleteNote: note,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     "att_recover_skip",
			Status: task.AttemptStatusSucceeded,
		},
	}
	if s.recoverPendingAutoApplyRelease(ctx, d) {
		t.Fatal("expected recoverPendingAutoApplyRelease to skip task with prior auto-apply failure marker")
	}
}

// Publication already satisfied must decline re-apply: re-applying over
// published work can only append a merge-failure marker, while the
// remaining verification belongs to the review queue gates. Declining lets
// the sweep fall through to the review queue instead of parking the task.
func TestRecoverPendingAutoApplyReleaseSkipsAlreadySatisfiedPublication(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	projects := project.NewMemoryStore()
	autoDeploy := true
	meta, _ := json.Marshal(map[string]any{
		"cuan_settings": project.Settings{
			AutoDeploy:   &autoDeploy,
			DeployBranch: "main",
			DeployScript: "./scripts/deploy.sh",
		},
	})
	p := &project.Project{ID: "proj_satisfied_test", Name: "dojo", RepoName: "dojo", DefaultBranch: "main", Metadata: meta}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())

	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    p.ID,
		Title:        "Fix thing",
		Instructions: "Fix the thing",
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{
		RunnerID: "runner-01", AgentName: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner-01", task.UpdateAttemptRequest{
		Status: task.AttemptStatusSucceeded,
	}); err != nil {
		t.Fatal(err)
	}
	appliedSHA := strings.Repeat("c", 40)
	blocked := task.TaskStatusBlocked
	branch := "task/" + created.ID
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner-01", task.UpdateTaskRequest{
		Status: &blocked, CommitSHA: &appliedSHA, BranchName: &branch,
	}); err != nil {
		t.Fatal(err)
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatal("could not load detail")
	}
	now := time.Now().UTC()
	started := now.Add(-2 * time.Hour)
	finished := now.Add(-time.Hour)
	detail.LatestAttempt.StartedAt = &started
	detail.LatestAttempt.FinishedAt = &finished

	receipt, _ := json.Marshal(task.DeploymentReceipt{
		Version: 1, TaskID: created.ID, AttemptID: att.ID,
		CommitSHA: appliedSHA, ReleaseSHA: appliedSHA,
		Environment: "production", Health: "healthy",
	})
	detail.Activities = append(detail.Activities, &task.TaskActivity{
		ID:           task.DeploymentReceiptID(created.ID, att.ID, appliedSHA),
		TaskID:       created.ID,
		AttemptID:    &att.ID,
		ActivityType: "deployment_verified",
		Author:       "cuan-deploy",
		Message:      string(receipt),
		CreatedAt:    now.Add(-90 * time.Minute),
	})
	recordRaw, _ := json.Marshal(reviewAssessmentRecord{
		RequestID:        "req-satisfied",
		InstructionsHash: task.LaunchInstructionsHash(detail.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(detail),
		Assessment: inboxReviewEvaluation{
			Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification",
			Finding: publicationGapUncontained, Explanation: publicationGapUncontained,
			Revision: "Verify the published result.",
		},
	})
	detail.Activities = append(detail.Activities, &task.TaskActivity{
		ID:           "assessment-satisfied",
		TaskID:       created.ID,
		AttemptID:    &att.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(recordRaw),
		CreatedAt:    now.Add(-time.Hour),
	})

	if obs := s.inboxReviewPublication(ctx, detail); obs == nil || !obs.Verified {
		t.Fatalf("precondition: publication must be observed verified, got %+v", obs)
	}
	if got, found := reviewAssessment(detail, ""); !found || !pendingPublicationFromAssessment(got) {
		t.Fatalf("precondition: saved pending-publication assessment must be found, found=%v got=%+v", found, got)
	}
	if s.recoverPendingAutoApplyRelease(ctx, detail) {
		t.Fatal("recoverPendingAutoApplyRelease must decline re-apply when publication is already satisfied")
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fresh.CompleteNote, "Auto-apply tidak dapat menggabungkan") {
		t.Fatalf("re-apply must not be attempted over satisfied publication, note: %q", fresh.CompleteNote)
	}
}
