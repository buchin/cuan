// Package hello is the minimal external extension example used by
// docs/extensions/authoring.md. It imports only the public extension SDK, so it
// builds outside internal/ and can move to its own repository unchanged.
package hello

import (
	"context"
	"encoding/json"

	sdk "github.com/buchin/cuan/pkg/extensions"
)

const ExtensionID = "example.hello"

var configFields = []sdk.ConfigField{
	{Key: "greeting", Label: "Greeting", Type: sdk.ConfigText, Default: "Task selesai"},
}

// Config is the typed configuration validated by the SDK schema above.
type Config struct {
	Greeting string `json:"greeting,omitempty"`
}

// Recorder receives each typed task payload. The host wiring supplies it.
type Recorder func(sdk.TaskPayload)

// New declares the manifest, typed config and the one event listener. Host
// dependencies arrive as explicit constructor arguments.
func New(record Recorder) sdk.Plugin {
	greeter := &greeter{record: record}
	return sdk.Plugin{
		Manifest: sdk.Manifest{
			ID:           ExtensionID,
			Name:         "Hello",
			Version:      "1.0.0",
			APIVersion:   sdk.APIVersion,
			Capabilities: []string{"event:" + sdk.EventTypeTaskCompleted},
			Config:       configFields,
		},
		Configure: greeter.configure,
		Listeners: map[string]sdk.Listener{
			sdk.EventTypeTaskCompleted: greeter.listen,
		},
	}
}

type greeter struct {
	record   Recorder
	greeting string
}

func (g *greeter) configure(raw json.RawMessage) error {
	cfg, err := sdk.DecodeConfig[Config](configFields, raw)
	if err != nil {
		return err
	}
	g.greeting = cfg.Greeting
	if g.greeting == "" {
		g.greeting = "Task selesai"
	}
	return nil
}

func (g *greeter) listen(_ context.Context, event sdk.Event) error {
	task, err := event.Task()
	if err != nil {
		return err
	}
	if g.record != nil {
		g.record(task)
	}
	return nil
}
