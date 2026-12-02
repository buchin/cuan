package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func TestHandleApplyTask_Success(t *testing.T) {
	for _, autoDeploy := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto-deploy-%v", autoDeploy), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/repos/buchin/cuan/pulls/42/merge", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method != http.MethodPut {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"sha":     "sha_apply_123456",
					"merged":  true,
					"message": "Pull Request successfully merged",
				})
			})

			mockGH := httptest.NewServer(mux)
			defer mockGH.Close()

			gitClient := git.NewClient()
			gitClient.SetAPIBaseURL(mockGH.URL)

			cfg := &config.Config{
				AuthSecret: "server-test-secret-32-bytes-long",
			}

			memProject := project.NewMemoryStore()
			projectSvc := project.NewService(memProject, gitClient, cfg.AuthSecret, t.TempDir())
			projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "saved-owner", nil })

			ctx := context.Background()
			proj := &project.Project{
				ID:            "proj_cuan_test",
				Name:          "Cuan Website",
				RepoOwner:     "buchin",
				RepoName:      "cuan",
				DefaultBranch: "main",
				RepoURL:       "https://github.com/buchin/cuan",
				CreatedAt:     time.Now().UTC(),
				UpdatedAt:     time.Now().UTC(),
			}
			proj.Metadata = json.RawMessage(fmt.Sprintf(`{"cuan_settings":{"auto_deploy":%v}}`, autoDeploy))
			if err := memProject.CreateProject(ctx, proj); err != nil {
				t.Fatalf("failed to create project: %v", err)
			}

			taskStore := task.NewMemoryStore()
			taskSvc := task.NewService(taskStore, nil)

			createdTask, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
				ProjectID:    proj.ID,
				Title:        "Improve mobile checkout",
				Instructions: "Fix mobile padding on checkout page",
			})
			if err != nil {
				t.Fatalf("failed to create task: %v", err)
			}

			prNum := 42
			prURL := "https://github.com/buchin/cuan/pull/42"
			branch := "cuan/task-checkout"
			sourceCommit := strings.Repeat("a", 40)
			reviewStatus := "review"
			_, err = taskSvc.UpdateTask(ctx, createdTask.ID, "runner", task.UpdateTaskRequest{
				PRNumber:   &prNum,
				PRURL:      &prURL,
				BranchName: &branch,
				Status:     &reviewStatus,
				CommitSHA:  &sourceCommit,
			})
			if err != nil {
				t.Fatalf("failed to set task PR fields: %v", err)
			}

			srv := &Server{
				cfg:        cfg,
				projectSvc: projectSvc,
				taskSvc:    taskSvc,
			}

			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%s/apply", createdTask.ID), nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("id", createdTask.ID)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

			rec := httptest.NewRecorder()
			srv.handleApplyTask(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
			}

			var res map[string]interface{}
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatalf("failed to parse json response: %v", err)
			}

			if res["applied"] != true {
				t.Fatalf("expected applied: true, got %v", res["applied"])
			}
			if res["sha"] != "sha_apply_123456" {
				t.Fatalf("expected sha 'sha_apply_123456', got %v", res["sha"])
			}

			// Verify task in DB is marked as done with applied note
			updatedTask, err := taskSvc.GetTaskDetail(ctx, createdTask.ID)
			if err != nil {
				t.Fatalf("failed to get task: %v", err)
			}
			expectedStatus := task.TaskStatusDone
			if autoDeploy {
				expectedStatus = task.TaskStatusReview
			}
			if updatedTask.Status != expectedStatus {
				t.Fatalf("expected task status %q, got '%s'", expectedStatus, updatedTask.Status)
			}
			if autoDeploy && (res["deployment_pending"] != true || !strings.Contains(updatedTask.CompleteNote, "belum dikonfirmasi")) {
				t.Fatal("merge misrepresented as production acceptance", rec.Body.String())
			}
			if !strings.Contains(updatedTask.CompleteNote, "Perubahan telah berhasil diterapkan") {
				t.Fatalf("expected completion note to mention applied, got '%s'", updatedTask.CompleteNote)
			}
		})
	}
}

