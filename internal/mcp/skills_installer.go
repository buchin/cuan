package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const skillIntegrationMetadataFile = "cuan-integration.json"

type skillIntegrationMetadata struct {
	AppID string   `json:"app_id"`
	Tools []string `json:"tools,omitempty"`
}

func skillIntegrationMetadataPath(skillsDir, skillID string) (string, error) {
	skillID = strings.TrimSpace(skillID)
	if skillID == "" || skillID == "." || skillID == ".." || filepath.Base(skillID) != skillID {
		return "", errors.New("invalid skill id for integration metadata")
	}
	return filepath.Join(skillsDir, skillID, skillIntegrationMetadataFile), nil
}

func writeSkillIntegrationMetadata(skillsDir, skillID string, metadata skillIntegrationMetadata) error {
	if strings.TrimSpace(skillsDir) == "" {
		return nil
	}
	path, err := skillIntegrationMetadataPath(skillsDir, skillID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cuan-integration-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func readSkillIntegrationMetadata(skillsDir, skillID string) (skillIntegrationMetadata, error) {
	path, err := skillIntegrationMetadataPath(skillsDir, skillID)
	if err != nil {
		return skillIntegrationMetadata{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return skillIntegrationMetadata{}, err
	}
	var metadata skillIntegrationMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return skillIntegrationMetadata{}, err
	}
	return metadata, nil
}

var slugPattern = regexp.MustCompile(`[^a-zA-Z0-9_\-]+`)

func toSlug(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = slugPattern.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" {
		s = fmt.Sprintf("skill_%d", time.Now().UnixNano()%1000000)
	}
	return s
}

// SetSkillsDir sets the directory path for loading and storing modular skills on disk.
func (r *Registry) SetSkillsDir(dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skillsDir = dir
}

// SkillsDir returns the configured disk directory for modular skills.
func (r *Registry) SkillsDir() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.skillsDir
}

// LoadDiskSkills reads all skills stored in skillsDir (e.g. .agents/skills) and registers them.
func (r *Registry) LoadDiskSkills() error {
	r.mu.RLock()
	dir := r.skillsDir
	r.mu.RUnlock()

	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		if err != nil {
			continue
		}

		meta, content := parseSkillMarkdown(string(data))
		name, _ := meta["name"].(string)
		if name == "" {
			name = entry.Name()
		}
		desc, _ := meta["description"].(string)
		if desc == "" {
			desc = fmt.Sprintf("Skill modular: %s", name)
		}
		cat, _ := meta["category"].(string)
		if cat == "" {
			cat = "custom"
		}
		icon, _ := meta["icon"].(string)
		if icon == "" {
			icon = "sparkles"
		}
		tools, _ := meta["tools"].([]string)
		integration, integrationErr := readSkillIntegrationMetadata(dir, entry.Name())
		if integrationErr != nil && !os.IsNotExist(integrationErr) {
			return fmt.Errorf("load integration metadata for skill %s: %w", entry.Name(), integrationErr)
		}
		if len(integration.Tools) == 0 {
			integration.Tools = tools
		}

		skillID := entry.Name()
		now := time.Now()

		r.mu.Lock()
		bound := r.seedCustomSkillBindingsLocked(skillID)
		r.skills[skillID] = &Skill{
			ID:          skillID,
			AppID:       integration.AppID,
			Name:        name,
			Description: desc,
			Category:    cat,
			Icon:        icon,
			Enabled:     true,
			Tools:       integration.Tools,
			Content:     content,
			IsCustom:    true,
			BoundAgents: bound,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		r.mu.Unlock()
	}

	return nil
}

func parseSkillMarkdown(raw string) (map[string]any, string) {
	meta := make(map[string]any)
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")

	if strings.HasPrefix(strings.TrimSpace(normalized), "---") {
		trimmed := strings.TrimSpace(normalized)
		first := strings.Index(trimmed, "---")
		second := strings.Index(trimmed[first+3:], "---")
		if second > 0 {
			fm := trimmed[first+3 : first+3+second]
			content := strings.TrimSpace(trimmed[first+3+second+3:])

			inToolsList := false
			var toolsList []string

			for _, line := range strings.Split(fm, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if strings.HasPrefix(line, "-") && inToolsList {
					toolName := strings.TrimSpace(strings.TrimPrefix(line, "-"))
					if toolName != "" {
						toolsList = append(toolsList, toolName)
					}
					continue
				}
				inToolsList = false

				key, val, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				key = strings.ToLower(strings.TrimSpace(key))
				val = strings.Trim(strings.TrimSpace(val), "\"'")

				switch key {
				case "name":
					meta["name"] = val
				case "description":
					meta["description"] = val
				case "category":
					meta["category"] = val
				case "icon":
					meta["icon"] = val
				case "tools":
					if val == "" {
						inToolsList = true
					} else {
						meta["tools"] = []string{val}
					}
				}
			}
			if len(toolsList) > 0 {
				meta["tools"] = toolsList
			}
			return meta, content
		}
	}

	// No frontmatter: extract title from first heading if present
	lines := strings.Split(normalized, "\n")
	title := ""
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "# ") {
			title = strings.TrimSpace(strings.TrimPrefix(l, "# "))
			break
		}
	}
	if title != "" {
		meta["name"] = title
	}
	return meta, normalized
}

