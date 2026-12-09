# Building an extension

Extensions are Go packages compiled into Cuan. There is no runtime loading and
no download from the network: adding an extension means adding a package and one
entry in the build-time registration file. An extension imports only
`github.com/buchin/cuan/pkg/extensions` (and the standard library). Importing
`github.com/buchin/cuan/internal/...` is forbidden; Go rejects it from another
module and it would stop the package from moving to its own repository.

The runnable reference is [`examples/extensions/hello`](../../examples/extensions/hello).

## 1. Package layout

One directory per extension. The example contains:

- `hello.go`: manifest, typed config and one listener;
- `hello_test.go`: a test that uses only the public SDK.

## 2. Manifest

Declare the ID, version, API version, capabilities and config schema together.
Every handler must have a matching capability:

```go
Manifest: sdk.Manifest{
    ID:           "example.hello",
    Name:         "Hello",
    Version:      "1.0.0",
    APIVersion:   sdk.APIVersion,
    Capabilities: []string{"event:" + sdk.EventTypeTaskCompleted},
    Config: []sdk.ConfigField{
        {Key: "greeting", Label: "Greeting", Type: sdk.ConfigText, Default: "Task selesai"},
    },
},
```

Supported capability prefixes are `filter`, `validate`, `event`, `connector`,
`action`, `markdown`, `parser`, `view` and `search:provide`. IDs follow
`owner.name` with lowercase segments.

## 3. Constructor and registration

Return an `sdk.Plugin` from an explicit constructor. Host dependencies arrive as
constructor arguments typed as functions or interfaces the extension declares, so
the extension never imports a host package:

```go
type Recorder func(sdk.TaskPayload)

func New(record Recorder) sdk.Plugin {
    greeter := &greeter{record: record}
    return sdk.Plugin{
        Manifest:  manifest,
        Configure: greeter.configure,
        Listeners: map[string]sdk.Listener{
            sdk.EventTypeTaskCompleted: greeter.listen,
        },
    }
}
```

The host calls the constructor while bootstrapping, then `Registry.Register`.
A package becomes part of the build only when it is listed in
`internal/extensions/registered.go`:

```go
func Packages(host Host) []sdk.Plugin {
    return []sdk.Plugin{
        notify.New(host.Deliver, host.EventsEnabled),
    }
}
```

Add the constructor to that slice, plus any host dependency field it needs in
`Host`. No other Cuan file changes. Removing the line removes the extension.

## 4. Typed config

The `Config` schema in the manifest is the contract; validate the raw value with
the matching Go type:

```go
type Config struct {
    Greeting string `json:"greeting,omitempty"`
}

func (g *greeter) configure(raw json.RawMessage) error {
    cfg, err := sdk.DecodeConfig[Config](configFields, raw)
    if err != nil {
        return err
    }
    ...
}
```

`DecodeConfig` rejects undeclared fields, wrong types, missing required fields
and values outside `ConfigField.Options`. The host calls `Configure` at
registration and whenever it reapplies persisted state; a rejected config
disables only this extension. Persisted host configuration is authoritative:
an extension must not override state the host already stored.

## 5. Task and deployment events

Listeners select a stable event type and decode the stable payload:

```go
func (g *greeter) listen(_ context.Context, event sdk.Event) error {
    task, err := event.Task() // sdk.TaskPayload
    if err != nil {
        return err
    }
    ...
}
```

Available types and payloads:

| Event type | Decoder | Payload |
| --- | --- | --- |
| `task.status_changed` | `event.Task()` | `TaskPayload` |
| `task.completed` | `event.Task()` | `TaskPayload` |
| `task.blocked` | `event.Task()` | `TaskPayload` |
| `deployment.succeeded` | `event.Deployment()` | `DeploymentPayload` |
| `deployment.failed` | `event.Deployment()` | `DeploymentPayload` |

Events are emitted after the work is persisted. A listener failure is reported
to the host but never rolls back the committed task or deployment.

## 6. Test and compile locally

```sh
go test ./pkg/extensions ./extensions/... ./examples/...
go build ./...
```

The build-time registration path itself is covered by
`go test ./internal/extensions` and by the server bootstrap test:

```sh
go test ./internal/extensions ./internal/server -run 'Extension|Packages'
```

## Limits

- Build-time only. No runtime package loading, no marketplace, no network
  download.
- Extensions cannot import `internal/`.
- Capabilities are an allowlist; undeclared handlers are rejected at registration.
- Callbacks run with a 500 ms timeout, at most 8 concurrently, and recover from
  panics. A slow or failing extension reports an error and does not block the
  committed operation.
- Per-project scope is enforced by the host; an extension cannot widen it.