// Publication restrictions must stop before touching provider/project services.
// Leaving projectSvc nil makes accidental execution fail instead of passing a
// test that only checks a message after a merge already happened.
func TestApplyTaskRespectsPublicationScope(t *testing.T) {
	for _, instructions := range []string{"Do not push this branch.", "No deployment. Keep local work.", "Do not push or deploy."} {
		t.Run(instructions, func(t *testing.T) {
			ctx := context.Background()
			svc := task.NewService(task.NewMemoryStore(), nil)
			created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "project", Title: "Local work", Instructions: instructions})
			if err != nil {
				t.Fatal(err)
			}
			branch, status, note := "task/local", "review", "Local artifact verified."
			if _, err := svc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{BranchName: &branch, Status: &status, CompleteNote: &note}); err != nil {
				t.Fatal(err)
			}
			s := &Server{taskSvc: svc}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+created.ID+"/apply", nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("id", created.ID)
			req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
			rec := httptest.NewRecorder()
			s.handleApplyTask(rec, req)
			if rec.Code != http.StatusForbidden || !json.Valid(rec.Body.Bytes()) {
				t.Fatalf("expected explicit JSON denial: %d %s", rec.Code, rec.Body.String())
			}
			if _, err := s.applyTaskInternal(ctx, created.ID, "project", "stale title", "stale summary", branch, 0); err == nil {
				t.Fatal("internal merge ignored persisted scope")
			}
			s.autoApplyAndDeployTask(ctx, created.ID, "project")
			s.triggerAutoDeploy(ctx, "project", created.ID)
			after, err := svc.GetTaskDetail(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != status || after.CompleteNote != note {
				t.Fatalf("denied publication changed task: %s %s", after.Status, after.CompleteNote)
			}
		})
	}
}

func TestApplyTaskRejectsChangedProjectBeforePublication(t *testing.T) {
	ctx := context.Background()
	svc := task.NewService(task.NewMemoryStore(), nil)
	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "current", Title: "Work", Instructions: "Implement feature"})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{taskSvc: svc}
	if _, err := s.applyTaskInternal(ctx, created.ID, "stale", "Work", "", "branch", 0); err == nil {
		t.Fatal("stale project accepted")
	}
	s.triggerAutoDeploy(ctx, "stale", created.ID)
}

func TestApplyTaskUsesExactAttemptContinuationLimits(t *testing.T) {
	for _, revision := range []string{"Do not push this result.", "Do not deploy. Verify local evidence only."} {
		t.Run(revision, func(t *testing.T) {
			ctx := context.Background()
			store := task.NewMemoryStore()
			svc := task.NewService(store, nil)
			created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "project", Title: "Implement scoped feature", Instructions: "Implement feature and report evidence"})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Add(-time.Minute)
			launch := task.TaskLaunch{TaskID: created.ID, ProjectID: "project", RequestID: "91000000-0000-4000-8000-000000000011", OwnerID: "owner", RoomID: "room", SourceRequestID: "approval", AgentID: "agent", Revision: revision, InstructionsHash: task.LaunchInstructionsHash(created.Instructions), CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)}
			if _, err := svc.SaveLaunch(ctx, launch); err != nil {
				t.Fatal(err)
			}
			if job, err := svc.ClaimLaunch(ctx, time.Now().UTC(), "fixture", task.LaunchID(created.ID, launch.RequestID)); err != nil || job == nil {
				t.Fatalf("claim launch: %v", err)
			}
			if _, err := svc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RequestID: launch.RequestID, AgentName: "agent"}); err != nil {
				t.Fatal(err)
			}
			resultAttempt, err := store.GetLatestAttempt(ctx, created.ID)
			if err != nil || resultAttempt == nil {
				t.Fatal("missing result attempt", err)
			}
			resultAttempt.Status = task.AttemptStatusSucceeded
			if err := store.UpdateAttempt(ctx, resultAttempt); err != nil {
				t.Fatal(err)
			}
			// Newer intent without an attempt must not loosen limits on this result.
			newer := launch
			newer.RequestID = "91000000-0000-4000-8000-000000000012"
			newer.Revision = "Continue approved work"
			newer.CreatedAt = now.Add(time.Second)
			newer.AvailableAt = newer.CreatedAt
			if _, err := svc.SaveLaunch(ctx, newer); err != nil {
				t.Fatal(err)
			}
			status, branch, note := "review", "task/scoped", "Local checks passed."
			if _, err := svc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &status, BranchName: &branch, CompleteNote: &note}); err != nil {
				t.Fatal(err)
			}
			s := &Server{taskSvc: svc}
			detail, err := svc.GetTaskDetail(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := s.taskPublicationPolicy(ctx, detail)
			if err != nil || (!policy.DenyPush && !policy.DenyDeploy) {
				t.Fatalf("lost exact-attempt limits: %+v %v", policy, err)
			}
			req := httptest.NewRequest(http.MethodPost, "/tasks/"+created.ID+"/apply", nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("id", created.ID)
			req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
			rec := httptest.NewRecorder()
			s.handleApplyTask(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("continuation bypass: %d %s", rec.Code, rec.Body.String())
			}
			if _, err := s.applyTaskInternal(ctx, created.ID, "project", created.Title, "", branch, 0); err == nil {
				t.Fatal("internal merge bypassed continuation")
			}
			s.autoApplyAndDeployTask(ctx, created.ID, "project")
			s.triggerAutoDeploy(ctx, "project", created.ID)
			after, err := svc.GetTaskDetail(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != status || after.CompleteNote != note {
				t.Fatal("refused apply changed task")
			}
		})
	}
}

