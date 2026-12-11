package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/buchin/cuan/extensions/notify"
	cuanDB "github.com/buchin/cuan/internal/db"
	hostExtensions "github.com/buchin/cuan/internal/extensions"
	"github.com/buchin/cuan/internal/observability"
	sdk "github.com/buchin/cuan/pkg/extensions"
	"github.com/go-chi/chi/v5"
)

// SetExtensionRegistry is a bootstrap operation, before serving requests. Native
// extensions are trusted application code; runtime package installation is not supported.
func (s *Server) SetExtensionRegistry(registry *sdk.Registry) {
	s.extensions = registry
	if registry != nil {
		registry.SetScopeGate(s.extensionScopeActive)
	}
	if s.taskSvc != nil {
		s.taskSvc.SetExtensionRegistry(registry)
	}
}

// extensionScopeActive is the host activation policy consulted by the registry
// for scopes without an installation-wide enable. It resolves the persisted
// per-project toggle, so opting in from project Settings is authoritative for
// runtime delivery without a separate installation-wide flag.
func (s *Server) extensionScopeActive(ctx context.Context, id string, scope sdk.Scope) bool {
	if id != notify.ExtensionID {
		return false
	}
	return s.extensionEventsEnabled(ctx, scope.ProjectID)
}

// bootstrapExtensions registers the trusted build-time extensions and reapplies
// their persisted lifecycle state. An invalid config only disables that
// extension and is reported through its status; startup continues.
func (s *Server) bootstrapExtensions(ctx context.Context) {
	if s.extensions == nil {
		return
	}
	packages := hostExtensions.Packages(hostExtensions.Host{
		Deliver:       s.deliverExtensionAlert,
		EventsEnabled: s.extensionEventsEnabled,
	})
	for _, plugin := range packages {
		if err := s.extensions.Register(plugin); err != nil {
			log.Printf("extension registration failed id=%s: %v", plugin.Manifest.ID, err)
			continue
		}
	}
	states, err := s.extensionStates(ctx)
	if err != nil {
		log.Printf("extension state load failed: %v", err)
		return
	}
	for _, state := range states {
		if state.ProjectID != "" {
			continue
		}
		cfg := state.Config
		fields := s.extensionConfigFields(state.ExtensionID)
		decrypted, decErr := s.decryptExtensionConfig(fields, cfg)
		if decErr != nil {
			// Do not Apply ciphertext as runtime config. Startup continues and
			// the extension stays disabled until its config can be decrypted.
			log.Printf("extension secret config decrypt failed id=%s: %v", state.ExtensionID, decErr)
			continue
		}
		cfg = decrypted
		if err := s.extensions.Apply(state.ExtensionID, sdk.PersistedState{Enabled: state.Enabled, Config: cfg}); err != nil {
			log.Printf("extension state reapply failed id=%s: %v", state.ExtensionID, err)
		}
	}
}

// deliverExtensionAlert adapts the plugin-owned Alert to the host's existing
// channel dispatcher. The extension never imports host packages.
func (s *Server) deliverExtensionAlert(ctx context.Context, projectID string, alert notify.Alert) error {
	if s.obsAlertDispatcher == nil {
		return errors.New("notification dispatcher unavailable")
	}
	status := observability.AlertStatusResolved
	if alert.Status == notify.AlertStatusFiring {
		status = observability.AlertStatusFiring
	}
	return s.obsAlertDispatcher.DispatchToProject(ctx, projectID, &observability.AlertEvent{
		IncidentID: alert.IncidentID,
		ProjectID:  alert.ProjectID,
		TargetType: alert.TargetType,
		TargetID:   alert.TargetID,
		Title:      alert.Title,
		Message:    alert.Message,
		Status:     status,
		Timestamp:  alert.Timestamp,
		Data:       alert.Data,
	})
}

