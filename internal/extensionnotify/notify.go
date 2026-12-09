// Package extensionnotify is the pilot build-time extension: it forwards task
// and deployment events to Cuan's existing alert channels. It adds no new
// credentials and no second webhook path; delivery goes through the existing
// per-project AlertDispatcher.
package extensionnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/observability"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

const ExtensionID = "cuan.notify"

var eventTypes = []string{"task.completed", "task.blocked", "deployment.succeeded", "deployment.failed"}

// EventEnabled reports whether this project has opted into task/deploy events.
type EventEnabled func(ctx context.Context, projectID string) bool

// Config is the typed, host-validated configuration for the extension.
type Config struct {
	Events []string `json:"events,omitempty"`
}

// New builds the plugin around an already-configured dispatcher and the host's
// persisted per-project toggle.
func New(dispatcher *observability.AlertDispatcher, enabled EventEnabled) sdk.Plugin {
	notifier := &notifier{dispatcher: dispatcher, enabled: enabled, seen: map[string]bool{}}
	return sdk.Plugin{
		Manifest: sdk.Manifest{
			ID:           ExtensionID,
			Name:         "Notifikasi task & deploy",
			Version:      "1.0.0",
			APIVersion:   sdk.APIVersion,
			Capabilities: []string{"event:task.completed", "event:task.blocked", "event:deployment.succeeded", "event:deployment.failed"},
		},
		Configure: notifier.configure,
		Listeners: map[string]sdk.Listener{
			"task.completed":       notifier.listen,
			"task.blocked":         notifier.listen,
			"deployment.succeeded": notifier.listen,
			"deployment.failed":    notifier.listen,
		},
	}
}

type notifier struct {
	mu         sync.Mutex
	events     []string
	dispatcher *observability.AlertDispatcher
	enabled    EventEnabled
	seen       map[string]bool
	order      []string
}

func (n *notifier) configure(raw json.RawMessage) error {
	selected := eventTypes
	if len(raw) > 0 {
		var cfg Config
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("invalid config: %w", err)
		}
		if len(cfg.Events) > 0 {
			for _, name := range cfg.Events {
				if !supported(name) {
					return fmt.Errorf("unsupported event %q", name)
				}
			}
			selected = append([]string{}, cfg.Events...)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = selected
	return nil
}

func supported(name string) bool {
	for _, candidate := range eventTypes {
		if candidate == name {
			return true
		}
	}
	return false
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
	if n.dispatcher == nil {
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
	alert := alertFor(event)
	if err := n.dispatcher.DispatchToProject(ctx, projectID, alert); err != nil {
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

func alertFor(event sdk.Event) *observability.AlertEvent {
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
	status := observability.AlertStatusResolved
	title := "Task selesai"
	message := fmt.Sprintf("Task %s selesai.", event.Scope.ResourceID)
	switch event.Type {
	case "task.blocked":
		targetType = "task"
		status = observability.AlertStatusFiring
		title = "Task terblokir"
		message = fmt.Sprintf("Task %s terblokir dan butuh tindakan.", event.Scope.ResourceID)
	case "deployment.succeeded":
		targetType = "deployment"
		title = "Deploy berhasil"
		message = fmt.Sprintf("Deploy %s berhasil.", event.Scope.ResourceID)
	case "deployment.failed":
		targetType = "deployment"
		status = observability.AlertStatusFiring
		title = "Deploy gagal"
		message = fmt.Sprintf("Deploy %s gagal.", event.Scope.ResourceID)
	}
	if payload.Title != "" {
		title = payload.Title
	}
	if payload.Message != "" {
		message = payload.Message
	}
	return &observability.AlertEvent{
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
