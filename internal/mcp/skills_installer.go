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