// extensionEventsEnabled resolves the per-project delivery toggle, falling back
// to the installation-wide extension state when no project override exists.
func (s *Server) extensionEventsEnabled(ctx context.Context, projectID string) bool {
	if s.extensions == nil {
		return false
	}
	if s.extensionStateRepo != nil {
		state, err := s.extensionStateRepo.GetExtensionState(ctx, notify.ExtensionID, projectID)
		if err == nil {
			return state.Enabled
		}
		if !errors.Is(err, cuanDB.ErrExtensionStateNotFound) {
			log.Printf("extension state read failed project=%s: %v", projectID, err)
		}
	}
	return s.extensions.Enabled(notify.ExtensionID)
}

func (s *Server) extensionStates(ctx context.Context) ([]cuanDB.ExtensionState, error) {
	if s.extensionStateRepo == nil {
		return nil, nil
	}
	return s.extensionStateRepo.ListExtensionStates(ctx)
}

// publishDeploymentExtensionEvent emits exactly one deployment event per
// deployment and final status. The deterministic ID makes duplicate call sites
// idempotent instead of delivering twice.
func (s *Server) publishDeploymentExtensionEvent(ctx context.Context, projectID, deploymentID, status string) {
	if s.extensions == nil || projectID == "" || deploymentID == "" {
		return
	}
	kind := "deployment.succeeded"
	if status != cuanDB.DeploymentStatusSuccess {
		kind = "deployment.failed"
	}
	data, err := json.Marshal(sdk.DeploymentPayload{DeploymentID: deploymentID, ProjectID: projectID, Status: status})
	if err != nil {
		log.Printf("extension deployment event payload failed deployment=%s: %v", deploymentID, err)
		return
	}
	sum := sha256.Sum256([]byte(kind + ":" + projectID + ":" + deploymentID))
	eventID := hex.EncodeToString(sum[:])
	if _, loaded := s.deploymentEventsPublished.LoadOrStore(eventID, true); loaded {
		return
	}
	event := sdk.Event{
		ID:      eventID,
		Type:    kind,
		Version: sdk.EventPayloadVersion,
		Scope:   sdk.Scope{ProjectID: projectID, ResourceID: deploymentID},
		At:      time.Now().UTC(),
		Data:    data,
	}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
	defer cancel()
	if failures := s.extensions.Publish(bounded, event); len(failures) > 0 {
		log.Printf("extension deployment event delivery incomplete type=%s failures=%d", kind, len(failures))
	}
}

