package project

import (
	"context"
	"testing"
)

// Ops is a distinct installation-level project. It must not be confused with
// Default: Default holds the owner's general work, while Ops holds host
// maintenance that must never share a lane, checkout or progress with it.
func TestEnsureOpsIsHiddenAndSeparateFromDefault(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil, "", t.TempDir())

	ops, err := svc.EnsureOps(ctx)
	if err != nil || ops == nil {
		t.Fatalf("ensure ops: %v", err)
	}
	if ops.ID != ProjectIDOps {
		t.Fatalf("expected id %q, got %q", ProjectIDOps, ops.ID)
	}
	if ops.ID == ProjectIDDefault {
		t.Fatal("ops must be a distinct project from default")
	}
	if !ops.IsArchived {
		t.Fatal("ops must stay archived so it never appears in project selection")
	}
	if ops.RepoURL != "" || ops.LocalPath != "" {
		t.Fatalf("ops must not carry a repository: repo=%q path=%q", ops.RepoURL, ops.LocalPath)
	}

	// Default remains a separate row with its own identity.
	def, err := svc.EnsureDefault(ctx)
	if err != nil || def == nil {
		t.Fatalf("ensure default: %v", err)
	}
	if def.ID != ProjectIDDefault || def.Name == ops.Name {
		t.Fatalf("default and ops must remain distinct: default=%q ops=%q", def.ID, ops.ID)
	}

	// Both are system projects, so archive-gated call sites treat them alike.
	for _, id := range []string{ProjectIDDefault, ProjectIDOps} {
		if !IsSystemProjectID(id) {
			t.Fatalf("%q must be recognised as an installation-level project", id)
		}
	}
	for _, id := range []string{"cuan", "proj_123", "", "defaultish", "ops-prod"} {
		if IsSystemProjectID(id) {
			t.Fatalf("%q must not be treated as an installation-level project", id)
		}
	}
}

func TestEnsureOpsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil, "", t.TempDir())

	first, err := svc.EnsureOps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.EnsureOps(ctx)
	if err != nil || second == nil {
		t.Fatalf("second ensure: %v", err)
	}
	if !second.CreatedAt.Equal(first.CreatedAt) {
		t.Fatal("EnsureOps must preserve the existing project rather than recreate it")
	}
	list, err := store.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, p := range list {
		if p.ID == ProjectIDOps {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one ops project, got %d", count)
	}
}

func TestReservedSystemProjectNames(t *testing.T) {
	opsNames := []string{
		"ops",
		"OPS",
		"  ops  ",
		"server ops",
		"Server Ops",
		"  SERVER   OPS\t",
	}
	for _, name := range opsNames {
		if !IsOpsProjectName(name) {
			t.Fatalf("IsOpsProjectName(%q) = false, want true", name)
		}
		if !IsReservedSystemProjectName(name) {
			t.Fatalf("IsReservedSystemProjectName(%q) = false, want true", name)
		}
	}

	defaultNames := []string{"default", "DEFAULT", " Default "}
	for _, name := range defaultNames {
		if IsOpsProjectName(name) {
			t.Fatalf("IsOpsProjectName(%q) = true, want false", name)
		}
		if !IsReservedSystemProjectName(name) {
			t.Fatalf("IsReservedSystemProjectName(%q) = false, want true", name)
		}
	}

	allowedNames := []string{"", "cuan", "devops", "ops-prod", "server-ops", "default-app", "my ops tool"}
	for _, name := range allowedNames {
		if IsOpsProjectName(name) {
			t.Fatalf("IsOpsProjectName(%q) = true, want false", name)
		}
		if IsReservedSystemProjectName(name) {
			t.Fatalf("IsReservedSystemProjectName(%q) = true, want false", name)
		}
	}
}
