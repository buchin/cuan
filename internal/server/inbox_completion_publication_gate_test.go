package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// A code result on a publish-capable, auto-deploy project must not reach Done
// without a verifiable result commit and a verified release. Projects without a
// publication channel, projects with auto-deploy disabled, and non-code work
// keep their normal completion path.
func TestInboxCompletionGateRequiresVerifiablePublicationMetadata(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		category string
		auto     bool
		repo     string
		commit   string
		wantGate bool
	}{
		{name: "auto-deploy code missing commit", category: task.ExecutionCategoryCode, auto: true, repo: "https://github.com/buchin/cuan", commit: "", wantGate: true},
		{name: "auto-deploy code unknown release", category: task.ExecutionCategoryCode, auto: true, repo: "https://github.com/buchin/cuan", commit: strings.Repeat("c", 40), wantGate: true},
		{name: "auto-deploy disabled", category: task.ExecutionCategoryCode, auto: false, repo: "https://github.com/buchin/cuan", commit: "", wantGate: false},
		{name: "non-code ops task", category: task.ExecutionCategoryOps, auto: true, repo: "https://github.com/buchin/cuan", commit: "", wantGate: false},
		{name: "no publication channel", category: task.ExecutionCategoryCode, auto: true, repo: "", commit: "", wantGate: false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			s, _, _, _ := inboxFixture(t)
			projects := project.NewMemoryStore()
			metadata := []byte(`{"cuan_settings":{"auto_deploy":false}}`)
			if scenario.auto {
				metadata = registeredReleaseMetadata(t)
			}
			if err := projects.CreateProject(ctx, &project.Project{ID: "gate-project", Name: "Gate", RepoURL: scenario.repo, Metadata: metadata}); err != nil {
				t.Fatal(err)
			}
			s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
			d := &task.TaskDetailResponse{
				Task:          task.Task{ID: "gate-task", ProjectID: "gate-project", Title: "Implement and deploy", ExecutionCategory: scenario.category, CommitSHA: scenario.commit, Instructions: "Implement and deploy the approved feature."},
				ResultKind:    "implementation",
				LatestAttempt: &task.TaskAttempt{ID: "gate-attempt", TaskID: "gate-task", Status: task.AttemptStatusSucceeded, CreatedAt: time.Now().UTC()},
			}
			if err := s.taskSvc.Store().CreateTask(ctx, &d.Task); err != nil {
				t.Fatal(err)
			}
			if err := s.taskSvc.Store().CreateAttempt(ctx, d.LatestAttempt); err != nil {
				t.Fatal(err)
			}
			if got := s.completionPublicationUnverified(ctx, d); got != scenario.wantGate {
				t.Fatalf("completion gate = %v, want %v", got, scenario.wantGate)
			}
		})
	}
}
