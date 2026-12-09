package db

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMemoryExtensionStateRepositoryPersistsLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryExtensionStateRepository()
	if _, err := repo.GetExtensionState(ctx, "cuan.notify", ""); !errors.Is(err, ErrExtensionStateNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	global := &ExtensionState{ExtensionID: "cuan.notify", Enabled: true, Config: json.RawMessage(`{"events":["task.completed"]}`)}
	if err := repo.UpsertExtensionState(ctx, global); err != nil {
		t.Fatal(err)
	}
	project := &ExtensionState{ExtensionID: "cuan.notify", ProjectID: "proj_1", Enabled: false, Config: json.RawMessage(`{}`)}
	if err := repo.UpsertExtensionState(ctx, project); err != nil {
		t.Fatal(err)
	}
	states, err := repo.ListExtensionStates(ctx)
	if err != nil || len(states) != 2 {
		t.Fatalf("expected two states, got %d err=%v", len(states), err)
	}
	restored, err := repo.GetExtensionState(ctx, "cuan.notify", "")
	if err != nil || !restored.Enabled || string(restored.Config) != `{"events":["task.completed"]}` {
		t.Fatalf("global state not preserved: %+v err=%v", restored, err)
	}
	global.Enabled = false
	if err := repo.UpsertExtensionState(ctx, global); err != nil {
		t.Fatal(err)
	}
	restored, _ = repo.GetExtensionState(ctx, "cuan.notify", "")
	if restored.Enabled {
		t.Fatal("upsert did not update the enabled switch")
	}
	if err := repo.UpsertExtensionState(ctx, &ExtensionState{ExtensionID: "cuan.notify", Config: json.RawMessage(`{`)}); err == nil {
		t.Fatal("invalid config JSON must be rejected")
	}
}
