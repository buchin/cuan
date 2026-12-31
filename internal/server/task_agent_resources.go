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

	"github.com/go-chi/chi/v5"
)

// taskResource is deliberately a small metadata-only index. Provider schemas
// and context bodies are returned only by read, after the task grant is checked.
type taskResource struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Name       string `json:"name"`
	Summary    string `json:"summary,omitempty"`
	AccessMode string `json:"access_mode"`
	Risk       string `json:"risk"`
	Authorized bool   `json:"authorized"`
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
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	category := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("category")))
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
	// Shared environment entries have Owner-wide legacy scope and no per-project
	// grants yet. Do not disclose even their names to task sessions until a
	// project-scoped catalog record exists.
	if category == "" || category == "tool" {
		for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(agentID, detail.ProjectID).Tools {
			add(taskResource{ID: "tool:" + tool.Name, Category: "tool", Name: tool.Name, Summary: truncateProjectText(tool.Description, 240), AccessMode: "pull", Risk: "external_action", Authorized: s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(agentID, detail.ProjectID, tool.Name) == nil})
		}
	}
	if category == "" || category == "context" {
		for _, skill := range s.MCPRegistry().ActiveSkillsForAgent(agentID) {
			if skill == nil {
				continue
			}
			add(taskResource{ID: "context:" + skill.ID, Category: "context", Name: skill.Name, Summary: skill.Description, AccessMode: "pull", Risk: "read_only", Authorized: true})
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
	inner = inner.WithContext(context.WithValue(inner.Context(), chi.RouteCtxKey, routeContext))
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

func resourceAudit(taskID, projectID, operation, category, name, decision string) {
	entry := map[string]any{"event": "resource_broker", "task_id": taskID, "project_id": projectID, "operation": operation, "category": category, "resource_name": name, "requested_at": time.Now().UTC(), "decision": decision}
	encoded, err := json.Marshal(entry)
	if err == nil {
		log.Printf("%s", encoded)
	}
}
