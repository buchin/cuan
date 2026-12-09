package notify

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	sdk "github.com/buchin/cuan/pkg/extensions"
)

func capture() (*sdk.Registry, func() []Alert) {
	var mu sync.Mutex
	delivered := []Alert{}
	plugin := New(func(_ context.Context, _ string, alert Alert) error {
		mu.Lock()
		defer mu.Unlock()
		delivered = append(delivered, alert)
		return nil
	}, func(context.Context, string) bool { return true })
	registry := sdk.New()
	if err := registry.Register(plugin); err != nil {
		panic(err)
	}
	if err := registry.Enable(ExtensionID); err != nil {
		panic(err)
	}
	return registry, func() []Alert {
		mu.Lock()
		defer mu.Unlock()
		return append([]Alert{}, delivered...)
	}
}

func TestTaskCompletedDeliversAlertOnce(t *testing.T) {
	registry, alerts := capture()
	event := sdk.Event{ID: "evt-task-1", Type: sdk.EventTypeTaskCompleted, Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "task_1"}, At: time.Now().UTC(),
		Data: json.RawMessage(`{"title":"Task selesai"}`)}
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatalf("unexpected listener failure: %v", failures)
	}
	if got := alerts(); len(got) != 1 {
		t.Fatalf("expected exactly one delivery, got %d", len(got))
	} else if got[0].IncidentID != event.ID || got[0].TargetID != "task_1" || got[0].Status != AlertStatusResolved {
		t.Fatalf("unexpected alert: %+v", got[0])
	}
	// Replaying the same Event.ID must stay idempotent.
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatal(failures)
	}
	if got := alerts(); len(got) != 1 {
		t.Fatalf("Event.ID replay delivered a duplicate notification: %d", len(got))
	}
}

func TestDeploymentFailedNotifiesAndDisabledProjectSkips(t *testing.T) {
	var mu sync.Mutex
	count := 0
	enabled := true
	plugin := New(func(context.Context, string, Alert) error {
		mu.Lock()
		defer mu.Unlock()
		count++
		return nil
	}, func(context.Context, string) bool { return enabled })
	registry := sdk.New()
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable(ExtensionID); err != nil {
		t.Fatal(err)
	}
	event := sdk.Event{ID: "evt-deploy-1", Type: sdk.EventTypeDeploymentFailed, Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "dep_1"}, At: time.Now().UTC()}
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatal(failures)
	}
	enabled = false
	next := sdk.Event{ID: "evt-deploy-2", Type: sdk.EventTypeDeploymentFailed, Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "dep_2"}, At: time.Now().UTC()}
	if failures := registry.Publish(context.Background(), next); len(failures) > 0 {
		t.Fatal(failures)
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("disabled project still notified: %d", count)
	}
}

func TestInvalidConfigRejected(t *testing.T) {
	registry := sdk.New()
	if err := registry.Register(New(nil, nil)); err != nil {
		t.Fatal(err)
	}
	if err := registry.Apply(ExtensionID, sdk.PersistedState{Enabled: true, Config: json.RawMessage(`{"events":["contact.created"]}`)}); err == nil {
		t.Fatal("unsupported event config must be rejected")
	}
	if registry.Enabled(ExtensionID) {
		t.Fatal("config-invalid extension must not stay enabled")
	}
}

func TestManifestDeclaresTypedConfig(t *testing.T) {
	plugin := New(nil, nil)
	if len(plugin.Manifest.Config) != 1 || plugin.Manifest.Config[0].Key != "events" {
		t.Fatalf("manifest does not declare the typed config schema: %+v", plugin.Manifest.Config)
	}
}
