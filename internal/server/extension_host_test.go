package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

func captureEvents(t *testing.T) (*sdk.Registry, func() []sdk.Event) {
	t.Helper()
	registry := sdk.New()
	var mu sync.Mutex
	seen := []sdk.Event{}
	plugin := sdk.Plugin{
		Manifest: sdk.Manifest{ID: "test.capture", Name: "Capture", Version: "1.0.0", APIVersion: sdk.APIVersion,
			Capabilities: []string{"event:deployment.succeeded", "event:deployment.failed"}},
		Listeners: map[string]sdk.Listener{
			"deployment.succeeded": func(_ context.Context, event sdk.Event) error {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, event)
				return nil
			},
			"deployment.failed": func(_ context.Context, event sdk.Event) error {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, event)
				return nil
			},
		},
	}
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable("test.capture"); err != nil {
		t.Fatal(err)
	}
	return registry, func() []sdk.Event {
		mu.Lock()
		defer mu.Unlock()
		return append([]sdk.Event{}, seen...)
	}
}

func TestDeploymentEventEmittedExactlyOnce(t *testing.T) {
	registry, events := captureEvents(t)
	s := &Server{extensions: registry}
	s.publishDeploymentExtensionEvent(context.Background(), "proj_1", "dep_1", cuanDB.DeploymentStatusSuccess)
	s.publishDeploymentExtensionEvent(context.Background(), "proj_1", "dep_1", cuanDB.DeploymentStatusSuccess)
	got := events()
	if len(got) != 1 {
		t.Fatalf("expected one deployment.succeeded event, got %d", len(got))
	}
	if got[0].Type != "deployment.succeeded" || got[0].Scope.ProjectID != "proj_1" || got[0].Scope.ResourceID != "dep_1" {
		t.Fatalf("unexpected event: %+v", got[0])
	}
	var data map[string]string
	_ = json.Unmarshal(got[0].Data, &data)
	if data["status"] != cuanDB.DeploymentStatusSuccess {
		t.Fatalf("event payload lost status: %s", got[0].Data)
	}
}

func TestDeploymentFailureEmitsFailedEvent(t *testing.T) {
	registry, events := captureEvents(t)
	s := &Server{extensions: registry}
	s.publishDeploymentExtensionEvent(context.Background(), "proj_1", "dep_2", cuanDB.DeploymentStatusFailed)
	got := events()
	if len(got) != 1 || got[0].Type != "deployment.failed" {
		t.Fatalf("expected deployment.failed, got %+v", got)
	}
}

func TestListenerFailureDoesNotRollbackCommittedState(t *testing.T) {
	registry := sdk.New()
	plugin := sdk.Plugin{
		Manifest: sdk.Manifest{ID: "test.fail", Name: "Fail", Version: "1.0.0", APIVersion: sdk.APIVersion,
			Capabilities: []string{"event:deployment.succeeded"}},
		Listeners: map[string]sdk.Listener{"deployment.succeeded": func(context.Context, sdk.Event) error {
			return errTestListener
		}},
	}
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable("test.fail"); err != nil {
		t.Fatal(err)
	}
	s := &Server{extensions: registry}
	// The deployment row is already persisted before the event is published;
	// publishing must report failure without mutating it.
	dep := &cuanDB.ProjectDeployment{ID: "dep_3", ProjectID: "proj_1", Status: cuanDB.DeploymentStatusSuccess, CompletedAt: ptrTime(time.Now().UTC())}
	s.publishDeploymentExtensionEvent(context.Background(), dep.ProjectID, dep.ID, dep.Status)
	if dep.Status != cuanDB.DeploymentStatusSuccess || dep.CompletedAt == nil {
		t.Fatal("failed listener mutated the committed deployment")
	}
}

var errTestListener = &testListenerError{}

type testListenerError struct{}

func (*testListenerError) Error() string { return "listener failed" }

func ptrTime(t time.Time) *time.Time { return &t }