// FetchSkillFromURL downloads markdown from a URL, resolving GitHub repo links to SKILL.md.
func FetchSkillFromURL(ctx context.Context, rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("invalid skill URL: must be http or https")
	}

	targetURLs := []string{rawURL}

	// Transform GitHub repository URL (e.g. https://github.com/owner/repo)
	if parsed.Host == "github.com" {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) == 2 {
			// https://github.com/owner/repo -> try main then master
			targetURLs = []string{
				fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/main/SKILL.md", parts[0], parts[1]),
				fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/master/SKILL.md", parts[0], parts[1]),
			}
		} else if len(parts) >= 4 && parts[2] == "blob" {
			// https://github.com/owner/repo/blob/branch/path/to/SKILL.md
			branch := parts[3]
			subpath := strings.Join(parts[4:], "/")
			targetURLs = []string{
				fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", parts[0], parts[1], branch, subpath),
			}
		}
	}

	client := &http.Client{Timeout: 15 * time.Second}
	var lastErr error

	for _, u := range targetURLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Cuan-Agent-Skill-Installer/1.0")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024)) // 2MB max
			if err != nil {
				return "", err
			}
			return string(data), nil
		}
		lastErr = fmt.Errorf("HTTP status %d from %s", resp.StatusCode, u)
	}

	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("could not fetch skill from URL")
}

// InstallSkill downloads and installs a modular skill from a web URL or GitHub repository.
func (r *Registry) InstallSkill(ctx context.Context, sourceURL string, boundAgents []string) (*Skill, error) {
	content, err := FetchSkillFromURL(ctx, sourceURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch skill from URL: %w", err)
	}

	meta, body := parseSkillMarkdown(content)
	name, _ := meta["name"].(string)
	if name == "" {
		name = filepath.Base(strings.TrimSuffix(sourceURL, ".git"))
		if name == "" || name == "." {
			name = "Custom Skill"
		}
	}
	desc, _ := meta["description"].(string)
	if desc == "" {
		desc = fmt.Sprintf("Skill modular terpasang dari %s", sourceURL)
	}
	cat, _ := meta["category"].(string)
	if cat == "" {
		cat = "custom"
	}
	icon, _ := meta["icon"].(string)
	if icon == "" {
		icon = "sparkles"
	}
	tools, _ := meta["tools"].([]string)

	slug := toSlug(name)
	skillID := slug

	// Persist to disk if skillsDir configured
	r.mu.RLock()
	dir := r.skillsDir
	r.mu.RUnlock()

	if dir != "" {
		targetDir := filepath.Join(dir, skillID)
		if err := os.MkdirAll(targetDir, 0755); err == nil {
			_ = os.WriteFile(filepath.Join(targetDir, "SKILL.md"), []byte(content), 0644)
		}
	}

	if len(boundAgents) == 0 {
		boundAgents = []string{"agent_cuan"}
	}

	now := time.Now()
	skill := &Skill{
		ID:          skillID,
		Name:        name,
		Description: desc,
		Category:    cat,
		Icon:        icon,
		Enabled:     true,
		Tools:       tools,
		Content:     body,
		SourceURL:   sourceURL,
		IsCustom:    true,
		BoundAgents: boundAgents,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	r.mu.Lock()
	r.skills[skillID] = skill
	for _, agentID := range boundAgents {
		if r.agentSkills[agentID] == nil {
			r.agentSkills[agentID] = make(map[string]bool)
		}
		r.agentSkills[agentID][skillID] = true
	}
	r.mu.Unlock()

	return skill, nil
}

// InstallSkillFromContent registers a custom skill directly from markdown content.
func (r *Registry) InstallSkillFromContent(ctx context.Context, id, name, description, category, content string, boundAgents []string) (*Skill, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("skill name is required")
	}
	if strings.TrimSpace(id) == "" {
		id = toSlug(name)
	}
	if strings.TrimSpace(description) == "" {
		description = fmt.Sprintf("Custom skill: %s", name)
	}
	if strings.TrimSpace(category) == "" {
		category = "custom"
	}
	if len(boundAgents) == 0 {
		boundAgents = []string{"agent_cuan"}
	}

	// Persist to disk
	r.mu.RLock()
	dir := r.skillsDir
	r.mu.RUnlock()

	if dir != "" {
		targetDir := filepath.Join(dir, id)
		if err := os.MkdirAll(targetDir, 0755); err == nil {
			formatted := fmt.Sprintf("---\nname: %s\ndescription: %s\ncategory: %s\n---\n\n%s", name, description, category, content)
			_ = os.WriteFile(filepath.Join(targetDir, "SKILL.md"), []byte(formatted), 0644)
		}
	}

	now := time.Now()
	skill := &Skill{
		ID:          id,
		Name:        name,
		Description: description,
		Category:    category,
		Icon:        "sparkles",
		Enabled:     true,
		Content:     content,
		IsCustom:    true,
		BoundAgents: boundAgents,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	r.mu.Lock()
	r.skills[id] = skill
	for _, agentID := range boundAgents {
		if r.agentSkills[agentID] == nil {
			r.agentSkills[agentID] = make(map[string]bool)
		}
		r.agentSkills[agentID][id] = true
	}
	r.mu.Unlock()

	return skill, nil
}

// UninstallSkill deletes a custom skill from registry and disk.
func (r *Registry) UninstallSkill(ctx context.Context, skillID string) error {
	r.mu.Lock()
	skill, ok := r.skills[skillID]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("skill '%s' not found", skillID)
	}
	delete(r.skills, skillID)
	for agentID := range r.agentSkills {
		delete(r.agentSkills[agentID], skillID)
	}
	dir := r.skillsDir
	r.mu.Unlock()

	if dir != "" && skill.IsCustom {
		targetDir := filepath.Join(dir, skillID)
		_ = os.RemoveAll(targetDir)
	}

	return nil
}