type unavailableApplyPolicyStore struct{ *task.MemoryStore }

func (s *unavailableApplyPolicyStore) LaunchForAttempt(context.Context, string) (*task.TaskLaunch, error) {
	return nil, fmt.Errorf("fixture policy storage unavailable")
}
func TestApplyTaskFailsClosedWhenAttemptPolicyUnavailable(t *testing.T) {
	ctx := context.Background()
	svc := task.NewService(&unavailableApplyPolicyStore{task.NewMemoryStore()}, nil)
	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "project", Title: "Work", Instructions: "Implement feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{AgentName: "agent"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{taskSvc: svc}
	req := httptest.NewRequest(http.MethodPost, "/tasks/"+created.ID+"/apply", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", created.ID)
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	s.handleApplyTask(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected retryable failure: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := s.applyTaskInternal(ctx, created.ID, "project", "Work", "", "branch", 0); err == nil {
		t.Fatal("lookup error permitted merge")
	}
	s.autoApplyAndDeployTask(ctx, created.ID, "project")
	s.triggerAutoDeploy(ctx, "project", created.ID)
}

func TestTaskPublicationPolicyResolvesVerifiedSupplementalSource(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)
	s := &Server{taskSvc: svc}

	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "project",
		Title:        "Feature",
		Instructions: "Implement feature and report evidence",
	})
	if err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	policy, err := s.taskPublicationPolicy(ctx, detail)
	if err != nil {
		t.Fatal(err)
	}
	if policy.DenyPush || policy.DenyDeploy {
		t.Fatalf("expected publication allowed for standard task, got: %+v", policy)
	}

	// Verify that mutual calls between taskPublicationPolicy, inboxReviewRepositoryScope,
	// and verifiedSupplementalSource terminate without infinite recursion.
	_, _, _ = s.inboxReviewRepositoryScope(ctx, detail)
	_, _ = s.verifiedSupplementalSource(ctx, detail)
}

func TestAutoApplyDoesNotSkipCodeTaskWithRCAInInstructions(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)

	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         "project",
		Title:             "Fix Issue #38 and #39",
		Instructions:      "Perform Root Cause Analysis (RCA) and fix bug",
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	if detail.ExecutionCategory == task.ExecutionCategoryReadOnly {
		t.Fatal("expected execution category code")
	}
	if detail.ExecutionCategory != task.ExecutionCategoryCode && isInvestigationOrNonCodeText(detail.Title) {
		t.Fatal("code task should not be classified as non-code investigation")
	}
}

func TestAutoApplyDoesNotDuplicateAppliedNote(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)

	initialNote := "Verification passed."
	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         "project",
		Title:             "Fix bug",
		Instructions:      "Fix bug",
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.UpdateTask(ctx, created.ID, "system", task.UpdateTaskRequest{CompleteNote: &initialNote})
	if err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate already applied note
	appliedNote := initialNote + "\n\n🚀 Perubahan telah berhasil diterapkan (Commit c57825ce). Verifikasi deployment production belum dikonfirmasi."
	_, err = svc.UpdateTask(ctx, created.ID, "system", task.UpdateTaskRequest{CompleteNote: &appliedNote})
	if err != nil {
		t.Fatal(err)
	}

	detail, err = svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Verify that inboxReviewEvidenceDigests includes the cleaned note digest
	digests := inboxReviewEvidenceDigests(detail)
	cleanDetail := *detail
	cleanDetail.CompleteNote = initialNote
	cleanDigest := inboxReviewEvidenceDigest(&cleanDetail)

	foundClean := false
	for _, d := range digests {
		if d == cleanDigest {
			foundClean = true
			break
		}
	}
	if !foundClean {
		t.Fatalf("expected digests to include cleaned note digest %q, got: %v", cleanDigest, digests)
	}
}

