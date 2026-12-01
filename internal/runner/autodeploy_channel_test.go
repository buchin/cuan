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
		// An explicit decision is honoured: the owner asked for deployment, so a
		// channel-less project correctly blocks for want of a receipt.
		{name: "no repo, auto_deploy explicitly on", repoURL: "", settings: `{"cuan_settings":{"auto_deploy":true}}`, want: true},
		{name: "with repo, auto_deploy on", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":true}}`, want: true},
		{name: "with repo, auto_deploy explicitly off", repoURL: "https://github.com/acme/app", settings: `{"cuan_settings":{"auto_deploy":false}}`, want: false},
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