func (s *Server) prepareExtension(ctx context.Context, point string, scope sdk.Scope, input, output any) error {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if s.extensions != nil {
		raw, err = s.extensions.Prepare(ctx, point, scope, raw)
		if err != nil {
			return err
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(output); err != nil {
		return err
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return sdk.ErrCallback
	}
	return nil
}
func (s *Server) publishExtension(ctx context.Context, kind, resource, project string, at time.Time) {
	if s.extensions == nil {
		return
	}
	event := sdk.Event{ID: delegationMessageID(kind + ":" + resource + ":" + at.Format(time.RFC3339Nano)), Type: kind, Version: 1, Scope: sdk.Scope{ProjectID: project, ResourceID: resource}, At: at}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
	defer cancel()
	if failures := s.extensions.Publish(bounded, event); len(failures) > 0 {
		log.Printf("extension event delivery incomplete type=%s failures=%d", kind, len(failures))
	}
}
func (s *Server) handleExtensions(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	items := []sdk.Status{}
	if s.extensions != nil {
		items = s.extensions.List()
	}
	projectID := r.URL.Query().Get("project_id")
	states, _ := s.extensionStates(r.Context())
	byID := map[string]cuanDB.ExtensionState{}
	for _, state := range states {
		if state.ProjectID == projectID {
			byID[state.ExtensionID] = state
		}
	}
	extensions := make([]map[string]any, 0, len(items))
	for _, item := range items {
		entry := map[string]any{"manifest": item.Manifest, "enabled": item.Enabled, "error": item.Error}
		if state, ok := byID[item.Manifest.ID]; ok {
			entry["enabled"] = state.Enabled
		}
		extensions = append(extensions, entry)
	}
	respondJSON(w, 200, map[string]any{"api_version": sdk.APIVersion, "extensions": extensions, "installation": "trusted build-time extensions"})
}

// handleUpdateExtension persists the per-extension (or per-project) switch and
// typed config. Invalid config is rejected without changing the stored state.
func (s *Server) handleUpdateExtension(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.extensions == nil || s.extensionStateRepo == nil {
		respondJSONError(w, 404, "Extension unavailable")
		return
	}
	id := chi.URLParam(r, "extensionID")
	var body struct {
		ProjectID string          `json:"project_id"`
		Enabled   bool            `json:"enabled"`
		Config    json.RawMessage `json:"config"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 70000))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(&struct{}{}) != io.EOF || len(body.ProjectID) > 200 {
		respondJSONError(w, 400, "Invalid extension state")
		return
	}
	if body.ProjectID != "" {
		if s.projectSvc == nil {
			respondJSONError(w, 503, "Projects unavailable")
			return
		}
		if _, err := s.projectSvc.Get(r.Context(), body.ProjectID); err != nil {
			respondJSONError(w, 404, "Project not found")
			return
		}
	}
	if len(body.Config) > 0 {
		if err := s.extensions.Validate(id, body.Config); err != nil {
			respondJSONError(w, 422, "Invalid extension configuration")
			return
		}
	}
	if body.ProjectID == "" {
		if len(body.Config) > 0 {
			if err := s.extensions.Configure(id, body.Config); err != nil {
				respondJSONError(w, 422, "Invalid extension configuration")
				return
			}
		}
		if body.Enabled {
			if err := s.extensions.Enable(id); err != nil {
				respondJSONError(w, 422, "Extension cannot be enabled")
				return
			}
		} else {
			s.extensions.Disable(id)
		}
	}
	fields := s.extensionConfigFields(id)
	storedConfig := body.Config
	if len(body.Config) > 0 {
		encrypted, encErr := s.encryptExtensionConfig(fields, body.Config)
		if encErr != nil {
			log.Printf("extension secret encryption failed id=%s: %v", id, encErr)
			respondJSONError(w, 500, "Could not secure extension configuration")
			return
		}
		storedConfig = encrypted
	}
	state := &cuanDB.ExtensionState{ExtensionID: id, ProjectID: body.ProjectID, Enabled: body.Enabled, Config: storedConfig}
	if err := s.extensionStateRepo.UpsertExtensionState(r.Context(), state); err != nil {
		respondJSONError(w, 500, "Could not save extension state")
		return
	}
	// Never echo submitted plaintext or stored ciphertext: respond with a
	// masked view of the configuration.
	responseState := *state
	responseState.Config = sdk.MaskConfig(fields, body.Config)
	respondJSON(w, 200, &responseState)
}
func (s *Server) handleExtensionAction(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	var body struct {
		ProjectID  string          `json:"project_id"`
		ResourceID string          `json:"resource_id"`
		Input      json.RawMessage `json:"input"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 70000))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(&struct{}{}) != io.EOF || len(body.ResourceID) > 200 {
		respondJSONError(w, 400, "Invalid extension action")
		return
	}
	if s.extensions == nil {
		respondJSONError(w, 404, "Extension unavailable")
		return
	}
	if body.ProjectID != "" {
		if s.projectSvc == nil {
			respondJSONError(w, 503, "Projects unavailable")
			return
		}
		if _, err := s.projectSvc.Get(r.Context(), body.ProjectID); err != nil {
			respondJSONError(w, 404, "Project not found")
			return
		}
	}
	result, err := s.extensions.Action(r.Context(), chi.URLParam(r, "extensionID"), chi.URLParam(r, "action"), sdk.Scope{OwnerID: owner, ProjectID: body.ProjectID, ResourceID: body.ResourceID}, body.Input)
	if err != nil {
		if err == sdk.ErrUnavailable {
			respondJSONError(w, 404, "Extension unavailable")
		} else {
			respondJSONError(w, 422, "The extension could not complete this action")
		}
		return
	}
	respondJSON(w, 200, json.RawMessage(result))
}
