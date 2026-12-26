package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

func TestReconcileOrphanedDeploymentsOnStartup(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name           string
		sourceRepo     string
		projectRepoURL string
		releaseJSON    string
		depSHA         string
		wantStatus     string
		wantErrMsg     string
		wantStepStatus string
	}{
		{
			name:           "self_deploy_matching_full_sha_marks_success",
			sourceRepo:     "buchin/cuan",
			projectRepoURL: "https://github.com/buchin/cuan.git",
			releaseJSON:    `{"sha":"674af49a11ae0b30f110cc0a8b78f2358eb7f17c"}`,
			depSHA:         "674af49a11ae0b30f110cc0a8b78f2358eb7f17c",
			wantStatus:     cuanDB.DeploymentStatusSuccess,
			wantErrMsg:     "",
			wantStepStatus: cuanDB.StepStatusSuccess,
		},
		{
			name:           "self_deploy_matching_short_sha_marks_success",
			sourceRepo:     "buchin/cuan",
			projectRepoURL: "https://github.com/buchin/cuan",
			releaseJSON:    `{"sha":"d982124ee3abff2097e26db104488f0ef2caeb07"}`,
			depSHA:         "d982124e",
			wantStatus:     cuanDB.DeploymentStatusSuccess,
			wantErrMsg:     "",
			wantStepStatus: cuanDB.StepStatusSuccess,
		},
		{
			name:           "self_deploy_mismatched_sha_marks_failed",
			sourceRepo:     "buchin/cuan",
			projectRepoURL: "https://github.com/buchin/cuan.git",
			releaseJSON:    `{"sha":"674af49a11ae0b30f110cc0a8b78f2358eb7f17c"}`,
			depSHA:         "1111111111111111111111111111111111111111",
			wantStatus:     cuanDB.DeploymentStatusFailed,
			wantErrMsg:     "Deployment interrupted by server restart",
			wantStepStatus: cuanDB.StepStatusFailed,
		},
		{
			name:           "other_project_matching_sha_still_marks_failed",
			sourceRepo:     "buchin/cuan",
			projectRepoURL: "https://github.com/buchin/dojo.git",
			releaseJSON:    `{"sha":"674af49a11ae0b30f110cc0a8b78f2358eb7f17c"}`,
			depSHA:         "674af49a11ae0b30f110cc0a8b78f2358eb7f17c",
			wantStatus:     cuanDB.DeploymentStatusFailed,
			wantErrMsg:     "Deployment interrupted by server restart",
			wantStepStatus: cuanDB.StepStatusFailed,
		},
		{
			name:           "self_deploy_missing_release_json_marks_failed",
			sourceRepo:     "buchin/cuan",
			projectRepoURL: "https://github.com/buchin/cuan.git",
			releaseJSON:    "",
			depSHA:         "674af49a11ae0b30f110cc0a8b78f2358eb7f17c",
			wantStatus:     cuanDB.DeploymentStatusFailed,
			wantErrMsg:     "Deployment interrupted by server restart",
			wantStepStatus: cuanDB.StepStatusFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			s.cuanCurrentPath = t.TempDir()
			relPath := filepath.Join(s.cuanCurrentPath, "release.json")
			if tc.releaseJSON != "" {
				if err := os.WriteFile(relPath, []byte(tc.releaseJSON), 0600); err != nil {
					t.Fatal(err)
				}
			}

			projStore := project.NewMemoryStore()
			if err := projStore.CreateProject(ctx, &project.Project{
				ID:      "proj_test",
				Name:    "test",
				RepoURL: tc.projectRepoURL,
			}); err != nil {
				t.Fatal(err)
			}
			depRepo := cuanDB.NewMemoryProjectDeploymentRepository()
			dep := &cuanDB.ProjectDeployment{
				ID:        "dep_test",
				ProjectID: "proj_test",
				Status:    cuanDB.DeploymentStatusBuilding,
				CommitSHA: tc.depSHA,
				ShortSHA:  tc.depSHA[:min(8, len(tc.depSHA))],
				StartedAt: time.Now().UTC().Add(-20 * time.Second),
				Steps: []cuanDB.ProjectDeploymentStep{
					{Name: "Atomic Switch", Status: cuanDB.StepStatusBuilding},
				},
			}
			if err := depRepo.Create(ctx, dep); err != nil {
				t.Fatal(err)
			}

			s.cfg = &config.Config{SourceRepository: tc.sourceRepo}
			s.projectSvc = project.NewService(projStore, nil, "", t.TempDir())
			s.projectDeploymentRepo = depRepo
			s.reconcileOrphanedDeploymentsOnStartup(ctx)

			got, err := depRepo.GetByID(ctx, "dep_test")
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.ErrorMessage != tc.wantErrMsg {
				t.Fatalf("error_message = %q, want %q", got.ErrorMessage, tc.wantErrMsg)
			}
			if got.CompletedAt == nil {
				t.Fatal("expected CompletedAt to be set")
			}
			if got.Steps[0].Status != tc.wantStepStatus {
				t.Fatalf("step status = %q, want %q", got.Steps[0].Status, tc.wantStepStatus)
			}
		})
	}
}

func TestReconcileDeploymentWithActiveSHAPrefixBoundary(t *testing.T) {
	const activeSHA = "AbCdEf0123456789abcdef0123456789abcdef01"

	cases := []struct {
		name       string
		commitSHA  string
		wantUpdate bool
	}{
		{name: "seven_character_prefix_case_insensitive", commitSHA: "abcdef0", wantUpdate: true},
		{name: "six_character_prefix_rejected", commitSHA: "abcdef", wantUpdate: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &cuanDB.ProjectDeployment{
				Status:    cuanDB.DeploymentStatusBuilding,
				CommitSHA: tc.commitSHA,
			}
			updated := reconcileDeploymentWithActiveSHA(d, activeSHA, time.Now().UTC())
			if updated != tc.wantUpdate {
				t.Fatalf("updated = %t, want %t", updated, tc.wantUpdate)
			}
			wantStatus := cuanDB.DeploymentStatusBuilding
			if tc.wantUpdate {
				wantStatus = cuanDB.DeploymentStatusSuccess
			}
			if d.Status != wantStatus {
				t.Fatalf("status = %q, want %q", d.Status, wantStatus)
			}
		})
	}
}
