package extensionnotify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/observability"
	sdk "github.com/buchin/cuan/pkg/extensions"
)

const testSecret = "notify-test-secret"

func webhookFixture(t *testing.T) (*httptest.Server, *int32, *string, *[]byte) {
	t.Helper()
	var count int32
	var signature string
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&count, 1)
		signature = r.Header.Get("X-Cuan-Signature")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server, &count, &signature, &body
}

func dispatcherFor(t *testing.T, server *httptest.Server) *observability.AlertDispatcher {
	t.Helper()
	repo := cuanDB.NewMemoryObservabilityRepository()
	dispatcher := observability.NewAlertDispatcher(repo, observability.WithAlertHTTPClient(server.Client()))
	encrypted, err := dispatcher.EncryptChannelConfig(&observability.ChannelConfig{WebhookURL: server.URL, Secret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAlertChannel(context.Background(), &cuanDB.AlertChannel{
		ID: "alc_1", ProjectID: "proj_1", Type: observability.ChannelTypeWebhook, Name: "Webhook", ConfigEncrypted: encrypted, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	return dispatcher
}

func TestTaskCompletedDeliversSignedWebhookOnce(t *testing.T) {
	server, count, signature, body := webhookFixture(t)
	registry := sdk.New()
	plugin := New(dispatcherFor(t, server), func(context.Context, string) bool { return true })
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable(ExtensionID); err != nil {
		t.Fatal(err)
	}
	event := sdk.Event{ID: "evt-task-1", Type: "task.completed", Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "task_1"}, At: time.Now().UTC(),
		Data: json.RawMessage(`{"title":"Task selesai"}`)}
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatalf("unexpected listener failure: %v", failures)
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("expected exactly one webhook delivery, got %d", got)
	}
	expected := "sha256=" + observability.ComputeHMACSHA256(*body, testSecret)
	if *signature != expected {
		t.Fatalf("HMAC mismatch: got %q want %q", *signature, expected)
	}
	var alert observability.AlertEvent
	if err := json.Unmarshal(*body, &alert); err != nil {
		t.Fatal(err)
	}
	if alert.IncidentID != event.ID || alert.TargetID != "task_1" {
		t.Fatalf("unexpected alert payload: %+v", alert)
	}

	// Replaying the same Event.ID must stay idempotent.
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatal(failures)
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("Event.ID replay delivered a duplicate notification: %d", got)
	}
}

func TestDeploymentFailedNotifiesAndDisabledProjectSkips(t *testing.T) {
	server, count, _, body := webhookFixture(t)
	registry := sdk.New()
	enabled := true
	plugin := New(dispatcherFor(t, server), func(context.Context, string) bool { return enabled })
	if err := registry.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := registry.Enable(ExtensionID); err != nil {
		t.Fatal(err)
	}
	event := sdk.Event{ID: "evt-deploy-1", Type: "deployment.failed", Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "dep_1"}, At: time.Now().UTC()}
	if failures := registry.Publish(context.Background(), event); len(failures) > 0 {
		t.Fatal(failures)
	}
	var alert observability.AlertEvent
	_ = json.Unmarshal(*body, &alert)
	if alert.Status != observability.AlertStatusFiring || alert.TargetType != "deployment" {
		t.Fatalf("failed deploy must fire a deployment alert, got %+v", alert)
	}
	enabled = false
	next := sdk.Event{ID: "evt-deploy-2", Type: "deployment.failed", Version: 1,
		Scope: sdk.Scope{ProjectID: "proj_1", ResourceID: "dep_2"}, At: time.Now().UTC()}
	if failures := registry.Publish(context.Background(), next); len(failures) > 0 {
		t.Fatal(failures)
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("disabled project still notified: %d", got)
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