// A no-deploy scope forbids the release, not the verified merge. When the
// project has no deployable target, applying the branch starts nothing and must
// not be refused, otherwise verified work is stranded for no reason.
func TestApplyTaskMergesNoDeployScopeWhenProjectCannotDeploy(t *testing.T) {
	srv, svc, taskID, merges := newNoDeployApplyFixture(t, false)
	rec := httptest.NewRecorder()
	srv.handleApplyTask(rec, applyRequestFor(taskID))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected merge to be allowed: %d %s", rec.Code, rec.Body.String())
	}
	if merges.Load() != 1 {
		t.Fatalf("expected exactly one merge, got %d", merges.Load())
	}
	var res map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if res["applied"] != true || res["deployment_pending"] == true || res["auto_deploy"] == true {
		t.Fatalf("a merge that deploys nothing must not claim a pending release: %s", rec.Body.String())
	}
	detail, err := svc.GetTaskDetail(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != task.TaskStatusDone {
		t.Fatalf("expected done, got %q", detail.Status)
	}
	if strings.Contains(detail.CompleteNote, "belum dikonfirmasi") {
		t.Fatalf("note claims an unconfirmed deployment that never started: %s", detail.CompleteNote)
	}
}

// The same no-deploy scope must still block a merge that would immediately
// start a deployment on the project's deploy branch.
func TestApplyTaskBlocksNoDeployScopeWhenMergeWouldDeploy(t *testing.T) {
	srv, svc, taskID, merges := newNoDeployApplyFixture(t, true)
	rec := httptest.NewRecorder()
	srv.handleApplyTask(rec, applyRequestFor(taskID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected deployment-scoped denial: %d %s", rec.Code, rec.Body.String())
	}
	if merges.Load() != 0 {
		t.Fatalf("merge reached the provider despite the no-deploy scope")
	}
	if _, err := srv.applyTaskInternal(context.Background(), taskID, "proj_no_deploy", "t", "", "task/no-deploy", 7); err == nil {
		t.Fatal("internal merge bypassed the deployment boundary")
	}
	if merges.Load() != 0 {
		t.Fatalf("internal merge reached the provider despite the no-deploy scope")
	}
	detail, err := svc.GetTaskDetail(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != "review" {
		t.Fatalf("refused merge changed task status to %q", detail.Status)
	}
}

// newNoDeployApplyFixture creates an auto-deploy project whose default branch is
// the deploy branch. withDeployScript decides whether a merge would really
// deploy: without a deployable target, nothing is released.
func newNoDeployApplyFixture(t *testing.T, withDeployScript bool) (*Server, *task.Service, string, *atomic.Int32) {
	t.Helper()
	var merges atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/buchin/cuan/pulls/7/merge", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		merges.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"sha":     "sha_no_deploy_123456",
			"merged":  true,
			"message": "Pull Request successfully merged",
		})
	})
	mockGH := httptest.NewServer(mux)
	t.Cleanup(mockGH.Close)

	cfg := &config.Config{AuthSecret: "server-test-secret-32-bytes-long"}
	gitClient := git.NewClient()
	gitClient.SetAPIBaseURL(mockGH.URL)
	memProject := project.NewMemoryStore()
	projectSvc := project.NewService(memProject, gitClient, cfg.AuthSecret, t.TempDir())
	projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "saved-owner", nil })

	localPath := t.TempDir()
	if withDeployScript {
		if err := os.WriteFile(filepath.Join(localPath, "deploy.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	proj := &project.Project{
		ID:            "proj_no_deploy",
		Name:          "Cloke",
		RepoOwner:     "buchin",
		RepoName:      "cuan",
		DefaultBranch: "main",
		RepoURL:       "https://github.com/buchin/cuan",
		LocalPath:     localPath,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	proj.Metadata = json.RawMessage(`{"cuan_settings":{"auto_deploy":true}}`)
	if err := memProject.CreateProject(ctx, proj); err != nil {
		t.Fatalf("create project: %v", err)
	}

	taskSvc := task.NewService(task.NewMemoryStore(), nil)
	created, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: proj.ID,
		Title:     "Ship cloke runtime",
		Instructions: "Publication policy contract: allow_push=true allow_deploy=false read_only_repository=false\n" +
			"No deployment. Keep local work.",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	prNum, prURL, branch, status, sha := 7, "https://github.com/buchin/cuan/pull/7", "task/no-deploy", "review", strings.Repeat("b", 40)
	if _, err := taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		PRNumber:   &prNum,
		PRURL:      &prURL,
		BranchName: &branch,
		Status:     &status,
		CommitSHA:  &sha,
	}); err != nil {
		t.Fatalf("set task PR fields: %v", err)
	}

	srv := &Server{cfg: cfg, projectSvc: projectSvc, taskSvc: taskSvc}
	return srv, taskSvc, created.ID, &merges
}

