// Package notify is Cuan's built-in task and deployment notification
// extension. It imports only the public extension SDK, so it can move to its
// own repository without host internals.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	sdk "github.com/buchin/cuan/pkg/extensions"
)

const ExtensionID = "cuan.notify"

// Alert status values understood by the host channel dispatcher.
const (
	AlertStatusFiring   = "firing"
	AlertStatusResolved = "resolved"
)

var (
	eventTypes = []string{
		sdk.EventTypeTaskCompleted,
		sdk.EventTypeTaskBlocked,
		sdk.EventTypeDeploymentSucceeded,
		sdk.EventTypeDeploymentFailed,
	}
	configFields = []sdk.ConfigField{
		{Key: "events", Label: "Events", Type: sdk.ConfigTextList, Options: eventTypes},
	}
)

// Alert is the typed notification the extension hands to the host. It carries
// no credentials; the host delivers it through its configured channels.
type Alert struct {
	IncidentID string
	ProjectID  string
	TargetType string
	TargetID   string
	Title      string
	Message    string
	Status     string
	Timestamp  time.Time
	Data       map[string]interface{}
}

// Deliverer forwards one alert through the host's already-configured channel
// dispatcher. The host supplies it, so this package needs no host imports.
type Deliverer func(ctx context.Context, projectID string, alert Alert) error

// EventEnabled reports whether a project has opted into task/deploy events.
type EventEnabled func(ctx context.Context, projectID string) bool

// Config is the typed, host-validated configuration for the extension.
type Config struct {
	Events []string `json:"events,omitempty"`
}

// New builds the plugin around a host deliverer and the host's persisted
// per-project toggle.
func New(deliver Deliverer, enabled EventEnabled) sdk.Plugin {
	notifier := &notifier{deliver: deliver, enabled: enabled, seen: map[string]bool{}}
	capabilities := make([]string, 0, len(eventTypes))
	listeners := make(map[string]sdk.Listener, len(eventTypes))
	for _, eventType := range eventTypes {
		capabilities = append(capabilities, "event:"+eventType)
		listeners[eventType] = notifier.listen
	}
	return sdk.Plugin{
		Manifest: sdk.Manifest{
			ID:           ExtensionID,
			Name:         "Notifikasi task & deploy",
			Version:      "1.0.0",
			APIVersion:   sdk.APIVersion,
			Capabilities: capabilities,
			Config:       configFields,
		},
		Configure: notifier.configure,
		Listeners: listeners,
	}
}

type notifier struct {
	mu      sync.Mutex
	events  []string
	deliver Deliverer
	enabled EventEnabled
	seen    map[string]bool
	order   []string
}

func (n *notifier) configure(raw json.RawMessage) error {
	cfg, err := sdk.DecodeConfig[Config](configFields, raw)
	if err != nil {
		return err
	}
	selected := eventTypes
	if len(cfg.Events) > 0 {
		selected = append([]string{}, cfg.Events...)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = selected
	return nil
}

func (n *notifier) accepts(eventType string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.events) == 0 {
		return supported(eventType)
	}
	for _, candidate := range n.events {
		if candidate == eventType {
			return true
		}
	}
	return false
}

// listen delivers one event. Delivery is best-effort: a failure is recorded by
// the host and never rolls back the already committed task or deployment.
func (n *notifier) listen(ctx context.Context, event sdk.Event) error {
	if n.deliver == nil {
		return errors.New("notification dispatcher unavailable")
	}
	if event.ID == "" || !n.accepts(event.Type) {
		return nil
	}
	projectID := strings.TrimSpace(event.Scope.ProjectID)
	if projectID == "" {
		return nil
	}
	if n.enabled != nil && !n.enabled(ctx, projectID) {
		return nil
	}
	if !n.claim(event.ID) {
		return nil
	}
	if err := n.deliver(ctx, projectID, alertFor(event)); err != nil {
		n.release(event.ID)
		return err
	}
	return nil
}

func (n *notifier) claim(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen[id] {
		return false
	}
	n.seen[id] = true
	n.order = append(n.order, id)
	if len(n.order) > 512 {
		delete(n.seen, n.order[0])
		n.order = n.order[1:]
	}
	return true
}

func (n *notifier) release(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.seen, id)
}

func supported(name string) bool {
	for _, candidate := range eventTypes {
		if candidate == name {
			return true
		}
	}
	return false
}

func alertFor(event sdk.Event) Alert {
	var payload struct {
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(event.Data, &payload)
	at := event.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	targetType := "task"
	status := AlertStatusResolved
	title := "Task selesai"
	message := fmt.Sprintf("Task %s selesai.", event.Scope.ResourceID)
	switch event.Type {
	case sdk.EventTypeTaskBlocked:
		targetType = "task"
		status = AlertStatusFiring
		title = "Task terblokir"
		message = fmt.Sprintf("Task %s terblokir dan butuh tindakan.", event.Scope.ResourceID)
	case sdk.EventTypeDeploymentSucceeded:
		targetType = "deployment"
		title = "Deploy berhasil"
		message = fmt.Sprintf("Deploy %s berhasil.", event.Scope.ResourceID)
	case sdk.EventTypeDeploymentFailed:
		targetType = "deployment"
		status = AlertStatusFiring
		title = "Deploy gagal"
		message = fmt.Sprintf("Deploy %s gagal.", event.Scope.ResourceID)
	}
	if payload.Title != "" {
		title = payload.Title
	}
	if payload.Message != "" {
		message = payload.Message
	}
	return Alert{
		IncidentID: event.ID,
		ProjectID:  event.Scope.ProjectID,
		TargetType: targetType,
		TargetID:   event.Scope.ResourceID,
		Title:      title,
		Message:    message,
		Status:     status,
		Timestamp:  at,
		Data: map[string]interface{}{
			"event_type": event.Type,
			"event_id":   event.ID,
		},
	}
}
