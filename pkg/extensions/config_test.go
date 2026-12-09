package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func configPlugin(applied *json.RawMessage) Plugin {
	return Plugin{
		Manifest: Manifest{ID: "test.notify", Name: "Notify", Version: "1.0.0", APIVersion: APIVersion,
			Capabilities: []string{"event:task.completed"}},
		Configure: func(raw json.RawMessage) error {
			if len(raw) == 0 {
				return nil
			}
			var cfg struct {
				Events []string `json:"events"`
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				return err
			}
			for _, event := range cfg.Events {
				if event != "task.completed" {
					return errors.New("unsupported event")
				}
			}
			if applied != nil {
				*applied = append(json.RawMessage{}, raw...)
			}
			return nil
		},
		Listeners: map[string]Listener{"task.completed": func(context.Context, Event) error { return nil }},
	}
}

func TestInvalidConfigIsolatedToExtension(t *testing.T) {
	registry := New()
	if err := registry.Register(configPlugin(nil)); err != nil {
		t.Fatal(err)
	}
	if err := registry.Apply("test.notify", PersistedState{Enabled: true, Config: json.RawMessage(`{"events":["bogus"]}`)}); err == nil {
		t.Fatal("expected invalid config to be rejected")
	}
	status := registry.List()[0]
	if status.Enabled || status.Error == "" {
		t.Fatalf("expected disabled extension with recorded error, got %+v", status)
	}
	if err := registry.Enable("test.notify"); err == nil {
		t.Fatal("a config-invalid extension must not enable")
	}
	if err := registry.Configure("test.notify", json.RawMessage(`{"events":["task.completed"]}`)); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if registry.List()[0].Error != "" {
		t.Fatal("valid config should clear the recorded error")
	}
}

func TestHostReapplyRestoresEnabledState(t *testing.T) {
	var applied json.RawMessage
	first := New()
	if err := first.Register(configPlugin(&applied)); err != nil {
		t.Fatal(err)
	}
	if err := first.Configure("test.notify", json.RawMessage(`{"events":["task.completed"]}`)); err != nil {
		t.Fatal(err)
	}
	if err := first.Enable("test.notify"); err != nil {
		t.Fatal(err)
	}
	state := PersistedState{Enabled: first.Enabled("test.notify"), Config: append(json.RawMessage{}, applied...)}

	restarted := New()
	if err := restarted.Register(configPlugin(&applied)); err != nil {
		t.Fatal(err)
	}
	if restarted.Enabled("test.notify") {
		t.Fatal("fresh registry must start disabled before reapply")
	}
	if err := restarted.Apply("test.notify", state); err != nil {
		t.Fatalf("reapply failed: %v", err)
	}
	if !restarted.Enabled("test.notify") {
		t.Fatal("host reapply did not restore persisted enabled state")
	}
	if !reflect.DeepEqual(applied, state.Config) {
		t.Fatalf("typed config not restored: %s", applied)
	}
}

func TestTimeoutAndPanicIsolationRemain(t *testing.T) {
	registry := New()
	registry.timeout = 20 * time.Millisecond
	plugin := Plugin{
		Manifest: Manifest{ID: "test.slow", Name: "Slow", Version: "1.0.0", APIVersion: APIVersion,
			Capabilities: []string{"event:task.completed", "event:task.blocked"}},
		Listeners: map[string]Listener{
			"task.completed": func(ctx context.Context, e Event) error { <-ctx.Done(); return ctx.Err() },
			"task.blocked":   func(context.Context, Event) error { panic("boom") },
		},
	}
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable("test.slow"); err != nil {
		t.Fatal(err)
	}
	failures := registry.Publish(context.Background(), Event{ID: "e1", Type: "task.completed", Version: 1})
	if len(failures) != 1 || !errors.Is(failures[0], context.DeadlineExceeded) {
		t.Fatalf("expected timeout failure, got %v", failures)
	}
	failures = registry.Publish(context.Background(), Event{ID: "e2", Type: "task.blocked", Version: 1})
	if len(failures) != 1 || !errors.Is(failures[0], ErrCallback) {
		t.Fatalf("expected panic isolation, got %v", failures)
	}
}