// EncodeStdioBaseURL encodes a stdio ServerConfig command, args, and working_dir into a stdio:// URI.
func EncodeStdioBaseURL(cfg ServerConfig) string {
	cmd := strings.TrimSpace(cfg.Command)
	if cmd == "" {
		return ""
	}
	u := &url.URL{
		Scheme: "stdio",
		Host:   "local",
	}
	q := u.Query()
	q.Set("cmd", cmd)
	for _, a := range cfg.Args {
		q.Add("arg", a)
	}
	if wd := strings.TrimSpace(cfg.WorkingDir); wd != "" {
		q.Set("dir", wd)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// DecodeStdioBaseURL extracts command, args, and workingDir from an encoded stdio:// URI.
func DecodeStdioBaseURL(raw string) (command string, args []string, workingDir string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.ToLower(parsed.Scheme) != "stdio" {
		return "", nil, "", false
	}
	q := parsed.Query()
	cmd := strings.TrimSpace(q.Get("cmd"))
	if cmd == "" {
		// Support simple stdio://<command> or stdio:///<path>
		cmd = strings.TrimSpace(parsed.Host + parsed.Path)
	}
	if cmd == "" {
		return "", nil, "", false
	}
	return cmd, q["arg"], strings.TrimSpace(q.Get("dir")), true
}

func normalizeRemoteMCPConfig(cfg ServerConfig) (ServerConfig, error) {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		cfg.Name = "Custom MCP Server"
	}
	cfg.ID = strings.TrimSpace(cfg.ID)
	cfg.Description = strings.TrimSpace(cfg.Description)
	if err := validateMCPHeaders(cfg.Headers); err != nil {
		return cfg, err
	}
	for name := range cfg.Headers {
		if strings.EqualFold(name, "Authorization") && (strings.TrimSpace(cfg.APIKey) != "" || strings.TrimSpace(cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]) != "") {
			return cfg, errors.New("configure either a bearer token or an Authorization header, not both")
		}
	}
	if cfg.Transport == "" {
		if strings.TrimSpace(cfg.Command) != "" {
			cfg.Transport = TransportStdio
		} else {
			cfg.Transport = TransportHTTP
		}
	}
	switch cfg.Transport {
	case TransportHTTP, TransportSSE:
		if len(cfg.SecretFiles) > 0 {
			return cfg, errors.New("private credential files are only supported for local stdio MCP servers")
		}
		cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
		if cfg.BaseURL == "" {
			return cfg, errors.New("base_url is required for remote MCP server")
		}
		if err := ValidateRemoteMCPURL(cfg.BaseURL, cfg.AllowPrivateNetwork); err != nil {
			return cfg, err
		}
	case TransportStdio:
		if len(cfg.Headers) > 0 {
			return cfg, errors.New("custom HTTP headers are only supported for HTTP and SSE MCP servers; use environment variables for stdio")
		}
		cfg.Command = strings.TrimSpace(cfg.Command)
		if cfg.Command == "" && strings.TrimSpace(cfg.BaseURL) != "" {
			if cmd, args, wd, ok := DecodeStdioBaseURL(cfg.BaseURL); ok {
				cfg.Command = cmd
				if len(cfg.Args) == 0 {
					cfg.Args = args
				}
				if strings.TrimSpace(cfg.WorkingDir) == "" {
					cfg.WorkingDir = wd
				}
			}
		}
		if cfg.Command == "" {
			return cfg, errors.New("command is required for stdio MCP server")
		}
		if err := validateStdioSecretFiles(cfg.Env, cfg.SecretFiles); err != nil {
			return cfg, err
		}
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = EncodeStdioBaseURL(cfg)
		}
	default:
		return cfg, fmt.Errorf("unsupported MCP transport %q (expected http, sse, or stdio)", cfg.Transport)
	}
	return cfg, nil
}

const (
	maxStdioSecretFiles      = 16
	maxStdioSecretFileBytes  = 64 << 10
	maxStdioSecretTotalBytes = 512 << 10
)

func validateStdioSecretFiles(env, files map[string]string) error {
	if len(files) > maxStdioSecretFiles {
		return fmt.Errorf("at most %d private credential files are supported", maxStdioSecretFiles)
	}
	total := 0
	for name, contents := range files {
		if !validStdioEnvName(name) {
			return fmt.Errorf("private credential file variable %q must be a valid environment variable name", name)
		}
		upper := strings.ToUpper(name)
		if upper == "PATH" || upper == "HOME" || upper == "TMPDIR" || upper == "LANG" || upper == "SSH_AUTH_SOCK" || upper == "SSH_AGENT_PID" || strings.HasPrefix(upper, "CUAN_TASK_") {
			return fmt.Errorf("private credential file variable %q is reserved", name)
		}
		if _, exists := env[name]; exists {
			return fmt.Errorf("environment variable %q cannot be both a plain value and a private credential file", name)
		}
		if contents == "" {
			return fmt.Errorf("private credential file %q cannot be empty", name)
		}
		if len(contents) > maxStdioSecretFileBytes {
			return fmt.Errorf("private credential file %q exceeds the %d-byte limit", name, maxStdioSecretFileBytes)
		}
		total += len(contents)
	}
	if total > maxStdioSecretTotalBytes {
		return fmt.Errorf("private credential files exceed the %d-byte total limit", maxStdioSecretTotalBytes)
	}
	return nil
}

