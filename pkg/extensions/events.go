package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Stable event types. Listeners select them by name through Plugin.Listeners.
const (
	EventTypeTaskStatusChanged   = "task.status_changed"
	EventTypeTaskCompleted       = "task.completed"
	EventTypeTaskBlocked         = "task.blocked"
	EventTypeDeploymentSucceeded = "deployment.succeeded"
	EventTypeDeploymentFailed    = "deployment.failed"
)

// EventPayloadVersion is the typed payload version carried by Event.Version.
const EventPayloadVersion = 1

// TaskPayload is the stable task event body. Extensions decode it from
// Event.Data without importing host packages.
type TaskPayload struct {
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	Status    string `json:"status"`
	Title     string `json:"title,omitempty"`
}

// DeploymentPayload is the stable deployment event body.
type DeploymentPayload struct {
	DeploymentID string `json:"deployment_id"`
	ProjectID    string `json:"project_id"`
	Status       string `json:"status"`
}

// Task decodes the event body into the stable task payload.
func (e Event) Task() (TaskPayload, error) {
	var payload TaskPayload
	if e.Version != EventPayloadVersion {
		return payload, fmt.Errorf("unsupported event version %d", e.Version)
	}
	if err := decodeStrict(e.Data, &payload); err != nil {
		return payload, fmt.Errorf("invalid task event payload: %w", err)
	}
	if payload.TaskID == "" {
		return payload, errors.New("task event payload has no task_id")
	}
	return payload, nil
}

// Deployment decodes the event body into the stable deployment payload.
func (e Event) Deployment() (DeploymentPayload, error) {
	var payload DeploymentPayload
	if e.Version != EventPayloadVersion {
		return payload, fmt.Errorf("unsupported event version %d", e.Version)
	}
	if err := decodeStrict(e.Data, &payload); err != nil {
		return payload, fmt.Errorf("invalid deployment event payload: %w", err)
	}
	if payload.DeploymentID == "" {
		return payload, errors.New("deployment event payload has no deployment_id")
	}
	return payload, nil
}

func decodeStrict(data json.RawMessage, out any) error {
	if len(data) == 0 {
		return errors.New("empty payload")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return errors.New("unexpected trailing payload")
	}
	return nil
}
