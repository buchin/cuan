package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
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
	var projectLocalPath string
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
			projectMetadata = p.Metadata
			projectLocalPath = p.LocalPath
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
	type scoredResource struct {
		item  taskResource
		score int
	}
	scored := make([]scoredResource, 0)
	add := func(item taskResource) {
		if category != "" && category != item.Category {
			return
		}
		score := 1
		if query != "" {
			haystack := strings.ToLower(item.ID + " " + item.Name + " " + item.Summary + " " + item.Category)
			tokens := strings.FieldsFunc(query, func(r rune) bool {
				return r == ' ' || r == '\t' || r == '\n' || r == '/' || r == ',' || r == ';'
			})
			matched := 0
			for _, token := range tokens {
				if token != "" && strings.Contains(haystack, token) {
					matched++
				}
			}
			if matched == 0 {
				return
			}
			score = matched
			if strings.Contains(haystack, query) {
				score += len(tokens) + 1
			}
		}
		scored = append(scored, scoredResource{item: item, score: score})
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
		if s.projectSvc != nil && detail.ProjectID != project.ProjectIDOps {
			sharedKeys, listErr := s.projectSvc.ListSharedEnvironmentKeys(r.Context())
			if listErr == nil {
				seen := make(map[string]bool, len(project.EnvironmentKeyNames(projectMetadata)))
				for _, key := range project.EnvironmentKeyNames(projectMetadata) {
					seen[key] = true
				}
				for _, key := range sharedKeys {
					if seen[key] {
						continue
					}
					id := "secret:" + key
					mode := project.DefaultSecretAccessMode(key)
					authorized, resolvedMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
					risk, riskLevel := "sensitive_credential", "medium"
					if project.IsBroadScopeCredential(key) {
						risk, riskLevel = "broad_scope_credential", "high"
					}
					_, configured := settings.ResourceAccessModes[id]
					item := taskResource{ID: id, Category: "secret", Name: key, Summary: "Shared credential stored in Cuan", Scope: "shared", AccessMode: resolvedMode, Risk: risk, RiskLevel: riskLevel, Authorized: authorized, PolicyVersion: settings.ResourcePolicyVersion, LegacyCompatibility: !configured}
					if grant != nil {
						item.GrantStatus, item.ExpiresAt = grant.Status, grant.ExpiresAt
					}
					add(item)
				}
			}
		}
	}
	// Remote tool schemas stay out of discovery metadata and are loaded only by
	// read after the current project/task policy check.
	if category == "" || category == "tool" {
		// Platform CLI fallback is always discoverable as a lightweight metadata
		// entry so runtimes without dynamic native tool schemas know they can
		// use the same brokered capabilities via `cuan`.
		cliID := "tool:cli:cuan"
		cliMode, cliConfigured := settings.ResourceAccessModes[cliID]
		if cliMode != "auto" && cliMode != "pull" && cliMode != "approval" {
			cliMode, cliConfigured = "auto", false
		}
		cliOK, cliResolved, _, cliGrant := project.EvaluateResourceAccess(settings, cliID, g.TaskID, cliMode, now)
		cliItem := taskResource{
			ID:                  cliID,
			Category:            "tool",
			Name:                "cuan CLI",
			Summary:             "Scoped platform CLI fallback for task/resource operations",
			Scope:               "global",
			AccessMode:          cliResolved,
			Risk:                "local_cli",
			RiskLevel:           "low",
			Authorized:          cliOK,
			PolicyVersion:       settings.ResourcePolicyVersion,
			LegacyCompatibility: !cliConfigured,
		}
		if cliGrant != nil {
			cliItem.GrantStatus, cliItem.ExpiresAt = cliGrant.Status, cliGrant.ExpiresAt
		}
		add(cliItem)
		sshID := "tool:" + builtinSSHExecToolName
		sshOK, sshResolved, _, sshGrant := project.EvaluateResourceAccess(settings, sshID, g.TaskID, "pull", now)
		sshItem := taskResource{
			ID:            sshID,
			Category:      "tool",
			Name:          builtinSSHExecToolName,
			Summary:       "Server-side remote SSH command execution on VPS using leased SSH key or password credentials",
			Scope:         "project",
			AccessMode:    sshResolved,
			Risk:          "remote_ssh",
			RiskLevel:     "high",
			Authorized:    sshOK,
			PolicyVersion: settings.ResourcePolicyVersion,
		}
		if sshGrant != nil {
			sshItem.GrantStatus, sshItem.ExpiresAt = sshGrant.Status, sshGrant.ExpiresAt
		}
		add(sshItem)
		importID := "tool:" + builtinImportEnvSecretToolName
		importOK, importResolved, _, importGrant := project.EvaluateResourceAccess(settings, importID, g.TaskID, "pull", now)
		importItem := taskResource{
			ID:            importID,
			Category:      "tool",
			Name:          builtinImportEnvSecretToolName,
			Summary:       "Import one KEY=value from a remote .env over SSH straight into global encrypted Secrets (/settings/secrets) without exposing the value",
			Scope:         "global",
			AccessMode:    importResolved,
			Risk:          "remote_ssh",
			RiskLevel:     "high",
			Authorized:    importOK,
			PolicyVersion: settings.ResourcePolicyVersion,
		}
		if importGrant != nil {
			importItem.GrantStatus, importItem.ExpiresAt = importGrant.Status, importGrant.ExpiresAt
		}
		add(importItem)
		httpID := "tool:" + builtinHTTPRequestToolName
		httpOK, httpResolved, _, httpGrant := project.EvaluateResourceAccess(settings, httpID, g.TaskID, "pull", now)
		httpItem := taskResource{
			ID:            httpID,
			Category:      "tool",
			Name:          builtinHTTPRequestToolName,
			Summary:       "Server-side HTTPS/HTTP API request (e.g. Cloudflare DNS, REST APIs) with leased secret bearer token or headers",
			Scope:         "project",
			AccessMode:    httpResolved,
			Risk:          "external_api",
			RiskLevel:     "high",
			Authorized:    httpOK,
			PolicyVersion: settings.ResourcePolicyVersion,
		}
		if httpGrant != nil {
			httpItem.GrantStatus, httpItem.ExpiresAt = httpGrant.Status, httpGrant.ExpiresAt
		}
		add(httpItem)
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
		for _, doc := range listProjectDocResources(projectLocalPath, settings, g.TaskID, now) {
			add(doc)
		}
	}
	if category == "" || category == "context" {
		// Contact memory is discoverable only through the contact attached to this
		// task's source room; unrelated CRM notes never enter a task catalog.
		if detail.SourceRoomID != "" {
			if contact, contactErr := s.crmContactForSession(r.Context(), detail.SourceRoomID); contactErr == nil && contact.ID != "" {
				if memories, memoryErr := s.memoryList(r.Context(), contact.ID, "", 0); memoryErr == nil {
					for _, memory := range memories {
						id := "context:contact-memory:" + memory.ID
						mode, configured := settings.ResourceAccessModes[id]
						if mode != "auto" && mode != "pull" && mode != "approval" {
							mode, configured = "pull", false
						}
						allowed, resolvedMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
						item := taskResource{ID: id, Category: "context", Name: "Contact note", Summary: "Saved note for " + contact.Name, Scope: "task", AccessMode: resolvedMode, Risk: "read_only", RiskLevel: "low", Authorized: allowed, SizeBytes: len(memory.Body), PolicyVersion: settings.ResourcePolicyVersion, LegacyCompatibility: !configured}
						if grant != nil {
							item.GrantStatus, item.ExpiresAt = grant.Status, grant.ExpiresAt
						}
						add(item)
					}
				}
			}
		}
		for _, attachment := range s.taskAgentSourceAttachments(r.Context(), detail) {
			id := "context:attachment:" + attachment.ID
			mode, configured := settings.ResourceAccessModes[id]
			if mode != "auto" && mode != "pull" && mode != "approval" {
				mode, configured = "pull", false
			}
			allowed, resolvedMode, _, grant := project.EvaluateResourceAccess(settings, id, g.TaskID, mode, now)
			item := taskResource{ID: id, Category: "context", Name: attachment.Name, Summary: "Task source attachment · " + attachment.Type, Scope: "task", AccessMode: resolvedMode, Risk: "read_only", RiskLevel: "low", Authorized: allowed, SizeBytes: int(attachment.Size), PolicyVersion: settings.ResourcePolicyVersion, LegacyCompatibility: !configured}
			if grant != nil {
				item.GrantStatus, item.ExpiresAt = grant.Status, grant.ExpiresAt
			}
			add(item)
		}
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
		for _, doc := range listProjectDocResources(projectLocalPath, settings, g.TaskID, now) {
			add(doc)
		}
	}
	if query != "" {
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
	}
	resources := make([]taskResource, 0, len(scored))
	for _, entry := range scored {
		resources = append(resources, entry.item)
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
	var projectLocalPath string
	if s.projectSvc != nil {
		p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID)
		if projectErr == nil && p != nil {
			settings = project.SettingsFromMetadata(p.Metadata)
			projectLocalPath = p.LocalPath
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
		if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: "Project instructions", Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
			return
		}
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
		if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: name, Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
			return
		}
		content = strings.TrimSpace(content)
		if len(content) > 6000 {
			content = truncateProjectText(content, 6000)
		}
		respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content})
		return
	}
	if strings.HasPrefix(req.ID, "context:contact-memory:") && detail.SourceRoomID != "" {
		memoryID := strings.TrimPrefix(req.ID, "context:contact-memory:")
		contact, contactErr := s.crmContactForSession(r.Context(), detail.SourceRoomID)
		if contactErr == nil && contact.ID != "" {
			if memories, memoryErr := s.memoryList(r.Context(), contact.ID, "", 0); memoryErr == nil {
				for _, memory := range memories {
					if memory.ID != memoryID {
						continue
					}
					allowed, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
					if !allowed {
						recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: "Contact note", Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
						respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
						return
					}
					content := strings.TrimSpace(memory.Body)
					if len(content) > 6000 {
						content = truncateProjectText(content, 6000)
					}
					if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: "Contact note", Operation: "read", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
						respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
						return
					}
					respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content, "untrusted": true})
					return
				}
			}
		}
	}
	if strings.HasPrefix(req.ID, "context:attachment:") {
		attachmentID := strings.TrimPrefix(req.ID, "context:attachment:")
		attachment, path, authorized := s.taskAgentAuthorizedAttachment(r.Context(), detail, attachmentID)
		if authorized {
			allowed, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
			if !allowed {
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: attachment.Name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
				return
			}
			content := ""
			if strings.HasPrefix(attachment.Type, "text/") || strings.Contains(attachment.Type, "json") || strings.Contains(attachment.Type, "xml") {
				if data, readErr := os.ReadFile(path); readErr == nil {
					content = string(data)
					if len(content) > 6000 {
						content = truncateProjectText(content, 6000)
					}
				}
			}
			if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: attachment.Name, Operation: "read", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
				respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "name": attachment.Name, "type": attachment.Type, "content": content, "download_url": "/api/v1/task-agent/" + g.TaskID + "/attachments/" + attachmentID, "untrusted": true})
			return
		}
	}
	if strings.HasPrefix(req.ID, "context:doc:") {
		rel := strings.TrimPrefix(req.ID, "context:doc:")
		allowed, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
		if !allowed {
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: filepath.Base(rel), Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
			respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
			return
		}
		content, ok := readProjectDocResource(projectLocalPath, rel)
		if !ok {
			resourceAudit(g.TaskID, detail.ProjectID, "read", "context", "", "deny")
			respondJSONError(w, http.StatusNotFound, "document resource is unavailable")
			return
		}
		if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: filepath.Base(rel), Operation: "read", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "content": content, "untrusted": true})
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
				if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "context", ResourceName: skill.Name, Operation: "read", Decision: "allow", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
					respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
					return
				}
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
		if name == builtinSSHExecToolName {
			evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
			if !evalOK {
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "schema": builtinSSHExecToolSchema()})
			return
		}
		if name == builtinImportEnvSecretToolName {
			evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
			if !evalOK {
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "schema": builtinImportEnvSecretToolSchema()})
			return
		}
		if name == builtinHTTPRequestToolName {
			evalOK, _, reason, _ := project.EvaluateResourceAccess(settings, req.ID, g.TaskID, "pull", now)
			if !evalOK {
				recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: name, Operation: "read", Decision: "approval_required", ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion})
				respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"id": req.ID, "schema": builtinHTTPRequestToolSchema()})
			return
		}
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
				if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: req.ID, Category: "tool", ResourceName: name, Operation: "read", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion}); err != nil {
					respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable")
					return
				}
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
	if req.Name == builtinSSHExecToolName {
		s.handleTaskAgentBuiltinSSHExec(w, r, g, detail, settings, req.InvocationID, req.Arguments)
		return
	}
	if req.Name == builtinImportEnvSecretToolName {
		s.handleTaskAgentBuiltinImportEnvSecret(w, r, g, detail, settings, req.InvocationID, req.Arguments)
		return
	}
	if req.Name == builtinHTTPRequestToolName {
		s.handleTaskAgentBuiltinHTTPRequest(w, r, g, detail, settings, req.InvocationID, req.Arguments)
		return
	}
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
	secrets := &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
	arguments, resolveErr := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, req.Arguments, secrets)
	if resolveErr != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, Category: "secret", Operation: "lease", Decision: "deny", ReasonCode: "grant_or_credential_unavailable", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: req.InvocationID})
		respondJSONError(w, http.StatusForbidden, "credential access is not granted or the credential is unavailable")
		return
	}
	// Re-read policy immediately before external execution. This keeps revoke
	// effective on the next broker request even when the connector lookup above
	// took time; the secret itself remains server-side throughout.
	if len(secrets.byKey) > 0 {
		latest, latestErr := s.projectSvc.Get(r.Context(), detail.ProjectID)
		if latestErr != nil || latest == nil {
			respondJSONError(w, http.StatusForbidden, "credential access is not granted or the credential is unavailable")
			return
		}
		latestSettings := project.SettingsFromMetadata(latest.Metadata)
		secrets = &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
		arguments, resolveErr = s.resolveResourceSecretReferences(r.Context(), latestSettings, detail.ProjectID, g.TaskID, req.Arguments, secrets)
		if resolveErr != nil {
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, Category: "secret", Operation: "lease", Decision: "deny", ReasonCode: "grant_or_credential_unavailable", PolicyVersion: latestSettings.ResourcePolicyVersion, InvocationID: req.InvocationID})
			respondJSONError(w, http.StatusForbidden, "credential access is not granted or the credential is unavailable")
			return
		}
		settings = latestSettings
	}
	if len(secrets.byKey) > 0 {
		for key := range secrets.byKey {
			if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "secret:" + key, Category: "secret", ResourceName: key, Operation: "lease", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: req.InvocationID}); err != nil {
				respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable; refusing secret lease")
				return
			}
		}
	}
	// Reuse the existing invocation path so its policy recheck and checkpointing
	// stay authoritative. Do not copy arguments to the audit stream.
	body, _ := json.Marshal(map[string]any{"name": req.Name, "arguments": arguments, "invocation_id": req.InvocationID})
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
	innerContext = context.WithValue(innerContext, taskResourceSecretLeasesKey{}, secrets.byMarker)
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
			w.Header().Add(name, redactResourceSecretValues(value, secrets.byKey))
		}
	}
	w.WriteHeader(recorder.Code)
	response := redactResourceSecretValues(recorder.Body.String(), secrets.byKey)
	_, _ = io.WriteString(w, response)
}

