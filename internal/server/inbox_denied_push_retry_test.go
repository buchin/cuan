package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// A task whose approved scope forbids pushing can never be published by
// auto-apply: no review or release changes that. The release sweep used to
// retry such a task forever, re-queuing and re-blocking it every 30s
// (production: msg_52d5fe4d was skipped by AutoDeploy for hours). The recovery
// entry point must decline up front instead of attempt-then-fail in a loop.
func TestRecoveryRefusesDeniedPushTask(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	proj, err := s.projectSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         proj.ID,
		Title:             "Investigate only",
		Instructions:      "Investigate current state. Do not push. Do not deploy.",
		Status:            task.TaskStatusQueued,
		ExecutionCategory: task.ExecutionCategoryReadOnly,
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

	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatal("could not load detail")
	}
	policy, err := s.taskPublicationPolicy(ctx, detail)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.DenyPush {
		t.Fatalf("precondition: read-only scope must DenyPush, got %+v", policy)
	}
	if s.recoverPendingAutoApplyRelease(ctx, detail) {
		t.Fatal("recoverPendingAutoApplyRelease must not auto-apply a denied-push task")
	}
}
