package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/go-chi/chi/v5"
)

func (s *Server) projectResourceCatalog(ctx context.Context, projectID string, metadata []byte) []taskResource {
	settings := project.SettingsFromMetadata(metadata)
	resources := make([]taskResource, 0)
	for _, key := range project.EnvironmentKeyNames(metadata) {
		id := "secret:" + key
		resources = append(resources, taskResource{ID: id, Category: "secret", Name: key, Summary: "Credential stored for this project", AccessMode: resourceAccessMode(settings.ResourceAccessModes, id, "approval"), Risk: "sensitive_credential", Authorized: false})
	}
	s.syncMCPRegistryState(ctx)
	for _, tool := range s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject("agent_cuan", projectID).Tools {
		id := "tool:" + tool.Name
		mode := remoteToolAccessMode(settings.ResourceAccessModes, tool)
		_, configured := remoteToolConfiguredAccessMode(settings.ResourceAccessModes, tool)
		resources = append(resources, taskResource{ID: id, Category: "tool", Name: tool.Name, Summary: truncateProjectText(tool.Description, 240), AccessMode: mode, Risk: "external_action", Authorized: mode != "approval" && s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject("agent_cuan", projectID, tool.Name) == nil, LegacyCompatibility: !configured})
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
		resources = append(resources, taskResource{ID: id, Category: "context", Name: skill.Name, Summary: skill.Description, AccessMode: mode, Risk: "read_only", Authorized: mode != "approval", LegacyCompatibility: !configured})
	}
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Category == resources[j].Category {
			return strings.ToLower(resources[i].Name) < strings.ToLower(resources[j].Name)
		}
		return resources[i].Category < resources[j].Category
	})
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
	respondJSON(w, http.StatusOK, map[string]any{"resources": s.projectResourceCatalog(r.Context(), p.ID, p.Metadata)})
}

func (s *Server) handleProjectResourceAccessMode(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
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
	resourceAudit("", projectID, "policy_update", strings.SplitN(request.ID, ":", 2)[0], strings.SplitN(request.ID, ":", 2)[1], "allow")
	respondJSON(w, http.StatusOK, map[string]any{"project": updated, "id": request.ID, "mode": request.Mode})
}
