package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/go-chi/chi/v5"
)

// PromptSizeInventory reports the current read-only byte footprint per
// resource category so owners and agents can track prompt bloat (Phase 0).
type PromptSizeInventory struct {
	SecretsKeysBytes  int `json:"secrets_keys_bytes"`
	ToolsBytes        int `json:"tools_bytes"`
	SkillsBytes       int `json:"skills_bytes"`
	TasteBytes        int `json:"taste_bytes"`
	InstructionsBytes int `json:"instructions_bytes"`
	TotalAutoBytes    int `json:"total_auto_bytes"`
	TotalPullBytes    int `json:"total_pull_bytes"`
}

// Phase5Telemetry tracks pull-based migration coverage and rollback readiness
// before push inheritance is retired (Phase 5).
type Phase5Telemetry struct {
	TotalResources      int `json:"total_resources"`
	PullOrApprovalCount int `json:"pull_or_approval_count"`
	LegacyAutoCount     int `json:"legacy_auto_count"`
	SecretKeysTotal     int `json:"secret_keys_total"`
	SecretKeysProtected int `json:"secret_keys_protected"`
	SharedKeysIsolated  int `json:"shared_keys_isolated"`
	PullCoveragePercent int `json:"pull_coverage_percent"`
	DecommissionReady   bool `json:"decommission_ready"`
	AuditEventsCount    int `json:"audit_events_count"`
}

func computePhase5Telemetry(resources []taskResource, auditCount int) Phase5Telemetry {
	var tel Phase5Telemetry
	tel.TotalResources = len(resources)
	tel.AuditEventsCount = auditCount
	for _, r := range resources {
		if r.AccessMode == "pull" || r.AccessMode == "approval" {
			tel.PullOrApprovalCount++
		} else if r.LegacyCompatibility {
			tel.LegacyAutoCount++
		}
		if r.Category == "secret" {
			tel.SecretKeysTotal++
			if r.AccessMode == "pull" || r.AccessMode == "approval" {
				tel.SecretKeysProtected++
			}
			if r.Scope == "shared" {
				tel.SharedKeysIsolated++
			}
		}
	}
	if tel.TotalResources > 0 {
		tel.PullCoveragePercent = (tel.PullOrApprovalCount * 100) / tel.TotalResources
	}
	tel.DecommissionReady = tel.SecretKeysTotal == tel.SecretKeysProtected
	return tel
}

