package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/go-chi/chi/v5"
)

// taskResource is deliberately a small metadata-only index. Provider schemas
// and context bodies are returned only by read, after the task grant is checked.
type taskResource struct {
	ID                  string     `json:"id"`
	Category            string     `json:"category"`
	Name                string     `json:"name"`
	Summary             string     `json:"summary,omitempty"`
	Scope               string     `json:"scope,omitempty"`
	AccessMode          string     `json:"access_mode"`
	Risk                string     `json:"risk"`
	RiskLevel           string     `json:"risk_level,omitempty"`
	Authorized          bool       `json:"authorized"`
	GrantStatus         string     `json:"grant_status,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	PolicyVersion       int        `json:"policy_version,omitempty"`
	SizeBytes           int        `json:"size_bytes,omitempty"`
	LegacyCompatibility bool       `json:"legacy_compatibility,omitempty"`
}

func (s *Server) handleTaskAgentResourceSearch(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	s.syncMCPRegistryState(r.Context())
	agentID := s.taskAgentGrantEffectiveID(g)
	settings := project.Settings{}
	var projectMetadata []byte
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
			projectMetadata = p.Metadata
		}
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	category := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("category")))
	if category != "" && category != "secret" && category != "tool" && category != "context" {
		resourceAudit(g.TaskID, detail.ProjectID, "search", "unknown", "", "deny")
		respondJSONError(w, http.StatusBadRequest, "resource category is invalid")
		return
	}
	now := time.Now().UTC()
	resources := make([]taskResource, 0)
	add := func(item taskResource) {
		if category != "" && category != item.Category {
			return
		}
		if query != "" && !strings.Contains(strings.ToLower(item.Name+" "+item.Summary), query) {
			return
		}
		resources = append(resources, item)
	}
	if category == "" || category == "secret" {
		// Discover project-local credential metadata live. Values remain in the
		// encrypted project store and are never returned to a task session.
		for _, key := range project.EnvironmentKeyNames(projectMetadata) {
			id := "secret:" + key
			authorized, mode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, project.DefaultSecretAccessMode(key), now)
			risk := "sensitive_credential"
			riskLevel := "medium"
			if project.IsBroadScopeCredential(key) {
				risk = "broad_scope_credential"
				riskLevel = "high"
			}
			item := taskResource{
				ID:            id,
				Category:      "secret",
				Name:          key,
				Summary:       "Credential stored for this project",
				Scope:         "project",
				AccessMode:    mode,
				Risk:          risk,
				RiskLevel:     riskLevel,
				Authorized:    authorized,
				PolicyVersion: settings.ResourcePolicyVersion,
			}
			if grant != nil {
				item.GrantStatus = grant.Status
				item.ExpiresAt = grant.ExpiresAt
			}
			add(item)
		}
	}
	// Shared environment entries have Owner-wide legacy scope and no per-project
	// grants yet. Do not disclose even their names to task sessions until a
	// project-scoped catalog record exists.
	if category == "" || category == "tool" {
		for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(agentID, detail.ProjectID).Tools {
			id := "tool:" + tool.Name
			mode, configured := remoteToolConfiguredAccessMode(settings.ResourceAccessModes, tool)
			if !configured {
				mode = "auto"
			}
			evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
			item := taskResource{
				ID:                  id,
				Category:            "tool",
				Name:                tool.Name,
				Summary:             truncateProjectText(tool.Description, 240),
				Scope:               "project",
				AccessMode:          evalMode,
				Risk:                "external_action",
				RiskLevel:           "medium",
				Authorized:          evalOK && s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(agentID, detail.ProjectID, tool.Name) == nil,
				PolicyVersion:       settings.ResourcePolicyVersion,
				LegacyCompatibility: !configured,
			}
			if grant != nil {
				item.GrantStatus = grant.Status
				item.ExpiresAt = grant.ExpiresAt
			}
			add(item)
		}
	}
	if category == "" || category == "context" {
		for _, skill := range s.MCPRegistry().ActiveSkillsForAgent(agentID) {
			if skill == nil {
				continue
			}
			id := "context:" + skill.ID
			mode, configured := settings.ResourceAccessModes[id]
			if mode != "auto" && mode != "pull" && mode != "approval" {
				mode, configured = "auto", false
			}
			evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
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
				SizeBytes:           len(strings.TrimSpace(skill.Content)),
				LegacyCompatibility: !configured,
			}
			if grant != nil {
				item.GrantStatus = grant.Status
				item.ExpiresAt = grant.ExpiresAt
			}
			add(item)
		}
		if strings.TrimSpace(settings.Goal) != "" || strings.TrimSpace(settings.Instructions) != "" {
			id := "context:project:instructions"
			mode, configured := settings.ResourceAccessModes[id]
			if mode != "auto" && mode != "pull" && mode != "approval" {
				mode, configured = "auto", false
			}
			evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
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
			add(item)
		}
		for _, tasteItem := range []struct {
			id, name, summary, body string
		}{
			{"context:taste:brand", "Brand Taste", "Brand voice, tone, and messaging preferences", s.formatBrandTastePrompt(r.Context())},
			{"context:taste:technical", "Technical Taste", "Engineering conventions and safety preferences", s.formatTechnicalTastePrompt(r.Context())},
		} {
			if strings.TrimSpace(tasteItem.body) == "" {
				continue
			}
			mode, configured := settings.ResourceAccessModes[tasteItem.id]
			if mode != "auto" && mode != "pull" && mode != "approval" {
				mode, configured = "auto", false
			}
			evalOK, evalMode, _, grant := project.EvaluateResourceAccess(settings, tasteItem.id, g.TaskID, mode, now)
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
				SizeBytes:           len(strings.TrimSpace(tasteItem.body)),
				LegacyCompatibility: !configured,
			}
			if grant != nil {
				item.GrantStatus = grant.Status
				item.ExpiresAt = grant.ExpiresAt
			}
			add(item)
		}
	}
	if len(resources) > 50 {
		resources = resources[:50]
	}
	resourceAudit(g.TaskID, detail.ProjectID, "search", category, "", "allow")
	respondJSON(w, http.StatusOK, map[string]any{"resources": resources, "policy_version": settings.ResourcePolicyVersion})
}

func (s *Server) handleTaskAgentResourceRead(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		respondJSONError(w, http.StatusBadRequest, "resource id is required")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	s.syncMCPRegistryState(r.Context())
	settings := project.Settings{}
	if s.projectSvc != nil {
		p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID)
		if projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
		}
	}
	now := time.Now().UTC()
	if strings.HasPrefix(req.ID, "secret:") {
		// The identifier is caller supplied and may itself contain sensitive
		// material. Audit the category and decision, never the untrusted suffix.
		resourceAudit(g.TaskID, detail.ProjectID, "read", "secret", "", "deny")
		respondJSONError(w, http.StatusForbidden, "credential values are not readable by task sessions")
		return
	}
	if req.ID == "context:project:instructions" {
		evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
		if !evalOK {
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: "Project instructions", Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
			respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
			return
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: "Project instructions", Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
		content := strings.TrimSpace(strings.TrimSpace(settings.Goal) + "\n\n" + strings.TrimSpace(settings.Instructions))
		if len(content) > 6000 {
			content = truncateProjectText(content, 6000)
		}
		respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content})
		return
	}
	if req.ID == "context:taste:brand" || req.ID == "context:taste:technical" {
		evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
		name := "Brand Taste"
		content := s.formatBrandTastePrompt(r.Context())
		if req.ID == "context:taste:technical" {
			name = "Technical Taste"
			content = s.formatTechnicalTastePrompt(r.Context())
		}
		if !evalOK {
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
			respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
			return
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: name, Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
		content = strings.TrimSpace(content)
		if len(content) > 6000 {
			content = truncateProjectText(content, 6000)
		}
		respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content})
		return
	}
	if strings.HasPrefix(req.ID, "context:") {
		id := strings.TrimPrefix(req.ID, "context:")
		for _, skill := range s.MCPRegistry().ActiveSkillsForAgent(s.taskAgentGrantEffectiveID(g)) {
			if skill != nil && skill.ID == id {
				evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
				if !evalOK {
					recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: skill.Name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
					respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
					return
				}
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: skill.Name, Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				content := strings.TrimSpace(skill.Content)
				if len(content) > 6000 {
					content = truncateProjectText(content, 6000)
				}
				respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content})
				return
			}
		}
	}
	if strings.HasPrefix(req.ID, "tool:") {
		name := strings.TrimPrefix(req.ID, "tool:")
		for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID).Tools {
			if tool.Name == name {
				evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
				if !evalOK {
					recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: tool.Name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
					respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
					return
				}
				authorized := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID, name) == nil
				decision := "deny"
				if authorized {
					decision = "allow"
				}
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: name, Operation: "read", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				if !authorized {
					respondJSONError(w, http.StatusForbidden, "resource access is not granted")
					return
				}
				respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "schema": tool})
				return
			}
		}
	}
	// Unknown IDs are not catalog names. Do not echo attacker-controlled input
	// into the structured audit stream (it may be a credential by mistake).
	resourceAudit(g.TaskID, detail.ProjectID, "read", "unknown", "", "deny")
	respondJSONError(w, http.StatusNotFound, "resource is unavailable")
}

func (s *Server) handleTaskAgentResourceGrants(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	settings := project.Settings{}
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
		}
	}
	grants := make([]project.ResourceGrant, 0, len(settings.ResourceGrants))
	for _, gr := range settings.ResourceGrants {
		if gr.Scope == "task" && gr.TaskID != g.TaskID {
			continue
		}
		grants = append(grants, gr)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"task_id":        g.TaskID,
		"project_id":     detail.ProjectID,
		"policy_version": settings.ResourcePolicyVersion,
		"grants":         grants,
	})
}

func (s *Server) handleTaskAgentResourceInvoke(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		Name         string         `json:"name"`
		Arguments    map[string]any `json:"arguments"`
		InvocationID string         `json:"invocation_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.InvocationID) == "" {
		respondJSONError(w, http.StatusBadRequest, "tool name and invocation_id are required")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	s.syncMCPRegistryState(r.Context())
	settings := project.Settings{}
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
		}
	}
	now := time.Now().UTC()
	resolvedMode, configured := s.remoteMCPAccessPolicy(r.Context(), detail.ProjectID, s.taskAgentGrantEffectiveID(g), req.Name)
	if !configured {
		resolvedMode = "auto"
	}
	evalOK, evalMode, reason, _ := project.EvaluateResourceAccess(settings, "tool:"+req.Name, g.TaskID, resolvedMode, now)
	if !evalOK {
		decision := "deny"
		if evalMode == "approval" {
			decision = "approval_required"
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "tool:" + req.Name, Category: "tool", ResourceName: "", Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: req.InvocationID})
		respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		return
	}
	if err := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.Name); err != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, Category: "tool", ResourceName: "", Operation: "invoke", Decision: "deny", ReasonCode: "tool_not_allowed", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: req.InvocationID})
		writeRemoteMCPContextError(w, err)
		return
	}
	// Reuse the existing invocation path so its policy recheck and checkpointing
	// stay authoritative. Do not copy arguments to the audit stream.
	body, _ := json.Marshal(map[string]any{"name": req.Name, "arguments": req.Arguments, "invocation_id": req.InvocationID})
	inner := r.Clone(r.Context())
	inner.Method = http.MethodPost
	inner.URL.Path = "/api/v1/task-agent/" + g.TaskID + "/mcp/remote-tools/call"
	inner.Header = r.Header.Clone()
	inner.Body = io.NopCloser(bytes.NewReader(body))
	inner.ContentLength = int64(len(body))
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("id", g.TaskID)
	innerContext := context.WithValue(inner.Context(), chi.RouteCtxKey, routeContext)
	innerContext = context.WithValue(innerContext, taskResourceBrokerCallKey{}, true)
	inner = inner.WithContext(innerContext)
	// Dispatch to the handler directly with the same authenticated task ID.
	recorder := httptest.NewRecorder()
	s.handleTaskAgentRemoteMCPToolCall(recorder, inner)
	decision := "allow"
	if recorder.Code >= http.StatusBadRequest {
		decision = "deny"
	}
	recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "tool:" + req.Name, Category: "tool", ResourceName: req.Name, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: req.InvocationID})
	for name, values := range recorder.Header() {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(recorder.Code)
	_, _ = w.Write(recorder.Body.Bytes())
}