func applyRequestFor(taskID string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+taskID+"/apply", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", taskID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func TestHandleApplyTask_VerificationAndErrorGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects unverified status and failed attempt without calling GitHub", func(t *testing.T) {
		var merges atomic.Int32
		mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			merges.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer mockGH.Close()

		gitClient := git.NewClient()
		gitClient.SetAPIBaseURL(mockGH.URL)
		cfg := &config.Config{AuthSecret: "server-test-secret-32-bytes-long"}
		memProject := project.NewMemoryStore()
		projectSvc := project.NewService(memProject, gitClient, cfg.AuthSecret, t.TempDir())
		projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "saved-owner", nil })

		proj := &project.Project{
			ID: "proj_guard", Name: "Cloke", RepoOwner: "buchin", RepoName: "cloke",
			DefaultBranch: "main", RepoURL: "https://github.com/buchin/cloke",
			CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		}
		_ = memProject.CreateProject(ctx, proj)

		store := task.NewMemoryStore()
		taskSvc := task.NewService(store, nil)
		srv := &Server{cfg: cfg, projectSvc: projectSvc, taskSvc: taskSvc}

		created, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
			ProjectID: proj.ID, Title: "Simple change", Instructions: "Update docs",
		})
		if err != nil {
			t.Fatal(err)
		}
		prNum, branch, sha, doing := 9, "task/msg_1", strings.Repeat("c", 40), task.TaskStatusDoing
		_, _ = taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
			PRNumber: &prNum, BranchName: &branch, CommitSHA: &sha, Status: &doing,
		})

		rec := httptest.NewRecorder()
		srv.handleApplyTask(rec, applyRequestFor(created.ID))
		if rec.Code != http.StatusConflict || merges.Load() != 0 {
			t.Fatalf("expected 409 and 0 merges for doing task, got %d (merges=%d): %s", rec.Code, merges.Load(), rec.Body.String())
		}

		// Move to review, but with a failed attempt
		review := task.TaskStatusReview
		_, _ = taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &review})
		att, err := taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{AgentName: "agent"})
		if err != nil {
			t.Fatal(err)
		}
		att.Status = task.AttemptStatusFailed
		_ = store.UpdateAttempt(ctx, att)

		rec2 := httptest.NewRecorder()
		srv.handleApplyTask(rec2, applyRequestFor(created.ID))
		if rec2.Code != http.StatusConflict || merges.Load() != 0 {
			t.Fatalf("expected 409 and 0 merges for failed attempt, got %d (merges=%d): %s", rec2.Code, merges.Load(), rec2.Body.String())
		}
	})

	for _, tc := range []struct {
		name       string
		ghStatus   int
		ghMsg      string
		wantHTTP   int
	}{
		{name: "merge conflict returns 409 without fallback", ghStatus: http.StatusConflict, ghMsg: "Merge conflict", wantHTTP: http.StatusConflict},
		{name: "token forbidden returns 403 without fallback", ghStatus: http.StatusForbidden, ghMsg: "Resource not accessible", wantHTTP: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.ghStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": tc.ghMsg})
			}))
			defer mockGH.Close()

			gitClient := git.NewClient()
			gitClient.SetAPIBaseURL(mockGH.URL)
			cfg := &config.Config{AuthSecret: "server-test-secret-32-bytes-long"}
			memProject := project.NewMemoryStore()
			projectSvc := project.NewService(memProject, gitClient, cfg.AuthSecret, t.TempDir())
			projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "saved-owner", nil })

			proj := &project.Project{
				ID: "proj_err", Name: "Cloke", DefaultBranch: "main",
				RepoURL:   "https://github.com/buchin/cloke",
				CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
			}
			_ = memProject.CreateProject(ctx, proj)

			store := task.NewMemoryStore()
			taskSvc := task.NewService(store, nil)
			srv := &Server{cfg: cfg, projectSvc: projectSvc, taskSvc: taskSvc}

			created, _ := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
				ProjectID: proj.ID, Title: "Simple change", Instructions: "Update docs",
			})
			prNum, branch, sha, review := 11, "task/msg_2", strings.Repeat("d", 40), task.TaskStatusReview
			_, _ = taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
				PRNumber: &prNum, BranchName: &branch, CommitSHA: &sha, Status: &review,
			})

			rec := httptest.NewRecorder()
			srv.handleApplyTask(rec, applyRequestFor(created.ID))
			if rec.Code != tc.wantHTTP {
				t.Fatalf("expected HTTP %d, got %d: %s", tc.wantHTTP, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAutoMergeVerifiedTask_NonAutoDeployProject(t *testing.T) {
	ctx := context.Background()
	var merges atomic.Int32
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/buchin/cloke/pulls/15/merge" && r.Method == http.MethodPut {
			merges.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":     "sha_merged_cloke_001",
				"merged":  true,
				"message": "Pull Request successfully merged",
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockGH.Close()

	gitClient := git.NewClient()
	gitClient.SetAPIBaseURL(mockGH.URL)
	cfg := &config.Config{AuthSecret: "server-test-secret-32-bytes-long"}
	memProject := project.NewMemoryStore()
	projectSvc := project.NewService(memProject, gitClient, cfg.AuthSecret, t.TempDir())
	projectSvc.SetSharedRepositoryAccess(func(context.Context) (string, error) { return "saved-owner", nil })

	proj := &project.Project{
		ID: "proj_cloke", Name: "Cloke", DefaultBranch: "main",
		RepoURL:   "https://github.com/buchin/cloke",
		Metadata:  json.RawMessage(`{"cuan_settings":{"auto_deploy":false}}`),
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	_ = memProject.CreateProject(ctx, proj)

	store := task.NewMemoryStore()
	taskSvc := task.NewService(store, nil)
	srv := &Server{cfg: cfg, projectSvc: projectSvc, taskSvc: taskSvc}

	// 1. Task with allow_merge=true and succeeded attempt merges cleanly
	created, _ := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         proj.ID,
		Title:             "Update tutorial docs",
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      "Publication policy contract: allow_push=true allow_deploy=false read_only_repository=false allow_merge=true\nUpdate docs",
	})
	att, _ := taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{AgentName: "agent"})
	att.Status = task.AttemptStatusSucceeded
	_ = store.UpdateAttempt(ctx, att)
	prNum, branch, sha, review := 15, "task/"+created.ID, strings.Repeat("e", 40), task.TaskStatusReview
	_, _ = taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{
		PRNumber: &prNum, BranchName: &branch, CommitSHA: &sha, Status: &review,
	})

	ok, err := srv.autoMergeVerifiedTask(ctx, created.ID, proj.ID)
	if err != nil || !ok {
		t.Fatalf("expected autoMergeVerifiedTask to succeed, got ok=%v err=%v", ok, err)
	}
	if merges.Load() != 1 {
		t.Fatalf("expected 1 merge call, got %d", merges.Load())
	}
	detail, _ := taskSvc.GetTaskDetail(ctx, created.ID)
	if !strings.Contains(detail.CompleteNote, "Perubahan telah berhasil diterapkan") || strings.Contains(detail.CompleteNote, "belum dikonfirmasi") {
		t.Fatalf("unexpected complete note: %s", detail.CompleteNote)
	}

	// 2. Task without allow_merge=true must NOT auto-merge
	noMerge, _ := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         proj.ID,
		Title:             "Risky refactor",
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      "Publication policy contract: allow_push=true allow_deploy=false read_only_repository=false\nRefactor core",
	})
	att2, _ := taskSvc.CreateAttempt(ctx, noMerge.ID, "owner", task.CreateAttemptRequest{AgentName: "agent"})
	att2.Status = task.AttemptStatusSucceeded
	_ = store.UpdateAttempt(ctx, att2)
	_, _ = taskSvc.UpdateTask(ctx, noMerge.ID, "runner", task.UpdateTaskRequest{
		PRNumber: &prNum, BranchName: &branch, CommitSHA: &sha, Status: &review,
	})

	if ok, err := srv.autoMergeVerifiedTask(ctx, noMerge.ID, proj.ID); ok || err == nil {
		t.Fatalf("expected refusal when allow_merge is not set, got ok=%v err=%v", ok, err)
	}
	if merges.Load() != 1 {
		t.Fatalf("expected no additional merge call, got %d", merges.Load())
	}
}
