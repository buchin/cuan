package runner

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// auto_deploy is a promise to publish and then prove the live revision. A project
// with no repository channel cannot publish, so the obligation is unsatisfiable
// and every code task on it ends blocked no matter what the agent does. The
// seeded repo-less Default project is exactly this case: auto-deploy defaults to
// on, so work there could never complete.
func TestClaimDisablesAutoDeployWithoutPublicationChannel(t *testing.T) {
	cases := []struct {
		name     string
		repoURL  string
		settings string
		want     bool
	}{
		{name: "no repo, auto_deploy unset (defaults on)", repoURL: "", settings: `{}`, want: false},
		// A bare project-level auto_deploy toggle without any live deploy channel
		// must not impose an impossible deployment receipt gate.
		{name: "no repo, auto_deploy on without live deploy channel", repoURL: "", settings: `{"cuan_settings":{"auto_deploy":true}}`, want: false},
		{name: "with repo only, auto_deploy on without live deploy channel", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":true}}`, want: false},
		{name: "with deploy_script, auto_deploy on", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":true,"deploy_script":"./deploy.sh"}}`, want: true},
		{name: "with managed release, auto_deploy on", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":true,"environment":"CUAN_MANAGED_RELEASE=1"}}`, want: true},
		{name: "with repo and deploy_script, auto_deploy explicitly off", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":false,"deploy_script":"./deploy.sh"}}`, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := task.NewMemoryStore()
			tasks := task.NewService(store, nil)

			created, err := tasks.CreateTask(ctx, "owner", task.CreateTaskRequest{
				Title: "Do the work", ProjectID: "project",
				Instructions:      "Implement the approved change.",
				ExecutionCategory: task.ExecutionCategoryCode,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tasks.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "fixture", AgentName: "agent"}); err != nil {
				t.Fatal(err)
			}

			finder := &mockProjectFinder{projects: map[string]*project.ProjectResponse{
				"project": {ID: "project", RepoURL: tc.repoURL, Metadata: json.RawMessage(tc.settings)},
			}}
			svc := NewService(NewMemoryStore(store), store, finder)
			claim, err := svc.Claim(ctx, ClaimTaskRequest{RunnerID: "fixture"}, time.Minute)
			if err != nil || !claim.Claimed {
				t.Fatalf("claim failed: %v %+v", err, claim)
			}
			if claim.AutoDeploy != tc.want {
				t.Fatalf("auto_deploy = %v, want %v (repo_url=%q)", claim.AutoDeploy, tc.want, tc.repoURL)
			}
		})
	}
}

// The full chain that production actually exercises: a repo-less project, a task
// whose instructions carry a frozen guidance snapshot, and a claim. The snapshot
// used to materialise the "on when unset" default into an explicit true, which
// made the project look like it had asked to deploy.
func TestClaimOnRepoLessProjectWithSnapshotDoesNotOweDeployment(t *testing.T) {
	ctx := context.Background()
	projects := project.NewMemoryStore()
	svc := project.NewService(projects, nil, "fixture", t.TempDir())
	if _, err := svc.EnsureDefault(ctx); err != nil {
		t.Fatal(err)
	}
	original, err := svc.Get(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	instructions := project.SnapshotProjectGuidance("Do the work", original)

	store := task.NewMemoryStore()
	tasks := task.NewService(store, nil)
	created, err := tasks.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title: "Do the work", ProjectID: "default", Instructions: instructions,
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "fixture", AgentName: "agent"}); err != nil {
		t.Fatal(err)
	}

	r := NewService(NewMemoryStore(store), store, svc)
	claim, err := r.Claim(ctx, ClaimTaskRequest{RunnerID: "fixture"}, time.Minute)
	if err != nil || !claim.Claimed {
		t.Fatalf("claim failed: %v %+v", err, claim)
	}
	if claim.AutoDeploy {
		t.Fatalf("a repo-less project with no deploy script must not owe a deployment")
	}
}