func (s *Server) projectResourceCatalogWithInventory(ctx context.Context, projectID string, metadata []byte) ([]taskResource, PromptSizeInventory) {
	settings := project.SettingsFromMetadata(metadata)
	now := time.Now().UTC()
	resources := make([]taskResource, 0)
	var inv PromptSizeInventory
	seenSecrets := map[string]bool{}

	for _, key := range project.EnvironmentKeyNames(metadata) {
		seenSecrets[key] = true
		id := "secret:" + key
		authorized, mode, _, grant := project.EvaluateResourceAccess(settings, id, "", project.DefaultSecretAccessMode(key), now)
		risk := "sensitive_credential"
		riskLevel := "medium"
		if project.IsBroadScopeCredential(key) {
			risk = "broad_scope_credential"
			riskLevel = "high"
		}
		_, configured := settings.ResourceAccessModes[id]
		item := taskResource{
			ID:                  id,
			Category:            "secret",
			Name:                key,
			Summary:             "Credential stored for this project",
			Scope:               "project",
			AccessMode:          mode,
			Risk:                risk,
			RiskLevel:           riskLevel,
			Authorized:          authorized,
			PolicyVersion:       settings.ResourcePolicyVersion,
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus = grant.Status
			item.ExpiresAt = grant.ExpiresAt
		}
		resources = append(resources, item)
		inv.SecretsKeysBytes += len(key)
	}
	if s.projectSvc != nil && projectID != project.ProjectIDOps {
		if sharedKeys, err := s.projectSvc.ListSharedEnvironmentKeys(ctx); err == nil {
			for _, key := range sharedKeys {
				if seenSecrets[key] {
					continue
				}
				id := "secret:" + key
				authorized, mode, _, grant := project.EvaluateResourceAccess(settings, id, "", project.DefaultSecretAccessMode(key), now)
				risk := "sensitive_credential"
				riskLevel := "medium"
				if project.IsBroadScopeCredential(key) {
					risk = "broad_scope_credential"
					riskLevel = "high"
				}
				_, configured := settings.ResourceAccessModes[id]
				item := taskResource{
					ID:                  id,
					Category:            "secret",
					Name:                key,
					Summary:             "Shared credential stored in Cuan (isolated from task snapshots)",
					Scope:               "shared",
					AccessMode:          mode,
					Risk:                risk,
					RiskLevel:           riskLevel,
					Authorized:          authorized,
					PolicyVersion:       settings.ResourcePolicyVersion,
					LegacyCompatibility: !configured,
				}
				if grant != nil {
					item.GrantStatus = grant.Status
					item.ExpiresAt = grant.ExpiresAt
				}
				resources = append(resources, item)
				inv.SecretsKeysBytes += len(key)
			}
		}
	}
	s.syncMCPRegistryState(ctx)
	for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject("agent_cuan", projectID).Tools {
		id := "tool:" + tool.Name
		mode := remoteToolAccessMode(settings.ResourceAccessModes, tool)
		_, configured := remoteToolConfiguredAccessMode(settings.ResourceAccessModes, tool)
		evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, "", mode, now)
		item := taskResource{
			ID:                  id,
			Category:            "tool",
			Name:                tool.Name,
			Summary:             truncateProjectText(tool.Description, 240),
			Scope:               "project",
			AccessMode:          evalMode,
			Risk:                "external_action",
			RiskLevel:           "medium",
			Authorized:          evalOK && s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject("agent_cuan", projectID, tool.Name) == nil,
			PolicyVersion:       settings.ResourcePolicyVersion,
			SizeBytes:           len(tool.Name) + len(tool.Description),
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus = grant.Status
			item.ExpiresAt = grant.ExpiresAt
		}
		resources = append(resources, item)
		inv.ToolsBytes += item.SizeBytes
		if evalMode == "auto" {
			inv.TotalAutoBytes += item.SizeBytes
		} else {
			inv.TotalPullBytes += item.SizeBytes
		}
	}
	for _, skill := range s.MCPRegistry().ActiveSkillsForAgent("agent_cuan") {
		if skill == nil {
			continue
		}
		id := "context:" + skill.ID
		mode, configured := settings.ResourceAccessModes[id]
		if mode != "auto" && mode != "pull" && mode != "approval" {
			mode, configured = "auto", false
		}
		evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, "", mode, now)
		size := len(strings.TrimSpace(skill.Content))
		item := taskResource{
			ID:                  id,
			Category:            "context",
			Name:                skill.Name,
			Summary:             skill.Description,
			Scope:               "global",
			AccessMode:          evalMode,
			Risk:                "read_only",
			RiskLevel:           "low",
			Authorized:          evalOK,
			PolicyVersion:       settings.ResourcePolicyVersion,
			SizeBytes:           size,
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus = grant.Status
			item.ExpiresAt = grant.ExpiresAt
		}
		resources = append(resources, item)
		inv.SkillsBytes += size
		if evalMode == "auto" {
			inv.TotalAutoBytes += size
		} else {
			inv.TotalPullBytes += size
		}
	}
	if strings.TrimSpace(settings.Goal) != "" || strings.TrimSpace(settings.Instructions) != "" {
		id := "context:project:instructions"
		mode, configured := settings.ResourceAccessModes[id]
		if mode != "auto" && mode != "pull" && mode != "approval" {
			mode, configured = "auto", false
		}
		evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, "", mode, now)
		size := len(strings.TrimSpace(settings.Goal)) + len(strings.TrimSpace(settings.Instructions))
		item := taskResource{
			ID:                  id,
			Category:            "context",
			Name:                "Project instructions",
			Summary:             "Project goal and working instructions",
			Scope:               "project",
			AccessMode:          evalMode,
			Risk:                "read_only",
			RiskLevel:           "low",
			Authorized:          evalOK,
			PolicyVersion:       settings.ResourcePolicyVersion,
			SizeBytes:           size,
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus = grant.Status
			item.ExpiresAt = grant.ExpiresAt
		}
		resources = append(resources, item)
		inv.InstructionsBytes += size
		if evalMode == "auto" {
			inv.TotalAutoBytes += size
		} else {
			inv.TotalPullBytes += size
		}
	}
	for _, tasteItem := range []struct {
		id, name, summary, body string
	}{
		{"context:taste:brand", "Brand Taste", "Brand voice, tone, and messaging preferences", s.formatBrandTastePrompt(ctx)},
		{"context:taste:technical", "Technical Taste", "Engineering conventions and safety preferences", s.formatTechnicalTastePrompt(ctx)},
	} {
		if strings.TrimSpace(tasteItem.body) == "" {
			continue
		}
		mode, configured := settings.ResourceAccessModes[tasteItem.id]
		if mode != "auto" && mode != "pull" && mode != "approval" {
			mode, configured = "auto", false
		}
		evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, tasteItem.id, "", mode, now)
		size := len(strings.TrimSpace(tasteItem.body))
		item := taskResource{
			ID:                  tasteItem.id,
			Category:            "context",
			Name:                tasteItem.name,
			Summary:             tasteItem.summary,
			Scope:               "global",
			AccessMode:          evalMode,
			Risk:                "read_only",
			RiskLevel:           "low",
			Authorized:          evalOK,
			PolicyVersion:       settings.ResourcePolicyVersion,
			SizeBytes:           size,
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus = grant.Status
			item.ExpiresAt = grant.ExpiresAt
		}
		resources = append(resources, item)
		inv.TasteBytes += size
		if evalMode == "auto" {
			inv.TotalAutoBytes += size
		} else {
			inv.TotalPullBytes += size
		}
	}
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Category == resources[j].Category {
			return strings.ToLower(resources[i].Name) < strings.ToLower(resources[j].Name)
		}
		return resources[i].Category < resources[j].Category
	})
	return resources, inv
}

