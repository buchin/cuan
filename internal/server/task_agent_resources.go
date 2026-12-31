package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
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
	ID                  string `json:"id"`
	Category            string `json:"category"`
	Name                string `json:"name"`
	Summary             string `json:"summary,omitempty"`
	AccessMode          string `json:"access_mode"`
	Risk                string `json:"risk"`
	Authorized          bool   `json:"authorized"`
	LegacyCompatibility bool   `json:"legacy_compatibility,omitempty"`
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
			mode := resourceAccessMode(settings.ResourceAccessModes, "secret:"+key, "approval")
			add(taskResource{ID: "secret:" + key, Category: "secret", Name: key, Summary: "Credential stored for this project", AccessMode: mode, Risk: "sensitive_credential", Authorized: false})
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
			add(taskResource{ID: id, Category: "tool", Name: tool.Name, Summary: truncateProjectText(tool.Description, 240), AccessMode: mode, Risk: "external_action", Authorized: mode != "approval" && s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(agentID, detail.ProjectID, tool.Name) == nil, LegacyCompatibility: !configured})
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
			add(taskResource{ID: id, Category: "context", Name: skill.Name, Summary: skill.Description, AccessMode: mode, Risk: "read_only", Authorized: mode != "approval", LegacyCompatibility: !configured})
		}
	}
	if len(resources) > 50 {
		resources = resources[:50]
	}
	resourceAudit(g.TaskID, detail.ProjectID, "search", category, "", "allow")
	respondJSON(w, http.StatusOK, map[string]any{"resources": resources})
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
	if strings.HasPrefix(req.ID, "secret:") {
		// The identifier is caller supplied and may itself contain sensitive
		// material. Audit the category and decision, never the untrusted suffix.
		resourceAudit(g.TaskID, detail.ProjectID, "read", "secret", "", "deny")
		respondJSONError(w, http.StatusForbidden, "credential values are not readable by task sessions")
		return
	}
	if strings.HasPrefix(req.ID, "context:") {
		id := strings.TrimPrefix(req.ID, "context:")
		for _, skill := range s.MCPRegistry().ActiveSkillsForAgent(s.taskAgentGrantEffectiveID(g)) {
			if skill != nil && skill.ID == id {
				if resourceAccessMode(settings.ResourceAccessModes, req.ID, "pull") == "approval" {
					resourceAudit(g.TaskID, detail.ProjectID, "read", "context", skill.Name, "approval_required")
					respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
					return
				}
				resourceAudit(g.TaskID, detail.ProjectID, "read", "context", skill.Name, "allow")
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
				if resourceAccessMode(settings.ResourceAccessModes, req.ID, "pull") == "approval" {
					resourceAudit(g.TaskID, detail.ProjectID, "read", "tool", tool.Name, "approval_required")
					respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
					return
				}
				authorized := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID, name) == nil
				resourceAudit(g.TaskID, detail.ProjectID, "read", "tool", name, map[bool]string{true: "allow", false: "deny"}[authorized])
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
	if s.remoteMCPAccessMode(r.Context(), detail.ProjectID, s.taskAgentGrantEffectiveID(g), req.Name) == "approval" {
		resourceAudit(g.TaskID, detail.ProjectID, "invoke", "tool", "", "approval_required")
		respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		return
	}
	if err := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.Name); err != nil {
		resourceAudit(g.TaskID, detail.ProjectID, "invoke", "tool", "", "deny")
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
	resourceAudit(g.TaskID, detail.ProjectID, "invoke", "tool", req.Name, decision)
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
	entry := map[string]any{"event": "resource_broker", "task_id": taskID, "project_id": projectID, "operation": operation, "category": category, "resource_name": name, "requested_at": time.Now().UTC(), "decision": decision}
	encoded, err := json.Marshal(entry)
	if err == nil {
		log.Printf("%s", encoded)
	}
}