func resourceAccessMode(modes map[string]string, id, fallback string) string {
	if mode := modes[id]; mode == "auto" || mode == "pull" || mode == "approval" {
		return mode
	}
	return fallback
}

func (s *Server) remoteMCPAccessPolicy(ctx context.Context, projectID, agentID, toolName string) (string, bool) {
	resourceID := "tool:" + toolName
	var resolved *mcp.ToolDefinition
	for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(agentID, projectID).Tools {
		if tool.Name == toolName || tool.RemoteName == toolName {
			resolved = &tool
			break
		}
	}
	if s.projectSvc == nil {
		return "auto", false
	}
	p, err := s.projectSvc.Get(ctx, projectID)
	if err != nil || p == nil {
		return "auto", false
	}
	modes := project.SettingsFromMetadata(p.Metadata).ResourceAccessModes
	if resolved != nil {
		return remoteToolConfiguredAccessMode(modes, *resolved)
	}
	mode := modes[resourceID]
	return mode, mode == "auto" || mode == "pull" || mode == "approval"
}

func (s *Server) remoteMCPAccessMode(ctx context.Context, projectID, agentID, toolName string) string {
	mode, configured := s.remoteMCPAccessPolicy(ctx, projectID, agentID, toolName)
	if configured {
		return mode
	}
	return "auto"
}

type taskResourceBrokerCallKey struct{}

func isTaskResourceBrokerCall(ctx context.Context) bool {
	allowed, _ := ctx.Value(taskResourceBrokerCallKey{}).(bool)
	return allowed
}

func resourceAudit(taskID, projectID, operation, category, name, decision string) {
	recordResourceAudit(ResourceAuditEvent{
		TaskID:       taskID,
		ProjectID:    projectID,
		Category:     category,
		ResourceName: name,
		Operation:    operation,
		Decision:     decision,
	})
}