func validStdioEnvName(name string) bool {
	if name == "" || !((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z') || name[0] == '_') {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func (r *Registry) removeRemoteConnectorFlatToolsLocked(appID string, caps []string) {
	for _, oldCap := range caps {
		if r.builtInTools[oldCap] {
			continue
		}
		var fallbackAppID string
		var fallbackDef ToolDefinition
		var fallbackClient *Client
		for otherID, appTools := range r.remoteTools {
			if otherID == appID {
				continue
			}
			if def, ok := appTools[oldCap]; ok {
				if client := r.remoteClients[otherID]; client != nil {
					fallbackAppID = otherID
					fallbackDef = def
					fallbackClient = client
					break
				}
			}
		}
		if fallbackAppID != "" {
			capName := fallbackDef.Name
			r.tools[oldCap] = fallbackDef
			r.handlers[oldCap] = func(execCtx context.Context, args map[string]any) (*ToolCallResponse, error) {
				return fallbackClient.ExecuteTool(execCtx, capName, args)
			}
		} else {
			delete(r.tools, oldCap)
			delete(r.handlers, oldCap)
		}
	}
}

func (r *Registry) storeRemoteMCPAppLocked(cfg ServerConfig, client *Client, tools []ToolDefinition, status, errMsg string) *App {
	// Remove stale tools from previous registration of the same connector without
	// clobbering built-in tools or identically named tools owned by other connectors.
	if r.remoteTools == nil {
		r.remoteTools = make(map[string]map[string]ToolDefinition)
	}
	delete(r.remoteTools, cfg.ID)
	if existing, ok := r.apps[cfg.ID]; ok && existing != nil {
		r.removeRemoteConnectorFlatToolsLocked(cfg.ID, existing.Capabilities)
	}

	appToolMap := make(map[string]ToolDefinition, len(tools))
	toolNames := make([]string, 0, len(tools))
	for _, tool := range tools {
		tName := tool.Name
		toolNames = append(toolNames, tName)
		appToolMap[tName] = tool
		if !r.builtInTools[tName] {
			r.tools[tName] = tool
			r.handlers[tName] = func(execCtx context.Context, args map[string]any) (*ToolCallResponse, error) {
				return client.ExecuteTool(execCtx, tName, args)
			}
		}
	}
	r.remoteTools[cfg.ID] = appToolMap

	now := time.Now()
	var connectedAt *time.Time
	if status == "connected" {
		connectedAt = &now
	}
	app := &App{
		ID:                  cfg.ID,
		ProjectID:           strings.TrimSpace(cfg.ProjectID),
		Name:                cfg.Name,
		Description:         cfg.Description,
		Icon:                "plug",
		Category:            "connector",
		Status:              status,
		BaseURL:             cfg.BaseURL,
		Transport:           string(cfg.Transport),
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
		IsCustom:            !IsGoogleWorkspaceAppID(cfg.ID),
		ConnectionSupported: true,
		ConnectedAt:         connectedAt,
		Capabilities:        toolNames,
		Error:               errMsg,
	}
	if app.Description == "" {
		switch {
		case status == "connected" && len(tools) == 0:
			app.Description = "Menyediakan sumber informasi atau prompt bagi agen."
		case status == "connected":
			app.Description = fmt.Sprintf("Konektor MCP eksternal (%s) dengan %d tools aktif.", cfg.BaseURL, len(tools))
		default:
			app.Description = fmt.Sprintf("Konektor MCP eksternal (%s).", cfg.BaseURL)
		}
	}
	r.apps[cfg.ID] = app
	if client != nil {
		r.remoteClients[cfg.ID] = client
	}

	// Companion Skill for agent prompt awareness (preserve SKILL.md content if already installed)
	companionSkillID := "skill_" + cfg.ID
	companionSkillID = GoogleWorkspaceSkillID(cfg.ID)
	bound := r.seedCustomSkillBindingsLocked(companionSkillID)
	if IsGoogleWorkspaceAppID(cfg.ID) {
		// Google Workspace data is available only to Cuan's public assistant.
		// Do not implicitly expose the owner's files to other agents.
		bound = []string{"agent_cuan"}
		for agentID := range r.agentSkills {
			if r.agentSkills[agentID] == nil {
				r.agentSkills[agentID] = make(map[string]bool)
			}
			r.agentSkills[agentID][companionSkillID] = agentID == "agent_cuan"
		}
	}
	existingSkill := r.skills[companionSkillID]
	companionSkill := &Skill{
		ID:          companionSkillID,
		AppID:       cfg.ID,
		Name:        cfg.Name + " Tools",
		Description: fmt.Sprintf("Alat eksternal dan kapabilitas dari konektor %s (%d tools).", cfg.Name, len(tools)),
		Icon:        "plug",
		Category:    "automation",
		Enabled:     status == "connected",
		IsCustom:    !IsGoogleWorkspaceAppID(cfg.ID),
		Tools:       toolNames,
		BoundAgents: bound,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if status == "connected" && len(tools) == 0 {
		companionSkill.Name = cfg.Name
		companionSkill.Description = app.Description
	}
	if cfg.ID == AppGoogleSheetsID {
		companionSkill.Name = "Google Sheets Sync"
		companionSkill.Description = fmt.Sprintf("Tool Sheets resmi yang sudah terhubung (%d tools).", len(tools))
		companionSkill.Icon = "table"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleDriveID {
		companionSkill.Name = "Google Drive"
		companionSkill.Description = fmt.Sprintf("Tool Google Drive resmi yang sudah terhubung (%d tools).", len(tools))
		companionSkill.Icon = "drive"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleTasksID {
		companionSkill.Name = "Google Tasks"
		companionSkill.Description = fmt.Sprintf("Tool Google Tasks resmi yang sudah terhubung (%d tools).", len(tools))
		companionSkill.Icon = "tasks"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleGmailID {
		companionSkill.Name = "Gmail"
		companionSkill.Description = fmt.Sprintf("Tool Gmail resmi yang sudah terhubung untuk mencari email dan menyiapkan draft (%d tools).", len(tools))
		companionSkill.Icon = "mail"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleCalendarID {
		companionSkill.Name = "Google Calendar"
		companionSkill.Description = fmt.Sprintf("Tool Google Calendar resmi untuk melihat jadwal dan mengelola acara (%d tools).", len(tools))
		companionSkill.Icon = "calendar"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleDocsID {
		companionSkill.Name = "Google Docs"
		companionSkill.Description = fmt.Sprintf("Tool Google Docs resmi untuk membaca dan memperbarui dokumen (%d tools).", len(tools))
		companionSkill.Icon = "file-text"
		companionSkill.Category = "productivity"
	} else if cfg.ID == AppGoogleChatID {
		companionSkill.Name = "Google Chat"
		companionSkill.Description = fmt.Sprintf("Tool Google Chat resmi untuk mencari percakapan dan membaca pesan (%d tools).", len(tools))
		companionSkill.Icon = "message-square"
		companionSkill.Category = "productivity"
	}
	if existingSkill != nil {
		if existingSkill.Content != "" {
			companionSkill.Content = existingSkill.Content
		}
		if existingSkill.Name != "" {
			companionSkill.Name = existingSkill.Name
		}
		if existingSkill.Description != "" {
			companionSkill.Description = existingSkill.Description
		}
		if existingSkill.Category != "" {
			companionSkill.Category = existingSkill.Category
		}
		if existingSkill.SourceURL != "" {
			companionSkill.SourceURL = existingSkill.SourceURL
		}
	}
	r.skills[companionSkillID] = companionSkill

	return app
}

func (r *Registry) uniqueRemoteMCPIDLocked(name string) string {
	base := "mcp_" + toSlug(name)
	if _, exists := r.apps[base]; !exists {
		return base
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s_%d", base, i)
		if _, exists := r.apps[candidate]; !exists {
			return candidate
		}
	}
	return fmt.Sprintf("%s_%d", base, time.Now().UnixNano())
}

// discoverRemoteMCPConnector requires at least one usable capability.
func discoverRemoteMCPConnector(ctx context.Context, client *Client) ([]ToolDefinition, error) {
	tools, err := client.DiscoverTools(ctx)
	if err != nil && (!isUnsupportedRemoteMethod(err) || IsGoogleWorkspaceAppID(client.cfg.ID)) {
		return nil, fmt.Errorf("failed to discover MCP tools: %w", err)
	}
	if len(tools) > 0 {
		return tools, nil
	}
	if IsGoogleWorkspaceAppID(client.cfg.ID) {
		return nil, errors.New("MCP server exposed no executable tools for this Google Workspace connector")
	}

	discoveryCtx, cancel := context.WithTimeout(ctx, remoteMCPContextConnectorTimeout)
	defer cancel()
	// The OAuth tool listing uses a separate SDK session. Initialize the
	// context transport once before issuing the parallel context queries.
	if err := client.ensureInitialized(discoveryCtx); err != nil {
		return nil, fmt.Errorf("MCP server exposed no executable tools and could not initialize context discovery: %w", err)
	}
	discovered := listRemoteMCPConnectorContext(discoveryCtx, remoteMCPContextConnector{
		app:    &App{ID: client.cfg.ID, Name: client.cfg.Name},
		client: client,
	}, RemoteMCPAllContext)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(discovered.Resources) > 0 || len(discovered.ResourceTemplates) > 0 || len(discovered.Prompts) > 0 {
		return []ToolDefinition{}, nil
	}
	const emptyMessage = "MCP server exposed no executable tools, readable resources, resource templates, or prompts"
	if len(discovered.Warnings) > 0 {
		warning := discovered.Warnings[0]
		return nil, fmt.Errorf("%s. %s: %s", emptyMessage, warning.Capability, warning.Message)
	}
	return nil, errors.New(emptyMessage)
}

// RegisterRemoteMCP connects to an external MCP server and verifies its capabilities.
func (r *Registry) RegisterRemoteMCP(ctx context.Context, cfg ServerConfig) (*App, []ToolDefinition, error) {
	connectorAllowsPrivateNetwork := cfg.AllowPrivateNetwork
	r.mu.RLock()
	cfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork || r.allowPrivateRemoteMCP
	r.mu.RUnlock()

	cfg, err := normalizeRemoteMCPConfig(cfg)
	if err != nil {
		return nil, nil, err
	}

	client := NewClient(cfg)
	tools, err := discoverRemoteMCPConnector(ctx, client)
	if err != nil {
		client.Close()
		return nil, nil, err
	}

	r.mu.Lock()
	if cfg.ID == "" {
		cfg.ID = r.uniqueRemoteMCPIDLocked(cfg.Name)
	}
	client.cfg.ID = cfg.ID
	if prevClient, ok := r.remoteClients[cfg.ID]; ok && prevClient != nil && prevClient != client {
		prevClient.Close()
	}
	appCfg := cfg
	appCfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork
	app := r.storeRemoteMCPAppLocked(appCfg, client, tools, "connected", "")
	r.mu.Unlock()

	return app, tools, nil
}

// RestoreRemoteMCP reloads a persisted remote MCP connector at startup.
// If the remote endpoint is unreachable, it records the connector with status "error" instead of omitting it.
func (r *Registry) RestoreRemoteMCP(ctx context.Context, cfg ServerConfig) (*App, []ToolDefinition, error) {
	connectorAllowsPrivateNetwork := cfg.AllowPrivateNetwork
	r.mu.RLock()
	cfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork || r.allowPrivateRemoteMCP
	r.mu.RUnlock()

	cfg, err := normalizeRemoteMCPConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	if cfg.ID == "" {
		cfg.ID = "mcp_" + toSlug(cfg.Name)
	}

	if !cfg.Enabled {
		r.mu.Lock()
		appCfg := cfg
		appCfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork
		app := r.storeRemoteMCPAppLocked(appCfg, nil, nil, "disconnected", "")
		r.mu.Unlock()
		return app, nil, nil
	}

	client := NewClient(cfg)
	tools, err := discoverRemoteMCPConnector(ctx, client)
	if err != nil {
		client.Close()
		r.mu.Lock()
		appCfg := cfg
		appCfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork
		app := r.storeRemoteMCPAppLocked(appCfg, nil, nil, "error", err.Error())
		r.mu.Unlock()
		return app, nil, err
	}
	r.mu.Lock()
	appCfg := cfg
	appCfg.AllowPrivateNetwork = connectorAllowsPrivateNetwork
	app := r.storeRemoteMCPAppLocked(appCfg, client, tools, "connected", "")
	r.mu.Unlock()

	return app, tools, nil
}

// ConnectorToolPrefix returns a stable, lowercase slug prefix identifying an external MCP connector.
func ConnectorToolPrefix(appName, appID string) string {
	trimmed := strings.TrimSpace(appName)
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, " mcp") && len(trimmed) > 4 {
		trimmed = strings.TrimSpace(trimmed[:len(trimmed)-4])
	} else if strings.HasSuffix(lower, "-mcp") && len(trimmed) > 4 {
		trimmed = strings.TrimSpace(trimmed[:len(trimmed)-4])
	}
	if trimmed != "" {
		return toSlug(trimmed)
	}
	id := strings.TrimSpace(appID)
	id = strings.TrimPrefix(strings.ToLower(id), "mcp_")
	if id == "" {
		return ""
	}
	return toSlug(id)
}

func exposedRemoteToolName(app *App, rawName string) string {
	if app == nil || rawName == "" {
		return rawName
	}
	prefix := ConnectorToolPrefix(app.Name, app.ID)
	if prefix == "" {
		return rawName
	}
	lowerRaw := strings.ToLower(rawName)
	if lowerRaw == prefix || strings.HasPrefix(lowerRaw, prefix+"_") || strings.HasPrefix(lowerRaw, prefix+"-") {
		return rawName
	}
	return prefix + "__" + rawName
}

func formatRemoteToolDescription(app *App, rawName, exposedName, rawDesc string) string {
	desc := strings.TrimSpace(rawDesc)
	if app == nil || strings.TrimSpace(app.Name) == "" {
		return desc
	}
	tag := "[" + strings.TrimSpace(app.Name)
	if strings.TrimSpace(app.ID) != "" {
		tag += " (" + strings.TrimSpace(app.ID) + ")"
	}
	if rawName != "" && rawName != exposedName {
		tag += " · remote tool: " + rawName
	}
	tag += "]"
	if strings.HasPrefix(desc, "["+strings.TrimSpace(app.Name)) {
		return desc
	}
	if desc == "" {
		return tag
	}
	return tag + " " + desc
}

func (r *Registry) sortedConnectedCustomAppsLocked() []*App {
	var apps []*App
	for _, app := range r.apps {
		if app == nil || (!app.IsCustom && !IsGoogleWorkspaceAppID(app.ID)) || app.Status != "connected" {
			continue
		}
		apps = append(apps, app)
	}
	sort.Slice(apps, func(i, j int) bool {
		return apps[i].ID < apps[j].ID
	})
	return apps
}

func (r *Registry) lookupRemoteToolDefLocked(appID, capName string) (ToolDefinition, bool) {
	if r.remoteTools != nil {
		if appTools, ok := r.remoteTools[appID]; ok {
			if def, ok := appTools[capName]; ok {
				return def, true
			}
		}
	}
	def, ok := r.tools[capName]
	return def, ok
}

// ListRemoteMCPTools returns all tool definitions belonging to currently connected custom Remote MCP apps.
func (r *Registry) ListRemoteMCPTools() []ToolDefinition {
	return r.ListRemoteMCPToolsForAgent("")
}

// ListRemoteMCPToolsForAgent returns remote MCP tool definitions accessible to agentID.
// Generic tool names are namespaced with their connector prefix (e.g. tebar__create_post)
// unless the remote name already carries the connector prefix, and every definition includes
// AppID/AppName/RemoteName metadata and connector-attributed descriptions.
func (r *Registry) ListRemoteMCPToolsForAgent(agentID string) []ToolDefinition {
	return r.ListRemoteMCPToolsForAgentInProject(agentID, "")
}

// ListRemoteMCPToolsForAgentInProject includes global connectors and connectors
// assigned to projectID. Empty project context intentionally exposes only global
// connectors so background turns cannot inherit an unrelated project's tools.
func (r *Registry) ListRemoteMCPToolsForAgentInProject(agentID, projectID string) []ToolDefinition {
	return r.DiscoverRemoteMCPToolsForAgentInProject(agentID, projectID).Tools
}

func (r *Registry) DiscoverRemoteMCPToolsForAgentInProject(agentID, projectID string) RemoteMCPToolDiscovery {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	defer r.mu.RUnlock()

	usedBaseURL := make(map[string]string)
	tools := []ToolDefinition{}
	for _, app := range r.sortedConnectedCustomAppsLocked() {
		if app.ProjectID != "" && app.ProjectID != projectID {
			continue
		}
		if !r.isAppAllowedLocked(normAgent, app.ID) {
			continue
		}
		for _, capName := range app.Capabilities {
			if !r.agentToolAllowedLocked(normAgent, app.ID, capName) {
				continue
			}
			def, ok := r.lookupRemoteToolDefLocked(app.ID, capName)
			if !ok {
				continue
			}
			exposed := exposedRemoteToolName(app, capName)
			if prevBaseURL, taken := usedBaseURL[exposed]; taken {
				if prevBaseURL == app.BaseURL {
					continue
				}
				idCandidate := toSlug(app.ID) + "__" + capName
				if prevIDBase, idTaken := usedBaseURL[idCandidate]; idTaken && prevIDBase == app.BaseURL {
					continue
				}
				exposed = idCandidate
			}
			usedBaseURL[exposed] = app.BaseURL
			// Preserve the provider definition, including output schemas and
			// annotations. Authorization above uses only Cuan's permissions.
			def.Name = exposed
			def.Description = formatRemoteToolDescription(app, capName, exposed, def.Description)
			def.AppID = app.ID
			def.AppName = app.Name
			def.RemoteName = capName
			tools = append(tools, def)
		}
	}
	sort.Slice(tools, func(i, j int) bool {
		return tools[i].Name < tools[j].Name
	})
	result := RemoteMCPToolDiscovery{Status: "success", Tools: tools, Total: len(tools)}
	for _, app := range r.apps {
		if app == nil || app.Status != "error" || (!app.IsCustom && !IsGoogleWorkspaceAppID(app.ID)) ||
			(app.ProjectID != "" && app.ProjectID != projectID) {
			continue
		}
		// Discovery errors disable the companion skill globally. Check its
		// agent binding to describe the outage only to eligible sessions.
		if normAgent != "" && !r.agentSkills[normAgent][GoogleWorkspaceSkillID(app.ID)] {
			continue
		}
		result.Warnings = append(result.Warnings, RemoteMCPContextWarning{
			ConnectorID: app.ID, ConnectorName: app.Name, Capability: "tools",
			Message: "This connector could not load its tools. Check the connection in Settings and retry.",
		})
	}
	sort.Slice(result.Warnings, func(i, j int) bool {
		return result.Warnings[i].ConnectorID < result.Warnings[j].ConnectorID
	})
	return result
}

func (r *Registry) isAppAllowedLocked(normAgent, appID string) bool {
	skillID := "skill_" + appID
	skillID = GoogleWorkspaceSkillID(appID)
	if sk, ok := r.skills[skillID]; ok && sk != nil && !sk.Enabled {
		return false
	}
	if normAgent == "" {
		return true
	}
	bindings := r.agentSkills[normAgent]
	if bindings == nil {
		return false
	}
	return bindings[skillID]
}

type resolvedRemoteMCPTool struct {
	app     *App
	client  *Client
	rawName string
	allowed bool
	exposed string
}

func (r *Registry) resolveRemoteMCPToolLocked(normAgent, projectID, toolName string) (resolvedRemoteMCPTool, bool, error) {
	apps := r.sortedConnectedCustomAppsLocked()
	var exactExposed []resolvedRemoteMCPTool
	var exactIDQualified []resolvedRemoteMCPTool
	var exactRaw []resolvedRemoteMCPTool

	for _, app := range apps {
		if app.ProjectID != "" && app.ProjectID != projectID {
			continue
		}
		client := r.remoteClients[app.ID]
		idSlug := toSlug(app.ID)
		for _, capName := range app.Capabilities {
			allowed := r.agentToolAllowedLocked(normAgent, app.ID, capName)
			exposed := exposedRemoteToolName(app, capName)
			match := resolvedRemoteMCPTool{
				app:     app,
				client:  client,
				rawName: capName,
				allowed: allowed,
				exposed: exposed,
			}
			if exposed == toolName {
				exactExposed = append(exactExposed, match)
			}
			if idSlug != "" && idSlug+"__"+capName == toolName {
				exactIDQualified = append(exactIDQualified, match)
			}
			if capName == toolName {
				exactRaw = append(exactRaw, match)
			}
		}
	}

	pickMatch := func(matches []resolvedRemoteMCPTool) (resolvedRemoteMCPTool, bool, error) {
		if len(matches) == 0 {
			return resolvedRemoteMCPTool{}, false, nil
		}
		if len(matches) == 1 {
			return matches[0], true, nil
		}
		var permitted []resolvedRemoteMCPTool
		for _, m := range matches {
			if m.allowed {
				permitted = append(permitted, m)
			}
		}
		if len(permitted) == 0 {
			return matches[0], true, nil
		}
		if len(permitted) == 1 {
			return permitted[0], true, nil
		}
		firstURL := permitted[0].app.BaseURL
		allSameURL := true
		candidates := make([]string, 0, len(permitted))
		for _, m := range permitted {
			if m.app.BaseURL != firstURL {
				allSameURL = false
			}
			candidates = append(candidates, m.exposed)
		}
		if allSameURL {
			return permitted[0], true, nil
		}
		return resolvedRemoteMCPTool{}, true, fmt.Errorf("ambiguous remote MCP tool %q matches multiple connectors; use one of: %s", toolName, strings.Join(candidates, ", "))
	}

	if len(exactIDQualified) > 0 && (len(exactExposed) == 0 || len(exactExposed) > 1) {
		return pickMatch(exactIDQualified)
	}
	if len(exactExposed) > 0 {
		return pickMatch(exactExposed)
	}
	if len(exactIDQualified) > 0 {
		return pickMatch(exactIDQualified)
	}
	return pickMatch(exactRaw)
}

// IsRemoteMCPTool reports whether toolName belongs to a currently connected custom Remote MCP app.
func (r *Registry) IsRemoteMCPTool(toolName string) bool {
	allowed, known := r.IsRemoteMCPToolAllowedForAgent("", toolName)
	return known && allowed
}

// IsRemoteMCPToolAllowedForAgent checks whether toolName belongs to a connected custom Remote MCP app
// and is permitted for agentID (or globally permitted when agentID is empty).
func (r *Registry) IsRemoteMCPToolAllowedForAgent(agentID, toolName string) (allowed bool, knownRemote bool) {
	return r.IsRemoteMCPToolAllowedForAgentInProject(agentID, "", toolName)
}

func (r *Registry) IsRemoteMCPToolAllowedForAgentInProject(agentID, projectID, toolName string) (allowed bool, knownRemote bool) {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	defer r.mu.RUnlock()

	match, known, _ := r.resolveRemoteMCPToolLocked(normAgent, projectID, toolName)
	if !known {
		return false, false
	}
	return match.allowed, true
}

// ExecuteRemoteMCPToolForAgent executes toolName only if it belongs to a connected custom Remote MCP
// app and is permitted for agentID. Accepts both connector-prefixed exposed names (e.g. tebar__create_post)
// and unambiguous raw remote tool names (e.g. create_post).
func (r *Registry) ExecuteRemoteMCPToolForAgent(ctx context.Context, agentID, toolName string, args map[string]any) (*ToolCallResponse, error) {
	return r.ExecuteRemoteMCPToolForAgentInProject(ctx, agentID, "", toolName, args)
}

func (r *Registry) ExecuteRemoteMCPToolForAgentInProject(ctx context.Context, agentID, projectID, toolName string, args map[string]any) (*ToolCallResponse, error) {
	return r.ExecuteRemoteMCPToolWithInputForAgentInProject(ctx, agentID, projectID, toolName, args, "", nil)
}

// ValidateRemoteMCPToolForAgentInProject checks connector resolution and
// permissions without invoking the provider. Callers that persist an
// irreversible-action reservation can use it to avoid poisoning retries when
// a tool is missing, disabled, ambiguous, or disconnected.
func (r *Registry) ValidateRemoteMCPToolForAgentInProject(agentID, projectID, toolName string) error {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	match, known, resolveErr := r.resolveRemoteMCPToolLocked(normAgent, projectID, toolName)
	r.mu.RUnlock()

	if !known {
		return fmt.Errorf("remote MCP tool not found or connector disconnected: %s", toolName)
	}
	if resolveErr != nil {
		return resolveErr
	}
	if !match.allowed {
		if normAgent == "" {
			return fmt.Errorf("%w: skill for tool %q is disabled", ErrPermissionDenied, toolName)
		}
		return fmt.Errorf("%w: agent %q is not permitted to use %q", ErrPermissionDenied, normAgent, toolName)
	}
	if match.client == nil {
		return fmt.Errorf("remote MCP client unavailable for connector %s", match.app.ID)
	}
	return nil
}

// ExecuteRemoteMCPToolWithInputForAgentInProject resumes a server-requested
// MCP multi-roundtrip while keeping the usual agent, project, and tool checks.
func (r *Registry) ExecuteRemoteMCPToolWithInputForAgentInProject(ctx context.Context, agentID, projectID, toolName string, args map[string]any, requestState string, inputResponses map[string]any) (*ToolCallResponse, error) {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	match, known, resolveErr := r.resolveRemoteMCPToolLocked(normAgent, projectID, toolName)
	r.mu.RUnlock()

	if !known {
		return nil, fmt.Errorf("remote MCP tool not found or connector disconnected: %s", toolName)
	}
	if resolveErr != nil {
		return nil, resolveErr
	}
	if !match.allowed {
		if normAgent == "" {
			return nil, fmt.Errorf("%w: skill for tool %q is disabled", ErrPermissionDenied, toolName)
		}
		return nil, fmt.Errorf("%w: agent %q is not permitted to use %q", ErrPermissionDenied, normAgent, toolName)
	}
	if match.client == nil {
		return nil, fmt.Errorf("remote MCP client unavailable for connector %s", match.app.ID)
	}
	return SafeExecuteTool(ctx, func(execCtx context.Context, execArgs map[string]any) (*ToolCallResponse, error) {
		return match.client.ExecuteToolWithInput(execCtx, match.rawName, execArgs, requestState, inputResponses)
	}, args, DefaultToolTimeout)
}

// UnregisterRemoteMCP disconnects a remote MCP connector and unregisters its tools.
func (r *Registry) UnregisterRemoteMCP(ctx context.Context, appID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	app, ok := r.apps[appID]
	if !ok {
		return fmt.Errorf("app '%s' not found", appID)
	}

	// Community skills can refer to a connector without being owned by it.
	// Clear those references before removing the app so a later restart does
	// not load permanently disabled skills with a dangling AppID.
	if err := r.detachSkillsFromAppLocked(appID); err != nil {
		return fmt.Errorf("detach skills from remote MCP %s: %w", appID, err)
	}

	delete(r.remoteTools, appID)
	r.removeRemoteConnectorFlatToolsLocked(appID, app.Capabilities)
	delete(r.apps, appID)
	if client, ok := r.remoteClients[appID]; ok && client != nil {
		client.Close()
	}
	delete(r.remoteClients, appID)

	companionSkillID := "skill_" + appID
	delete(r.skills, companionSkillID)
	for agentID := range r.agentSkills {
		delete(r.agentSkills[agentID], companionSkillID)
	}

	return nil
}

func (r *Registry) detachSkillsFromAppLocked(appID string) error {
	for skillID, skill := range r.skills {
		if skill == nil || skill.AppID != appID || skillID == GoogleWorkspaceSkillID(appID) {
			continue
		}

		// Restore the skill's own declared tool names. AttachSkillApp may have
		// filled an empty list with connector capabilities for prompt context.
		var declaredTools []string
		if strings.TrimSpace(r.skillsDir) != "" {
			path := filepath.Join(r.skillsDir, skillID, "SKILL.md")
			data, err := os.ReadFile(path)
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("read skill %s: %w", skillID, err)
			}
			if err == nil {
				meta, _ := parseSkillMarkdown(string(data))
				declaredTools, _ = meta["tools"].([]string)
			}
		}
		if err := writeSkillIntegrationMetadata(r.skillsDir, skillID, skillIntegrationMetadata{Tools: declaredTools}); err != nil {
			return fmt.Errorf("clear integration metadata for skill %s: %w", skillID, err)
		}
		skill.AppID = ""
		skill.Tools = append([]string(nil), declaredTools...)
		skill.UpdatedAt = time.Now()
		for _, permissions := range r.agentSkillToolPerms {
			delete(permissions, skillID)
		}
	}
	return nil
}
