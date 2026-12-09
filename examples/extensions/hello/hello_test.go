package hello

import (
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/buchin/cuan/pkg/extensions"
)

func TestTaskCompletedListenerReceivesTypedPayload(t *testing.T) {
	var received []sdk.TaskPayload
	registry := sdk.New()
	if err := registry.Register(New(func(task sdk.TaskPayload) { received = append(received, task) })); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable(ExtensionID); err != nil {
		t.Fatal(err)
	}
	event := sdk.Event{
		ID: "evt-1", Type: sdk.EventTypeTaskCompleted, Version: sdk.EventPayloadVersion,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "task_1"},
		Data:  json.RawMessage(`{"task_id":"task_1","project_id":"proj_1","status":"done","title":"Kirim laporan"}`),
	}
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatalf("listener failed: %v", failures)
	}
	if len(received) != 1 || received[0].TaskID != "task_1" || received[0].Title != "Kirim laporan" {
		t.Fatalf("listener did not receive the typed payload: %+v", received)
	}
}

func TestTypedConfigIsValidated(t *testing.T) {
	registry := sdk.New()
	if err := registry.Register(New(nil)); err != nil {
		t.Fatal(err)
	}
	if err := registry.Validate(ExtensionID, json.RawMessage(`{"greeting":42}`)); err == nil {
		t.Fatal("wrong config type must be rejected")
	}
	if err := registry.Validate(ExtensionID, json.RawMessage(`{"unknown":"value"}`)); err == nil {
		t.Fatal("undeclared config field must be rejected")
	}
	if err := registry.Validate(ExtensionID, json.RawMessage(`{"greeting":"Halo"}`)); err != nil {
		t.Fatalf("declared config rejected: %v", err)
	}
}
