package project

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/crypto"
)

func TestTaskWorkspaceAdoptsNewlyConnectedRepoWhenPriorBindingWasEmpty(t *testing.T) {
	const authSecret = "test-secret-for-workspace-reconnect-32b"
	store := NewMemoryStore()
	svc := NewService(store, nil, authSecret, t.TempDir())

	oldBinding, err := json.Marshal(map[string]any{
		"project_id": "proj_dojo",
		"revision":   "old-empty-rev",
		"binding": map[string]string{
			"repo_url":   "",
			"local_path": "/opt/cuan/data/projects/workspace-old-empty",
			"branch":     "main",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := crypto.Encrypt(string(oldBinding), authSecret)
	if err != nil {
		t.Fatal(err)
	}
	sourceMeta, _ := json.Marshal(map[string]any{
		"cuan_workspace_versions": map[string]string{
			"old-empty-rev": encrypted,
		},
	})
	liveMeta, _ := json.Marshal(map[string]any{
		"cuan_settings": map[string]any{
			"workspace_revision": "new-connected-rev",
		},
	})
	p := &Project{
		ID:             "proj_dojo",
		Name:           "dojo",
		RepoURL:        "https://github.com/buchin/dojo",
		RepoOwner:      "buchin",
		RepoName:       "dojo",
		DefaultBranch:  "main",
		LocalPath:      "/opt/cuan/data/projects/workspace-new-connected",
		CloneStatus:    "connected",
		Metadata:       liveMeta,
		SourceMetadata: sourceMeta,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	if err := store.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	instructions := "Implement DP links" + snapshotMarker + `{"project_id":"proj_dojo","workspace_revision":"old-empty-rev"}` + "\n```"
	got, err := svc.TaskWorkspace(context.Background(), p.ID, instructions)
	if err != nil {
		t.Fatalf("TaskWorkspace failed: %v", err)
	}
	if got.RepoURL != "https://github.com/buchin/dojo" {
		t.Fatalf("expected newly connected RepoURL, got %q", got.RepoURL)
	}
	if got.LocalPath != "/opt/cuan/data/projects/workspace-new-connected" {
		t.Fatalf("expected newly connected LocalPath, got %q", got.LocalPath)
	}
	if got.RepoOwner != "buchin" || got.RepoName != "dojo" {
		t.Fatalf("expected owner/name buchin/dojo, got %s/%s", got.RepoOwner, got.RepoName)
	}
}