func (s *Server) projectResourceCatalog(ctx context.Context, projectID string, metadata []byte) []taskResource {
	resources, _ := s.projectResourceCatalogWithInventory(ctx, projectID, metadata)
	return resources
}

func remoteToolAccessMode(modes map[string]string, tool mcp.ToolDefinition) string {
	if mode, ok := remoteToolConfiguredAccessMode(modes, tool); ok {
		return mode
	}
	return "auto"
}

func remoteToolConfiguredAccessMode(modes map[string]string, tool mcp.ToolDefinition) (string, bool) {
	if mode := modes["tool:"+tool.Name]; mode == "auto" || mode == "pull" || mode == "approval" {
		return mode, true
	}
	if tool.RemoteName != "" {
		if mode := modes["tool:"+tool.RemoteName]; mode == "auto" || mode == "pull" || mode == "approval" {
			return mode, true
		}
	}
	return "", false
}

func (s *Server) handleProjectResourceCatalog(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found.")
		return
	}
	settings := project.SettingsFromMetadata(p.Metadata)
	resources, inventory := s.projectResourceCatalogWithInventory(r.Context(), p.ID, p.Metadata)
	events := listResourceAuditEvents(p.ID, "", 30)
	respondJSON(w, http.StatusOK, map[string]any{
		"resources":        resources,
		"policy_version":   settings.ResourcePolicyVersion,
		"prompt_inventory": inventory,
		"audit_events":     events,
		"phase5_telemetry": computePhase5Telemetry(resources, len(events)),
	})
}

func (s *Server) handleProjectResourceAccessMode(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var request struct {
		ID   string `json:"id"`
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&request); err != nil || strings.TrimSpace(request.ID) == "" {
		respondJSONError(w, http.StatusBadRequest, "Choose a resource and access mode.")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), projectID)
	if err != nil || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found.")
		return
	}
	found := false
	for _, item := range s.projectResourceCatalog(r.Context(), p.ID, p.Metadata) {
		if item.ID == request.ID {
			found = true
			break
		}
	}
	if !found {
		respondJSONError(w, http.StatusNotFound, "Resource is unavailable for this project.")
		return
	}
	updated, err := s.projectSvc.SetResourceAccessMode(r.Context(), projectID, request.ID, request.Mode)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	parts := strings.SplitN(request.ID, ":", 2)
	recordResourceAudit(ResourceAuditEvent{
		ProjectID:     projectID,
		ActorID:       owner,
		ResourceID:    request.ID,
		Category:      parts[0],
		ResourceName:  parts[1],
		Operation:     "policy_update",
		Decision:      "allow",
		ReasonCode:    "mode_" + request.Mode,
		PolicyVersion: project.SettingsFromMetadata(updated.Metadata).ResourcePolicyVersion,
	})
	respondJSON(w, http.StatusOK, map[string]any{"project": updated, "id": request.ID, "mode": request.Mode, "policy_version": project.SettingsFromMetadata(updated.Metadata).ResourcePolicyVersion})
}