func redactResourceSecretValues(value string, secrets map[string]string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[REDACTED]")
		}
	}
	return value
}

func (s *Server) resolveResourceSecretReferences(ctx context.Context, settings project.Settings, projectID, taskID string, value any, leases *taskResourceSecretLeases) (any, error) {
	switch item := value.(type) {
	case map[string]any:
		if len(item) == 1 {
			if reference, ok := item["$cuan_secret"].(string); ok && strings.HasPrefix(reference, "secret:") {
				key := strings.TrimPrefix(reference, "secret:")
				if !project.ValidEnvironmentKey(key) || s.projectSvc == nil {
					return nil, errors.New("credential unavailable")
				}
				allowed, _, _, _ := project.EvaluateResourceAccess(settings, reference, taskID, project.DefaultSecretAccessMode(key), time.Now().UTC())
				if !allowed {
					return nil, errors.New("credential not granted")
				}
				secret, err := s.projectSvc.ResolveResourceSecret(ctx, projectID, key)
				if err != nil {
					return nil, err
				}
				marker := "__cuan_resource_secret_" + newAuditEventID() + "__"
				leases.byKey[key] = secret
				leases.byMarker[marker] = secret
				return marker, nil
			}
		}
		out := make(map[string]any, len(item))
		for key, child := range item {
			resolved, err := s.resolveResourceSecretReferences(ctx, settings, projectID, taskID, child, leases)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(item))
		for index, child := range item {
			resolved, err := s.resolveResourceSecretReferences(ctx, settings, projectID, taskID, child, leases)
			if err != nil {
				return nil, err
			}
			out[index] = resolved
		}
		return out, nil
	default:
		return value, nil
	}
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

type taskResourceBrokerCallKey struct{}
type taskResourceSecretLeasesKey struct{}

type taskResourceSecretLeases struct {
	byKey    map[string]string
	byMarker map[string]string
}

func applyTaskResourceSecretLeases(ctx context.Context, value map[string]any) map[string]any {
	leases, _ := ctx.Value(taskResourceSecretLeasesKey{}).(map[string]string)
	if len(leases) == 0 {
		return value
	}
	var visit func(any) any
	visit = func(item any) any {
		switch v := item.(type) {
		case string:
			if secret, ok := leases[v]; ok {
				return mcp.ResourceSecretValue(secret)
			}
			return v
		case map[string]any:
			out := make(map[string]any, len(v))
			for key, child := range v {
				out[key] = visit(child)
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, child := range v {
				out[i] = visit(child)
			}
			return out
		default:
			return item
		}
	}
	resolved, _ := visit(value).(map[string]any)
	return resolved
}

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

func safeProjectDocsRoot(localPath string) (string, bool) {
	base := strings.TrimSpace(localPath)
	if base == "" {
		return "", false
	}
	docsDir := filepath.Join(base, "docs")
	info, err := os.Lstat(docsDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}
	absDocs, err := filepath.Abs(docsDir)
	if err != nil {
		return "", false
	}
	return absDocs, true
}

func listProjectDocResources(localPath string, settings project.Settings, taskID string, now time.Time) []taskResource {
	docsRoot, ok := safeProjectDocsRoot(localPath)
	if !ok {
		return nil
	}
	const maxDocs = 30
	out := make([]taskResource, 0, maxDocs)
	_ = filepath.WalkDir(docsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || len(out) >= maxDocs {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".md" && ext != ".txt" {
			return nil
		}
		rel, relErr := filepath.Rel(docsRoot, path)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		rel = filepath.ToSlash(rel)
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		id := "context:doc:" + rel
		mode, configured := settings.ResourceAccessModes[id]
		if mode != "auto" && mode != "pull" && mode != "approval" {
			mode, configured = "pull", false
		}
		allowed, resolvedMode, _, grant := project.EvaluateResourceAccess(settings, id, taskID, mode, now)
		item := taskResource{
			ID:                  id,
			Category:            "context",
			Name:                rel,
			Summary:             "Project documentation file (read on demand)",
			Scope:               "project",
			AccessMode:          resolvedMode,
			Risk:                "read_only",
			RiskLevel:           "low",
			Authorized:          allowed,
			SizeBytes:           int(info.Size()),
			PolicyVersion:       settings.ResourcePolicyVersion,
			LegacyCompatibility: !configured,
		}
		if grant != nil {
			item.GrantStatus, item.ExpiresAt = grant.Status, grant.ExpiresAt
		}
		out = append(out, item)
		return nil
	})
	return out
}

func readProjectDocResource(localPath, rel string) (string, bool) {
	rel = strings.TrimSpace(filepath.ToSlash(rel))
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
		return "", false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if ext != ".md" && ext != ".txt" {
		return "", false
	}
	docsRoot, ok := safeProjectDocsRoot(localPath)
	if !ok {
		return "", false
	}
	full := filepath.Join(docsRoot, filepath.FromSlash(rel))
	absFull, err := filepath.Abs(full)
	if err != nil || !strings.HasPrefix(absFull, docsRoot+string(filepath.Separator)) {
		return "", false
	}
	current := docsRoot
	parts := strings.Split(filepath.FromSlash(rel), string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", false
		}
		if i == len(parts)-1 && info.IsDir() {
			return "", false
		}
	}
	data, err := os.ReadFile(absFull)
	if err != nil {
		return "", false
	}
	content := strings.TrimSpace(string(data))
	if len(content) > 6000 {
		content = truncateProjectText(content, 6000)
	}
	return content, true
}
