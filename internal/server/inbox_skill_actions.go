package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

type inboxSkillAction struct {
	Action      string            `json:"action"` // "toggle", "install", "uninstall", "connect_mcp", "edit_mcp", "remove_mcp", "disconnect_mcp", "reconnect_mcp"
	ID          string            `json:"id,omitempty"`
	AppID       string            `json:"app_id,omitempty"`
	AgentID     string            `json:"agent_id,omitempty"`
	SkillID     string            `json:"skill_id,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	URL         string            `json:"url,omitempty"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Category    string            `json:"category,omitempty"`
	Content     string            `json:"content,omitempty"`
	APIKey      string            `json:"api_key,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ClearAPIKey bool              `json:"clear_api_key,omitempty"`
	Transport   string            `json:"transport,omitempty"`
	BoundAgents []string          `json:"bound_agents,omitempty"`
}

func (a *inboxSkillAction) mcpTarget() string {
	for _, v := range []string{a.AppID, a.ID, a.Name, a.URL} {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func (a *inboxSkillAction) mcpExplicitID() string {
	if t := strings.TrimSpace(a.AppID); t != "" {
		return t
	}
	return strings.TrimSpace(a.ID)
}

func parseInboxSkill(content string) (string, *inboxSkillAction, error) {
	const marker = "```cuan-skill\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid skill action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxSkillAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	a.Action = strings.ToLower(strings.TrimSpace(a.Action))
	if a.Action == "" {
		a.Action = "toggle"
	}

	switch a.Action {
	case "install":
		if strings.TrimSpace(a.URL) == "" && strings.TrimSpace(a.Content) == "" && strings.TrimSpace(a.Name) == "" {
			return "", nil, errors.New("Skill URL, name, or content is required for installation.")
		}
	case "uninstall":
		if strings.TrimSpace(a.SkillID) == "" {
			return "", nil, errors.New("Skill ID is required for uninstall.")
		}
	case "connect_mcp":
		if strings.TrimSpace(a.URL) == "" && a.mcpExplicitID() == "" {
			return "", nil, errors.New("MCP Server URL is required.")
		}
	case "edit_mcp", "update_mcp":
		a.Action = "edit_mcp"
		if a.mcpTarget() == "" {
			return "", nil, errors.New("MCP connector id, name, or url is required.")
		}
	case "remove_mcp", "delete_mcp", "unregister_mcp":
		a.Action = "remove_mcp"
		if a.mcpTarget() == "" {
			return "", nil, errors.New("MCP connector id or name is required.")
		}
	case "disconnect_mcp":
		if a.mcpTarget() == "" {
			return "", nil, errors.New("MCP connector id or name is required.")
		}
	case "reconnect_mcp":
		if a.mcpTarget() == "" {
			return "", nil, errors.New("MCP connector id or name is required.")
		}
	case "toggle":
		if strings.TrimSpace(a.AgentID) == "" {
			return "", nil, errors.New("Agent ID is required.")
		}
		if strings.TrimSpace(a.SkillID) == "" {
			return "", nil, errors.New("Skill ID is required.")
		}
	default:
		return "", nil, errors.New("Unsupported skill action.")
	}

	return strings.TrimSpace(normalized[:start]), &a, nil
}