func (s *Server) handleProjectResourceGrant(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var request struct {
		ID         string `json:"id"`
		Scope      string `json:"scope"`
		TaskID     string `json:"task_id"`
		TTLMinutes int    `json:"ttl_minutes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&request); err != nil || strings.TrimSpace(request.ID) == "" {
		respondJSONError(w, http.StatusBadRequest, "Choose a resource to approve.")
		return
	}
	if request.Scope == "" {
		request.Scope = "project"
	}
	ttl := time.Duration(0)
	if request.TTLMinutes > 0 {
		ttl = time.Duration(request.TTLMinutes) * time.Minute
	}
	updated, grant, err := s.projectSvc.GrantResourceAccess(r.Context(), projectID, request.ID, request.Scope, request.TaskID, owner, ttl)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	parts := strings.SplitN(request.ID, ":", 2)
	recordResourceAudit(ResourceAuditEvent{
		TaskID:        grant.TaskID,
		ProjectID:     projectID,
		ActorID:       owner,
		ResourceID:    request.ID,
		Category:      parts[0],
		ResourceName:  parts[1],
		Operation:     "grant",
		Decision:      "allow",
		ReasonCode:    "owner_approved",
		PolicyVersion: grant.PolicyVersion,
	})
	respondJSON(w, http.StatusOK, map[string]any{"project": updated, "grant": grant})
}

func (s *Server) handleProjectResourceRevoke(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var request struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&request); err != nil || strings.TrimSpace(request.ID) == "" {
		respondJSONError(w, http.StatusBadRequest, "Choose a resource to revoke.")
		return
	}
	updated, err := s.projectSvc.RevokeResourceAccess(r.Context(), projectID, request.ID, owner)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	parts := strings.SplitN(request.ID, ":", 2)
	version := project.SettingsFromMetadata(updated.Metadata).ResourcePolicyVersion
	recordResourceAudit(ResourceAuditEvent{
		ProjectID:     projectID,
		ActorID:       owner,
		ResourceID:    request.ID,
		Category:      parts[0],
		ResourceName:  parts[1],
		Operation:     "revoke",
		Decision:      "deny",
		ReasonCode:    "owner_revoked",
		PolicyVersion: version,
	})
	respondJSON(w, http.StatusOK, map[string]any{"project": updated, "id": request.ID, "status": "revoked", "policy_version": version})
}

func (s *Server) handleProjectResourceAudit(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	projectID := chi.URLParam(r, "id")
	resourceID := strings.TrimSpace(r.URL.Query().Get("resource_id"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	respondJSON(w, http.StatusOK, map[string]any{"events": listResourceAuditEvents(projectID, resourceID, limit)})
}

func (s *Server) handleProjectResourceMigrate(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var request struct {
		DryRun bool `json:"dry_run"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&request)
	p, err := s.projectSvc.Get(r.Context(), projectID)
	if err != nil || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found.")
		return
	}
	catalog := s.projectResourceCatalog(r.Context(), p.ID, p.Metadata)
	ids := make([]string, 0, len(catalog))
	for _, item := range catalog {
		ids = append(ids, item.ID)
	}
	preview, err := s.projectSvc.MigrateResourceAccessDefaults(r.Context(), projectID, ids, request.DryRun)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if preview.Applied {
		recordResourceAudit(ResourceAuditEvent{
			ProjectID:     projectID,
			ActorID:       owner,
			Category:      "catalog",
			ResourceName:  "safe_defaults",
			Operation:     "migrate",
			Decision:      "allow",
			ReasonCode:    "phase4_default_switch",
			PolicyVersion: preview.PolicyVersion,
		})
	}
	respondJSON(w, http.StatusOK, preview)
}

func (s *Server) handleProjectResourceRollback(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project settings are unavailable.")
		return
	}
	projectID := chi.URLParam(r, "id")
	var request struct {
		ID                string `json:"id"`
		Mode              string `json:"mode"`
		ConfirmBroadScope bool   `json:"confirm_broad_scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&request); err != nil || strings.TrimSpace(request.ID) == "" {
		respondJSONError(w, http.StatusBadRequest, "Choose a resource to roll back.")
		return
	}
	targetMode := strings.TrimSpace(request.Mode)
	if targetMode == "" {
		targetMode = "auto"
	}
	if targetMode != "auto" && targetMode != "pull" && targetMode != "approval" {
		respondJSONError(w, http.StatusBadRequest, "Invalid rollback access mode.")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), projectID)
	if err != nil || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found.")
		return
	}
	parts := strings.SplitN(request.ID, ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		respondJSONError(w, http.StatusBadRequest, "Invalid resource ID.")
		return
	}
	if parts[0] == "secret" && project.IsBroadScopeCredential(parts[1]) && targetMode == "auto" && !request.ConfirmBroadScope {
		respondJSONError(w, http.StatusBadRequest, "Broad-scope credential rollback to auto requires explicit confirmation.")
		return
	}
	found := false
	for _, item := range s.projectResourceCatalog(r.Context(), p.ID, p.Metadata) {
		if item.ID == request.ID {
			found = true
			break
		}
	}
	if !found {
		respondJSONError(w, http.StatusNotFound, "Resource is unavailable for this project.")
		return
	}
	if err := recordResourceAuditErr(ResourceAuditEvent{
		ProjectID:    projectID,
		ActorID:      owner,
		ResourceID:   request.ID,
		Category:     parts[0],
		ResourceName: parts[1],
		Operation:    "rollback",
		Decision:     "allow",
		ReasonCode:   "phase5_rollback_" + targetMode,
	}); err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
		return
	}
	updated, err := s.projectSvc.SetResourceAccessMode(r.Context(), projectID, request.ID, targetMode)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	version := project.SettingsFromMetadata(updated.Metadata).ResourcePolicyVersion
	respondJSON(w, http.StatusOK, map[string]any{
		"project":        updated,
		"id":             request.ID,
		"mode":           targetMode,
		"policy_version": version,
		"rolled_back":    true,
	})
}
