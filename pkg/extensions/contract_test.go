package extensions

import (
	"encoding/json"
	"testing"
)

func TestDecodeConfigEnforcesDeclaredSchema(t *testing.T) {
	fields := []ConfigField{
		{Key: "events", Label: "Events", Type: ConfigTextList, Options: []string{EventTypeTaskCompleted, EventTypeDeploymentFailed}},
		{Key: "enabled", Label: "Enabled", Type: ConfigBool},
	}
	var cfg struct {
		Events  []string `json:"events"`
		Enabled bool     `json:"enabled"`
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"events":["task.completed"],"enabled":true}`)); err != nil {
		t.Fatalf("declared config rejected: %v", err)
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"events":["contact.created"]}`)); err == nil {
		t.Fatal("value outside Options accepted")
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"unknown":true}`)); err == nil {
		t.Fatal("undeclared field accepted")
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"enabled":"yes"}`)); err == nil {
		t.Fatal("wrong type accepted")
	}
	decoded, err := DecodeConfig[struct {
		Events  []string `json:"events"`
		Enabled bool     `json:"enabled"`
	}](fields, json.RawMessage(`{"events":["deployment.failed"],"enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Events, cfg.Enabled = decoded.Events, decoded.Enabled
	if len(cfg.Events) != 1 || !cfg.Enabled {
		t.Fatalf("typed config not decoded: %+v", cfg)
	}
}

func TestRequiredConfigField(t *testing.T) {
	fields := []ConfigField{{Key: "url", Label: "URL", Type: ConfigText, Required: true}}
	if err := ValidateConfig(fields, nil); err == nil {
		t.Fatal("missing required field accepted")
	}
	if err := ValidateConfig(fields, json.RawMessage(`{"url":"https://example.invalid"}`)); err != nil {
		t.Fatalf("required field rejected: %v", err)
	}
}

func TestTypedEventPayloads(t *testing.T) {
	taskEvent := Event{Type: EventTypeTaskCompleted, Version: EventPayloadVersion,
		Data: json.RawMessage(`{"task_id":"task_1","project_id":"proj_1","status":"done","title":"Kirim"}`)}
	task, err := taskEvent.Task()
	if err != nil || task.TaskID != "task_1" || task.ProjectID != "proj_1" || task.Status != "done" {
		t.Fatalf("task payload not decoded: %+v err=%v", task, err)
	}
	deployEvent := Event{Type: EventTypeDeploymentFailed, Version: EventPayloadVersion,
		Data: json.RawMessage(`{"deployment_id":"dep_1","project_id":"proj_1","status":"failed"}`)}
	deployment, err := deployEvent.Deployment()
	if err != nil || deployment.DeploymentID != "dep_1" || deployment.Status != "failed" {
		t.Fatalf("deployment payload not decoded: %+v err=%v", deployment, err)
	}
	if _, err := (Event{Version: EventPayloadVersion, Data: json.RawMessage(`{"deployment_id":"dep_1","extra":1}`)}).Deployment(); err == nil {
		t.Fatal("undeclared payload field accepted")
	}
	if _, err := (Event{Version: EventPayloadVersion}).Task(); err == nil {
		t.Fatal("empty payload accepted")
	}
}
