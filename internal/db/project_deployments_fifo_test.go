package db

import (
	"context"
	"testing"
	"time"
)

func TestMemoryProjectDeploymentRepository_GetNextQueuedFIFO(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectDeploymentRepository()
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

	deps := []*ProjectDeployment{
		{ID: "dep_a_2", ProjectID: "proj_a", CommitSHA: "aaa2", Branch: "dev", Status: DeploymentStatusQueued, CreatedAt: base.Add(2 * time.Minute)},
		{ID: "dep_b_1", ProjectID: "proj_b", CommitSHA: "bbb1", Branch: "dev", Status: DeploymentStatusQueued, CreatedAt: base.Add(30 * time.Second)},
		{ID: "dep_a_1", ProjectID: "proj_a", CommitSHA: "aaa1", Branch: "dev", Status: DeploymentStatusQueued, CreatedAt: base.Add(1 * time.Minute)},
		{ID: "dep_a_3", ProjectID: "proj_a", CommitSHA: "aaa3", Branch: "dev", Status: DeploymentStatusQueued, CreatedAt: base.Add(3 * time.Minute)},
	}
	for _, dep := range deps {
		if err := repo.Create(ctx, dep); err != nil {
			t.Fatalf("create deployment %s: %v", dep.ID, err)
		}
	}

	// Verify proj_a strictly dequeues in FIFO order: dep_a_1 -> dep_a_2 -> dep_a_3.
	for _, wantID := range []string{"dep_a_1", "dep_a_2", "dep_a_3"} {
		next, err := repo.GetNextQueued(ctx, "proj_a")
		if err != nil {
			t.Fatalf("GetNextQueued(proj_a) failed: %v", err)
		}
		if next == nil || next.ID != wantID {
			t.Fatalf("expected FIFO deployment %s, got %+v", wantID, next)
		}
		next.Status = DeploymentStatusBuilding
		if err := repo.Update(ctx, next); err != nil {
			t.Fatalf("update %s: %v", wantID, err)
		}
	}

	// proj_b queue remains independent and intact.
	nextB, err := repo.GetNextQueued(ctx, "proj_b")
	if err != nil || nextB == nil || nextB.ID != "dep_b_1" {
		t.Fatalf("expected dep_b_1 for proj_b, got %+v err=%v", nextB, err)
	}
}
