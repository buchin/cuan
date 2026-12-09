package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/extensions/notify"
	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/observability"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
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
	payload, err := got[0].Deployment()
	if err != nil || payload.DeploymentID != "dep_1" || payload.Status != cuanDB.DeploymentStatusSuccess {
		t.Fatalf("typed deployment payload lost status: %+v err=%v", payload, err)
	}
}

func TestBootstrapRegistersBuildPackages(t *testing.T) {
	registry := sdk.New()
	s := &Server{extensions: registry}
	s.bootstrapExtensions(context.Background())
	for _, status := range registry.List() {
		if status.Manifest.ID == notify.ExtensionID {
			return
		}
	}
	t.Fatalf("%s missing from bootstrap registration: %+v", notify.ExtensionID, registry.List())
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

// TestProjectToggleDrivesRuntimeDelivery proves the user-facing path: a project
// opt-in persisted by Settings (the extension_state row) activates runtime
// delivery even though the installation-wide flag is never enabled. It then
// emits a deployment.failed and a real task.completed transition and asserts
// each reaches a signed mock webhook.
func TestProjectToggleDrivesRuntimeDelivery(t *testing.T) {
	isolateTestHome(t)
	srv := NewServer(&config.Config{AppMode: "developer", Environment: "test"}, nil)
	ctx := context.Background()
	const secret = "e2e-webhook-secret"

	var count int32
	var mu sync.Mutex
	var signatures []string
	var bodies [][]byte
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		signatures = append(signatures, r.Header.Get("X-Cuan-Signature"))
		bodies = append(bodies, body)
		mu.Unlock()
		atomic.AddInt32(&count, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()
	srv.ObservabilityAlertDispatcher().SetHTTPClient(webhook.Client())

	encrypted, err := srv.ObservabilityAlertDispatcher().EncryptChannelConfig(&observability.ChannelConfig{WebhookURL: webhook.URL, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.obsRepo.CreateAlertChannel(ctx, &cuanDB.AlertChannel{
		ID: "alc_e2e", ProjectID: "proj_e2e", Type: observability.ChannelTypeWebhook, Name: "Webhook", ConfigEncrypted: encrypted, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Persist the project toggle exactly as the Settings handler does; do not
	// touch the registry's installation-wide Enable/Disable state.
	if err := srv.extensionStateRepo.UpsertExtensionState(ctx, &cuanDB.ExtensionState{ExtensionID: notify.ExtensionID, ProjectID: "proj_e2e", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if srv.extensions.Enabled(notify.ExtensionID) {
		t.Fatal("installation-wide extension flag must stay off; project opt-in must not enable it")
	}

	// Deployment failure must notify.
	srv.publishDeploymentExtensionEvent(ctx, "proj_e2e", "dep_e2e", cuanDB.DeploymentStatusFailed)
	if got := atomic.LoadInt32(&count); got != 1 {
		t.Fatalf("deployment.failed produced %d webhook deliveries, want 1", got)
	}

	// A real task transition to done must notify through the task service.
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{ID: "proj_e2e", Name: "E2E", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	created, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "proj_e2e", Title: "Kirim notifikasi"})
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := srv.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &review}); err != nil {
		t.Fatal(err)
	}
	done := task.TaskStatusDone
	note := "Selesai dan terverifikasi."
	if _, err := srv.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &done, CompleteNote: &note}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&count); got != 2 {
		t.Fatalf("task.completed produced %d total webhook deliveries, want 2", got)
	}

	mu.Lock()
	defer mu.Unlock()
	for i, body := range bodies {
		want := "sha256=" + observability.ComputeHMACSHA256(body, secret)
		if signatures[i] != want {
			t.Fatalf("delivery %d HMAC mismatch: got %q want %q", i, signatures[i], want)
		}
	}
	var payload observability.AlertEvent
	if err := json.Unmarshal(bodies[0], &payload); err != nil {
		t.Fatal(err)
	}
	if payload.TargetType != "deployment" || payload.Status != observability.AlertStatusFiring {
		t.Fatalf("expected firing deployment alert, got %+v", payload)
	}
}

// TestAutoDeployOutcomeNotifiesOnceWithValidSignature covers the live auto-deploy
// lane: the deploy coordinator's success and failure handlers persist a final
// deployment status and must forward exactly one signed notification per
// outcome, even when the callback is invoked again for the same deployment.
func TestAutoDeployOutcomeNotifiesOnceWithValidSignature(t *testing.T) {
	isolateTestHome(t)
	srv := NewServer(&config.Config{AppMode: "developer", Environment: "test"}, nil)
	ctx := context.Background()
	const secret = "auto-deploy-webhook-secret"

	var count int32
	var mu sync.Mutex
	var signatures []string
	var bodies [][]byte
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		signatures = append(signatures, r.Header.Get("X-Cuan-Signature"))
		bodies = append(bodies, body)
		mu.Unlock()
		atomic.AddInt32(&count, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()
	srv.ObservabilityAlertDispatcher().SetHTTPClient(webhook.Client())

	encrypted, err := srv.ObservabilityAlertDispatcher().EncryptChannelConfig(&observability.ChannelConfig{WebhookURL: webhook.URL, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.obsRepo.CreateAlertChannel(ctx, &cuanDB.AlertChannel{
		ID: "alc_auto", ProjectID: "proj_auto", Type: observability.ChannelTypeWebhook, Name: "Webhook", ConfigEncrypted: encrypted, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.extensionStateRepo.UpsertExtensionState(ctx, &cuanDB.ExtensionState{ExtensionID: notify.ExtensionID, ProjectID: "proj_auto", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	deps := cuanDB.NewMemoryProjectDeploymentRepository()
	srv.projectDeploymentRepo = deps

	successSHA := strings.Repeat("a", 40)
	successJob := DeployJob{ProjectID: "proj_auto", Branch: "dev", CommitSHA: successSHA, EnqueuedAt: time.Now().UTC().Add(-time.Minute)}
	srv.handleDeployCoordinatorSuccess(ctx, successJob)
	srv.handleDeployCoordinatorSuccess(ctx, successJob)
	if got := atomic.LoadInt32(&count); got != 1 {
		t.Fatalf("auto-deploy success produced %d webhook deliveries, want 1", got)
	}
	stored, err := deps.GetByID(ctx, "dep_"+successSHA[:16])
	if err != nil || stored == nil || stored.Status != cuanDB.DeploymentStatusSuccess {
		t.Fatalf("expected persisted success deployment, got %+v (err=%v)", stored, err)
	}

	failSHA := strings.Repeat("b", 40)
	failJob := DeployJob{ProjectID: "proj_auto", Branch: "dev", CommitSHA: failSHA, EnqueuedAt: time.Now().UTC().Add(-time.Minute)}
	srv.handleDeployCoordinatorFailure(ctx, failJob, errors.New("deploy script failed"))
	srv.handleDeployCoordinatorFailure(ctx, failJob, errors.New("deploy script failed"))
	if got := atomic.LoadInt32(&count); got != 2 {
		t.Fatalf("auto-deploy failure produced %d total webhook deliveries, want 2", got)
	}
	failed, err := deps.GetByID(ctx, "dep_"+failSHA[:16])
	if err != nil || failed == nil || failed.Status != cuanDB.DeploymentStatusFailed {
		t.Fatalf("expected persisted failed deployment, got %+v (err=%v)", failed, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected two captured webhook bodies, got %d", len(bodies))
	}
	for i, body := range bodies {
		want := "sha256=" + observability.ComputeHMACSHA256(body, secret)
		if signatures[i] != want {
			t.Fatalf("delivery %d HMAC mismatch: got %q want %q", i, signatures[i], want)
		}
	}
	statuses := make([]string, 0, 2)
	for _, body := range bodies {
		var payload observability.AlertEvent
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.TargetType != "deployment" {
			t.Fatalf("expected deployment alert, got %+v", payload)
		}
		statuses = append(statuses, payload.Status)
	}
	if statuses[0] != observability.AlertStatusResolved || statuses[1] != observability.AlertStatusFiring {
		t.Fatalf("expected succeeded=resolved and failed=firing, got %v", statuses)
	}
}

// TestReconcileProjectDeploymentsEmitsSuccessOnce verifies the release
// reconciliation path publishes deployment.succeeded exactly once when it marks
// an interrupted deployment successful, including across repeated reconciles.
func TestReconcileProjectDeploymentsEmitsSuccessOnce(t *testing.T) {
	ctx := context.Background()
	repo := cuanDB.NewMemoryProjectDeploymentRepository()
	registry, events := captureEvents(t)

	activeSHA := "0123456789abcdef0123456789abcdef01234567"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "release.json"), []byte(`{"sha":"`+activeSHA+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Server{extensions: registry, projectDeploymentRepo: repo, cuanCurrentPath: dir}

	now := time.Now().UTC()
	if err := repo.Create(ctx, &cuanDB.ProjectDeployment{
		ID: "dep_reconcile", ProjectID: "proj_1", CommitSHA: activeSHA, Branch: "dev",
		Status: cuanDB.DeploymentStatusBuilding, StartedAt: now.Add(-time.Minute), CreatedAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	proj := &project.ProjectResponse{ID: "proj_1", RepoName: "cuan", DefaultBranch: "dev"}
	reconcile := func() {
		deps, err := repo.ListByProjectID(ctx, "proj_1", 50)
		if err != nil {
			t.Fatal(err)
		}
		s.reconcileProjectDeployments(ctx, proj, "", deps)
	}
	reconcile()
	reconcile()

	matched := []sdk.Event{}
	for _, e := range events() {
		if e.Scope.ResourceID == "dep_reconcile" {
			matched = append(matched, e)
		}
	}
	if len(matched) != 1 || matched[0].Type != "deployment.succeeded" {
		t.Fatalf("expected exactly one deployment.succeeded for the reconciled release, got %+v", matched)
	}
	stored, err := repo.GetByID(ctx, "dep_reconcile")
	if err != nil || stored.Status != cuanDB.DeploymentStatusSuccess {
		t.Fatalf("deployment was not persisted as success: %+v err=%v", stored, err)
	}
}