func (s *Server) applyInboxSkill(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxSkill(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.mcpRegistry == nil {
		return cleanText + "\n\n⚠️ MCP registry is unavailable: skill manager is not configured."
	}

	switch action.Action {
	case "install":
		var skill *mcp.Skill
		var installErr error
		if strings.TrimSpace(action.URL) != "" {
			skill, installErr = s.mcpRegistry.InstallSkill(ctx, strings.TrimSpace(action.URL), action.BoundAgents)
		} else {
			skill, installErr = s.mcpRegistry.InstallSkillFromContent(
				ctx,
				strings.TrimSpace(action.SkillID),
				strings.TrimSpace(action.Name),
				strings.TrimSpace(action.Description),
				strings.TrimSpace(action.Category),
				strings.TrimSpace(action.Content),
				action.BoundAgents,
			)
		}
		if installErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal memasang skill: %v", installErr)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Skill Baru Berhasil Dipasang:** **%s** (`%s`). Tersedia untuk seluruh agen.", skill.Name, skill.ID)

	case "uninstall":
		if err := s.mcpRegistry.UninstallSkill(ctx, action.SkillID); err != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal menghapus skill %s: %v", action.SkillID, err)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Skill Berhasil Dihapus:** `%s`.", action.SkillID)

	case "connect_mcp":
		targetID := action.mcpExplicitID()
		if targetID == "" && strings.TrimSpace(action.URL) != "" {
			if _, existingApp, findErr := s.findRemoteMCPConnector(ctx, strings.TrimSpace(action.URL)); findErr == nil && existingApp != nil {
				targetID = existingApp.ID
			}
		}
		name := strings.TrimSpace(action.Name)
		if name == "" && targetID == "" {
			name = "Custom MCP Service"
		}
		cfg := mcp.ServerConfig{
			ID:          targetID,
			Name:        name,
			BaseURL:     strings.TrimSpace(action.URL),
			Transport:   mcp.TransportType(strings.TrimSpace(action.Transport)),
			APIKey:      strings.TrimSpace(action.APIKey),
			Headers:     action.Headers,
			Description: strings.TrimSpace(action.Description),
			Enabled:     true,
		}
		app, tools, _, connectErr := s.upsertAndPersistRemoteMCP(ctx, cfg, action.ClearAPIKey)
		if connectErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal menghubungkan MCP server %s: %v", action.URL, connectErr)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Konektor MCP Terhubung:** **%s** (`%s`) dengan %d tools aktif siap digunakan.", app.Name, app.ID, len(tools))

	case "edit_mcp", "reconnect_mcp":
		targetID := action.mcpExplicitID()
		if targetID == "" {
			_, existingApp, findErr := s.findRemoteMCPConnector(ctx, action.mcpTarget())
			if findErr != nil {
				return cleanText + fmt.Sprintf("\n\n⚠️ Konektor MCP tidak ditemukan: %v", findErr)
			}
			targetID = existingApp.ID
		}
		cfg := mcp.ServerConfig{
			ID:          targetID,
			Name:        strings.TrimSpace(action.Name),
			BaseURL:     strings.TrimSpace(action.URL),
			Transport:   mcp.TransportType(strings.TrimSpace(action.Transport)),
			APIKey:      strings.TrimSpace(action.APIKey),
			Headers:     action.Headers,
			Description: strings.TrimSpace(action.Description),
			Enabled:     true,
		}
		app, tools, _, editErr := s.upsertAndPersistRemoteMCP(ctx, cfg, action.ClearAPIKey)
		if editErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal memperbarui konektor MCP `%s`: %v", targetID, editErr)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Konektor MCP Diperbarui:** **%s** (`%s`) aktif dengan %d tools.", app.Name, app.ID, len(tools))

	case "disconnect_mcp":
		targetID := action.mcpExplicitID()
		if targetID == "" {
			_, existingApp, findErr := s.findRemoteMCPConnector(ctx, action.mcpTarget())
			if findErr != nil {
				return cleanText + fmt.Sprintf("\n\n⚠️ Konektor MCP tidak ditemukan: %v", findErr)
			}
			targetID = existingApp.ID
		} else {
			s.syncMCPRegistryState(ctx)
		}
		app, disErr := s.disconnectAndPersistRemoteMCP(ctx, targetID)
		if disErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal memutuskan konektor MCP `%s`: %v", targetID, disErr)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Konektor MCP Diputuskan:** **%s** (`%s`).", app.Name, app.ID)

	case "remove_mcp":
		targetID := action.mcpExplicitID()
		if targetID == "" {
			dbConn, existingApp, findErr := s.findRemoteMCPConnector(ctx, action.mcpTarget())
			if findErr != nil {
				return cleanText + fmt.Sprintf("\n\n⚠️ Konektor MCP tidak ditemukan: %v", findErr)
			}
			if existingApp != nil {
				targetID = existingApp.ID
			} else if dbConn != nil {
				targetID = dbConn.ID
			}
		}
		if _, remErr := s.removeAndDeleteRemoteMCP(ctx, targetID); remErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Gagal menghapus konektor MCP `%s`: %v", targetID, remErr)
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Konektor MCP Dihapus:** `%s`.", targetID)

	case "toggle":
		s.syncMCPRegistryState(ctx)
		enabled := true
		if action.Enabled != nil {
			enabled = *action.Enabled
		}
		if err := s.mcpRegistry.ToggleAgentSkill(action.AgentID, action.SkillID, enabled); err != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Failed to update skill %s: %v", action.SkillID, err)
		}
		if s.agentSkillPermRepo != nil {
			_ = s.agentSkillPermRepo.SetAgentSkillPermission(ctx, mcp.NormalizeSkillAgentID(action.AgentID), action.SkillID, enabled)
		}
		status := "diaktifkan"
		if !enabled {
			status = "dinonaktifkan"
		}
		return cleanText + fmt.Sprintf("\n\n✓ **Skill Diperbarui:** Skill `%s` telah **%s** untuk agent `%s`.", action.SkillID, status, action.AgentID)

	default:
		return cleanText
	}
}
