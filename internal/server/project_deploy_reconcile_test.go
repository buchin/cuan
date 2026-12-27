package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

func TestReconcileProjectDeploymentsNoDuplicateRowsOnTruncatedLimit(t *testing.T) {
	ctx := context.Background()
	repo := cuanDB.NewMemoryProjectDeploymentRepository()

	currentDir := t.TempDir()
	releasesDir := t.TempDir()

	olderSHA := strings.Repeat("a", 40)
	activeSHA := strings.Repeat("b", 40)
	newestSHA := strings.Repeat("c", 40)

	if err := os.WriteFile(filepath.Join(currentDir, "release.json"), []byte(`{"sha":"`+activeSHA+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(releasesDir, olderSHA), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(releasesDir, activeSHA), 0755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	completedOld := now.Add(-10 * time.Minute)
	completedActive := now.Add(-5 * time.Minute)
	// Existing real webhook rows (olderSHA uses a short SHA to verify prefix matching too).
	seed := []*cuanDB.ProjectDeployment{
		{
			ID: "uuid-older", ProjectID: "proj_cuan", CommitSHA: olderSHA[:12], ShortSHA: olderSHA[:7],
			Branch: "dev", Status: cuanDB.DeploymentStatusSuccess, TriggerSource: cuanDB.TriggerSourceWebhook,
			DurationSeconds: 160, StartedAt: completedOld.Add(-160 * time.Second), CompletedAt: &completedOld,
			CreatedAt: completedOld.Add(-160 * time.Second), UpdatedAt: completedOld,
		},
		{
			ID: "uuid-active", ProjectID: "proj_cuan", CommitSHA: activeSHA, ShortSHA: activeSHA[:7],
			Branch: "dev", Status: cuanDB.DeploymentStatusSuccess, TriggerSource: cuanDB.TriggerSourceWebhook,
			DurationSeconds: 151, StartedAt: completedActive.Add(-151 * time.Second), CompletedAt: &completedActive,
			CreatedAt: completedActive.Add(-151 * time.Second), UpdatedAt: completedActive,
		},
		{
			ID: "uuid-newest", ProjectID: "proj_cuan", CommitSHA: newestSHA, ShortSHA: newestSHA[:7],
			Branch: "dev", Status: cuanDB.DeploymentStatusCanceled, TriggerSource: cuanDB.TriggerSourceWebhook,
			DurationSeconds: 45, StartedAt: now.Add(-time.Minute), CompletedAt: &now,
			CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
		},
	}
	for _, d := range seed {
		if err := repo.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	s := &Server{
		projectDeploymentRepo: repo,
		cuanCurrentPath:       currentDir,
		cuanReleasesPath:      releasesDir,
	}
	proj := &project.ProjectResponse{ID: "proj_cuan", RepoName: "cuan", DefaultBranch: "dev"}

	// Simulate a caller passing ?limit=1 (so neither activeSHA nor olderSHA is in the slice).
	truncated, err := repo.ListByProjectID(ctx, "proj_cuan", 1)
	if err != nil {
		t.Fatal(err)
	}
	s.reconcileProjectDeployments(ctx, proj, "", truncated)

	all, err := repo.ListByProjectID(ctx, "proj_cuan", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("expected no duplicate reconciled rows, got %d rows: %+v", len(all), all)
	}
	for _, d := range all {
		if strings.HasPrefix(d.ID, "dep_") {
			t.Fatalf("unexpected fabricated deployment row %q (duration=%d)", d.ID, d.DurationSeconds)
		}
	}
}

func TestReconcileProjectDeploymentsUntrackedReleaseUsesZeroDuration(t *testing.T) {
	ctx := context.Background()
	repo := cuanDB.NewMemoryProjectDeploymentRepository()

	currentDir := t.TempDir()
	releasesDir := t.TempDir()
	untrackedSHA := strings.Repeat("d", 40)

	if err := os.Mkdir(filepath.Join(releasesDir, untrackedSHA), 0755); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		projectDeploymentRepo: repo,
		cuanCurrentPath:       currentDir,
		cuanReleasesPath:      releasesDir,
	}
	proj := &project.ProjectResponse{ID: "proj_cuan", RepoName: "cuan", DefaultBranch: "dev"}

	s.reconcileProjectDeployments(ctx, proj, "", nil)
	s.reconcileProjectDeployments(ctx, proj, "", nil)

	all, err := repo.ListByProjectID(ctx, "proj_cuan", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("expected exactly 1 idempotent reconciled row, got %d", len(all))
	}
	if all[0].DurationSeconds != 0 {
		t.Fatalf("expected honest DurationSeconds=0 for untracked release dir, got %d", all[0].DurationSeconds)
	}
}
