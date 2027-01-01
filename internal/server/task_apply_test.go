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

	// Verify Watchdog live verification marker + auto-apply marker both normalize cleanly
	bothMarkersNote := initialNote + "\n\n🚀 Perubahan telah diverifikasi aktif pada rilis live (3eb07b2c).\n\n🚀 Perubahan telah berhasil diterapkan (Commit c57825ce). Verifikasi deployment production belum dikonfirmasi."
	_, err = svc.UpdateTask(ctx, created.ID, "system", task.UpdateTaskRequest{CompleteNote: &bothMarkersNote})
	if err != nil {
		t.Fatal(err)
	}
	detail, err = svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !inboxReviewEvidenceDigestMatches(detail, cleanDigest) {
		t.Fatal("expected inboxReviewEvidenceDigestMatches to normalize both live verification and applied markers")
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

type nativeInspLaunchStore struct {
	task.Store
	attemptID string
	launch    *task.TaskLaunch
}

func (s *nativeInspLaunchStore) LaunchForAttempt(ctx context.Context, attemptID string) (*task.TaskLaunch, error) {
	if attemptID == s.attemptID {
		return s.launch, nil
	}
	if reader, ok := s.Store.(task.AttemptLaunchStore); ok {
		return reader.LaunchForAttempt(ctx, attemptID)
	}
	return nil, nil
}

func TestAutoApplySkipsNativeReleaseInspectionAttempt(t *testing.T) {
	srv, taskSvc, taskID, merges := newNoDeployApplyFixture(t, true)
	ctx := context.Background()

	allowDeploy := "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nDeployable task."
	if _, err := taskSvc.UpdateTask(ctx, taskID, "owner", task.UpdateTaskRequest{Instructions: &allowDeploy}); err != nil {
		t.Fatal(err)
	}

	sourceCommit := strings.Repeat("b", 40)
	targetCommit := strings.Repeat("c", 40)
	srcAttempt, err := taskSvc.CreateAttempt(ctx, taskID, "owner", task.CreateAttemptRequest{RunnerID: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	zero := 0
	if _, err := taskSvc.UpdateAttemptStatus(ctx, srcAttempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded, ExitCode: &zero}); err != nil {
		t.Fatal(err)
	}

	d, err := taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	d.Task.SourceRoomID = "room-1"
	if err := taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	proof := task.LiveInspectionIntent{
		Purpose:          task.NativeReleaseInspection,
		SourceAttemptID:  srcAttempt.ID,
		SourceCommit:     sourceCommit,
		TargetCommit:     targetCommit,
		Repository:       "buchin/cuan",
		OwnerID:          "owner",
		RoomID:           "room-1",
		SourceRequestID:  "req-1",
		InstructionsHash: task.LaunchInstructionsHash(d.Instructions),
		ObservedAt:       now.Add(-2 * time.Minute),
	}
	proofRaw, _ := json.Marshal(proof)
	reqID := proof.RequestID(taskID)
	now = time.Now().UTC().Add(-time.Minute)
	inspLaunch := &task.TaskLaunch{
		ID:               task.LaunchID(taskID, reqID),
		TaskID:           taskID,
		ProjectID:        d.ProjectID,
		RequestID:        reqID,
		OwnerID:          "owner",
		RoomID:           "room-1",
		SourceRequestID:  "req-1",
		AgentID:          "agent",
		InstructionsHash: proof.InstructionsHash,
		Revision:         "Scope: read-only repository. Do not push. Do not deploy.\n" + task.LiveInspectionMarker + string(proofRaw),
		State:            "succeeded",
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}
	attID := "att_native_insp"
	if err := taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:        attID,
		TaskID:    taskID,
		AgentName: "agent",
		RunnerID:  "runner",
		Status:    task.AttemptStatusSucceeded,
		ExitCode:  &zero,
		CreatedAt: time.Now().UTC().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	srv.taskSvc = task.NewService(&nativeInspLaunchStore{
		Store:     taskSvc.Store(),
		attemptID: attID,
		launch:    inspLaunch,
	}, nil)
	td, _ := srv.taskSvc.GetTaskDetail(ctx, taskID)
	liveProof, liveErr := task.LiveInspectionForAttempt(ctx, srv.taskSvc.Store(), &td.Task, td.LatestAttempt.ID)
	if liveErr != nil || liveProof == nil || liveProof.Purpose != task.NativeReleaseInspection {
		t.Fatalf("fixture did not wire NativeReleaseInspection: proof=%v err=%v", liveProof, liveErr)
	}

	if srv.autoApplyAndDeployTask(ctx, taskID, d.ProjectID) {
		t.Fatal("autoApplyAndDeployTask must not re-apply a NativeReleaseInspection attempt")
	}
	if merges.Load() != 0 {
		t.Fatalf("expected 0 PR merges when LatestAttempt is NativeReleaseInspection, got %d", merges.Load())
	}
}

// Production regression (msg_be911c00...): the latest attempt is a read-only
// verifier bound to source commit bbbb.... Auto-apply must still merge the
// verified branch, but recording the merge commit over task.CommitSHA breaks
// the verifier's native source receipt and strands the task blocked behind
// contradicting reviews. The source identity is preserved; the applied
// commit stays in the completion note.
func TestAutoApplyPreservesSourceCommitForVerificationAttempt(t *testing.T) {
	srv, taskSvc, taskID, merges := newNoDeployApplyFixture(t, true)
	ctx := context.Background()

	allowDeploy := "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nDeployable task."
	if _, err := taskSvc.UpdateTask(ctx, taskID, "owner", task.UpdateTaskRequest{Instructions: &allowDeploy}); err != nil {
		t.Fatal(err)
	}

	sourceCommit := strings.Repeat("b", 40)
	srcAttempt, err := taskSvc.CreateAttempt(ctx, taskID, "owner", task.CreateAttemptRequest{RunnerID: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if _, err := taskSvc.UpdateAttemptStatus(ctx, srcAttempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded, ExitCode: &zero}); err != nil {
		t.Fatal(err)
	}
	checksSummary := "Project verification: go test ./... (exit 0)"
	rawChecks, _ := json.Marshal(task.RunnerVerificationRecord{Summary: checksSummary})
	if err := taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID: "verification:" + srcAttempt.ID, TaskID: taskID, AttemptID: &srcAttempt.ID,
		Author: "runner", ActivityType: task.ActivityTypeRunnerVerification,
		Message: string(rawChecks), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	d, err := taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	d.Task.SourceRoomID = "room-1"
	if err := taskSvc.Store().UpdateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	proof := task.VerificationIntent{
		SourceAttemptID:        srcAttempt.ID,
		SourceCommit:           sourceCommit,
		InstructionsHash:       task.LaunchInstructionsHash(d.Instructions),
		OwnerID:                "owner",
		RoomID:                 "room-1",
		SourceRequestID:        "req-1",
		AssessmentRequestID:    "req-assess",
		SourceVerificationHash: task.VerificationSummaryHash(checksSummary),
	}
	proofRaw, _ := json.Marshal(proof)
	reqID := task.VerificationRequestID(taskID, sourceCommit, srcAttempt.ID)
	now := time.Now().UTC()
	verifLaunch := &task.TaskLaunch{
		ID:               task.LaunchID(taskID, reqID),
		TaskID:           taskID,
		ProjectID:        d.ProjectID,
		RequestID:        reqID,
		OwnerID:          "owner",
		RoomID:           "room-1",
		SourceRequestID:  "req-1",
		AgentID:          "agent",
		InstructionsHash: proof.InstructionsHash,
		Revision:         "Scope: read-only repository. Do not push. Do not deploy.\n" + task.VerificationIntentMarker + string(proofRaw),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}
	attID := "att_verifier"
	if err := taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:        attID,
		TaskID:    taskID,
		AgentName: "agent",
		RunnerID:  "runner",
		Status:    task.AttemptStatusSucceeded,
		ExitCode:  &zero,
		CreatedAt: time.Now().UTC().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	for _, act := range []*task.TaskActivity{
		{ID: "verification-source:" + attID, TaskID: taskID, AttemptID: &attID, Author: "runner", ActivityType: "verification_source_verified", Message: sourceCommit, CreatedAt: time.Now().UTC()},
		{ID: "repository-scope:" + attID, TaskID: taskID, AttemptID: &attID, Author: "runner", ActivityType: "repository_scope_verified", NewStatus: "read_only", Message: "Runner verified unchanged repository state", CreatedAt: time.Now().UTC()},
	} {
		if err := taskSvc.Store().CreateActivity(ctx, act); err != nil {
			t.Fatal(err)
		}
	}
	srv.taskSvc = task.NewService(&nativeInspLaunchStore{
		Store:     taskSvc.Store(),
		attemptID: attID,
		launch:    verifLaunch,
	}, nil)
	td, _ := srv.taskSvc.GetTaskDetail(ctx, taskID)
	verifProof, verifErr := task.VerificationIntentForAttempt(ctx, srv.taskSvc.Store(), &td.Task, td.LatestAttempt.ID)
	if verifErr != nil || verifProof == nil || verifProof.SourceCommit != sourceCommit {
		t.Fatalf("fixture did not wire verification intent: proof=%v err=%v", verifProof, verifErr)
	}

	deployDone := make(chan struct{}, 1)
	coord := NewDeployCoordinator()
	coord.SetExecutor(func(context.Context, DeployJob) error {
		select {
		case deployDone <- struct{}{}:
		default:
		}
		return nil
	})
	srv.deployCoordinator = coord

	if !srv.autoApplyAndDeployTask(ctx, taskID, d.ProjectID) {
		t.Fatal("autoApplyAndDeployTask must merge the verified branch for a verification attempt")
	}
	select {
	case <-deployDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected DeployCoordinator executor to finish before test cleanup")
	}
	if merges.Load() != 1 {
		t.Fatalf("expected 1 PR merge, got %d", merges.Load())
	}
	after, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if after.CommitSHA != sourceCommit {
		t.Fatalf("auto-apply overwrote the verifier's source identity: CommitSHA=%s want %s", after.CommitSHA, sourceCommit)
	}
	if !strings.Contains(after.CompleteNote, "Perubahan telah berhasil diterapkan (Commit sha_no_deploy_123456)") {
		t.Fatalf("applied merge commit must stay recorded in the note, got: %q", after.CompleteNote)
	}
}

func TestAutoApplyAndDeployTaskSkipsManagedReleaseClaim(t *testing.T) {
	srv, taskSvc, taskID, merges := newNoDeployApplyFixture(t, true)
	ctx := context.Background()

	allowDeploy := "Cuan managed delegation v1.\nPublication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nAdd CSV export."
	sha := strings.Repeat("a", 40)
	branch := "cuan/task-managed"
	if _, err := taskSvc.UpdateTask(ctx, taskID, "owner", task.UpdateTaskRequest{
		Instructions: &allowDeploy,
		CommitSHA:    &sha,
		BranchName:   &branch,
	}); err != nil {
		t.Fatal(err)
	}
	attID := "att_managed_dev"
	zero := 0
	if err := taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:        attID,
		TaskID:    taskID,
		AgentName: "agent",
		RunnerID:  "runner",
		Status:    task.AttemptStatusSucceeded,
		ExitCode:  &zero,
		CreatedAt: time.Now().UTC().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "managed-release-claim:" + attID,
		TaskID:       taskID,
		AttemptID:    &attID,
		Author:       "runner",
		ActivityType: "managed_release_claim",
		Message:      "{}",
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if srv.autoApplyAndDeployTask(ctx, taskID, "project") {
		t.Fatal("autoApplyAndDeployTask must skip tasks owned by managed_release_claim")
	}
	if merges.Load() != 0 {
		t.Fatalf("expected 0 remote merges for managed_release_claim task, got %d", merges.Load())
	}
	after, err := taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after.CompleteNote, "Auto-apply tidak dapat menggabungkan") {
		t.Fatalf("must not stamp auto-apply failure note onto managed release task: %q", after.CompleteNote)
	}
	// A superseded older attempt's managed_release_claim must not block a newer
	// attempt with its own commit/PR from auto-applying.
	newerAttID := "att_newer_pr"
	if err := taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:        newerAttID,
		TaskID:    taskID,
		RunnerID:  "runner",
		Status:    task.AttemptStatusSucceeded,
		ExitCode:  &zero,
		CreatedAt: time.Now().UTC().Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.autoApplyAndDeployTask(ctx, taskID, "project") {
		t.Fatal("stale managed_release_claim on superseded attempt must not veto newer attempt auto-apply")
	}
}

func TestLatestAttemptAllowsAutoApplyAfterReadOnlyObservation(t *testing.T) {
	obsAttID := "att_obs_readonly"
	implAttID := "att_impl_ok"
	readOnlyActivity := &task.TaskActivity{
		ID:           "repository-observation:" + obsAttID,
		AttemptID:    &obsAttID,
		ActivityType: "repository_scope_observed",
		Message:      `{"policy":"` + task.ScopeAuditPolicy + `"}`,
	}

	// Production pattern (msg_fae19236 / PR #55): earlier implementation attempt
	// succeeded, then a read-only observation failed reporting that the PR was
	// still open. Auto-apply must remain eligible.
	d := &task.TaskDetailResponse{
		Attempts: []*task.TaskAttempt{
			{ID: implAttID, Kind: "execution", Status: task.AttemptStatusSucceeded},
			{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed},
		},
		LatestAttempt: &task.TaskAttempt{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed},
		Activities:    []*task.TaskActivity{readOnlyActivity},
	}
	if !latestAttemptAllowsAutoApply(d) {
		t.Fatal("expected read-only observation failure after succeeded implementation to allow auto-apply")
	}
	if got := taskRevisionAttemptCount(d); got != 1 {
		t.Fatalf("readonly-scope-v2 observer must not count against revision budget, got %d want 1", got)
	}

	// A failed *implementation* attempt must still block auto-apply.
	dFailedImpl := &task.TaskDetailResponse{
		Attempts: []*task.TaskAttempt{
			{ID: implAttID, Kind: "execution", Status: task.AttemptStatusSucceeded},
			{ID: "att_impl_fail", Kind: "execution", Status: task.AttemptStatusFailed},
		},
		LatestAttempt: &task.TaskAttempt{ID: "att_impl_fail", Kind: "execution", Status: task.AttemptStatusFailed},
	}
	if latestAttemptAllowsAutoApply(dFailedImpl) {
		t.Fatal("expected failed implementation attempt to block auto-apply")
	}

	// A read-only observation failure with NO prior succeeded implementation must still block.
	dNoImpl := &task.TaskDetailResponse{
		Attempts:      []*task.TaskAttempt{{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed}},
		LatestAttempt: &task.TaskAttempt{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed},
		Activities:    []*task.TaskActivity{readOnlyActivity},
	}
	if latestAttemptAllowsAutoApply(dNoImpl) {
		t.Fatal("expected read-only observation failure without succeeded implementation to block auto-apply")
	}

	// Production pattern (msg_fae19236 / PR #55): implementation commit passed
	// native checks (exit 0), then a later read-only observation recorded an
	// empty runner_verification summary. hasPassedChecksForCommit and
	// independentCodeReviewMissing must recognize the passed commit checks.
	sha := "ec4f3811c33b6ee219b9972501547329fd9c4086"
	dPassedEarlier := &task.TaskDetailResponse{
		Task: task.Task{
			ProjectID:         "proj_dojo",
			ExecutionCategory: task.ExecutionCategoryCode,
			RequiredStages:    []string{task.StageImplement, task.StagePublish},
			CommitSHA:         sha,
		},
		Attempts: []*task.TaskAttempt{
			{ID: implAttID, Kind: "execution", Status: task.AttemptStatusSucceeded},
			{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed},
		},
		LatestAttempt: &task.TaskAttempt{ID: obsAttID, Kind: "execution", Status: task.AttemptStatusFailed},
		Activities: []*task.TaskActivity{
			readOnlyActivity,
			{
				ID:           "runner-verif:" + implAttID,
				AttemptID:    &implAttID,
				ActivityType: task.ActivityTypeRunnerVerification,
				Message:      `{"summary":"Project verification: registered PHPUnit targets (exit 0)","changes":{"result_commit":"` + sha + `"}}`,
			},
			{
				ID:           "runner-verif:" + obsAttID,
				AttemptID:    &obsAttID,
				ActivityType: task.ActivityTypeRunnerVerification,
				Message:      `{"summary":""}`,
			},
		},
	}
	if !hasPassedChecksForCommit(dPassedEarlier) {
		t.Fatal("expected hasPassedChecksForCommit to recognize passed native checks on commit SHA")
	}
	var srv Server
	if srv.independentCodeReviewMissing(context.Background(), dPassedEarlier) {
		t.Fatal("expected independentCodeReviewMissing=false when verify stage is not required and commit already passed native checks")
	}

	// taskPublicationPolicy must resolve the succeeded implementation attempt's
	// policy (allow_push=true allow_deploy=true) instead of the read-only
	// observer attempt's clamped policy.
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)
	ctx := context.Background()
	taskID := "msg_dojo_pr55"
	roTask := &task.Task{
		ID:           taskID,
		ProjectID:    "proj_dojo",
		Title:        "PR #55",
		Status:       task.TaskStatusBlocked,
		Instructions: "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false",
	}
	if err := store.CreateTask(ctx, roTask); err != nil {
		t.Fatal(err)
	}
	zero := 0
	roAttID := task.AttemptRequestID(taskID, "req_ro")
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: implAttID, TaskID: taskID, RunnerID: "runner", Kind: "execution", Status: task.AttemptStatusSucceeded, ExitCode: &zero, CreatedAt: time.Now().UTC().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: roAttID, TaskID: taskID, RunnerID: "runner", Kind: "execution", Status: task.AttemptStatusFailed, ExitCode: &zero, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID: taskID, ProjectID: "proj_dojo", RequestID: "req_ro",
		OwnerID: "owner", RoomID: "room_ro", SourceRequestID: "req_ro", AgentID: "agent_cuan",
		InstructionsHash: task.LaunchInstructionsHash(roTask.Instructions),
		Revision:         "Read-only inspection scope: do not modify repository, push, merge, or deploy.",
		CreatedAt:        time.Now().UTC(), AvailableAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	roObsActivity := &task.TaskActivity{
		ID:           "repository-observation:" + roAttID,
		TaskID:       taskID,
		AttemptID:    &roAttID,
		ActivityType: "repository_scope_observed",
		Message:      `{"policy":"` + task.ScopeAuditPolicy + `"}`,
	}
	srv.taskSvc = svc
	detail, err := svc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	detail.Activities = append(detail.Activities, roObsActivity)
	policy, err := srv.taskPublicationPolicy(ctx, detail)
	if err != nil {
		t.Fatalf("taskPublicationPolicy failed: %v", err)
	}
	if policy.ReadOnlyRepository || policy.DenyPush || policy.DenyDeploy {
		t.Fatalf("expected implementation attempt policy to allow push/deploy, got: %+v", policy)
	}
}
