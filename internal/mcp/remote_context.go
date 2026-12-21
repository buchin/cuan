package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

const remoteResourceScheme = "cuan-remote-mcp"
const remotePromptPrefix = "cuan_remote_mcp."

// RemoteMCPContext groups standard MCP resources and prompts from the remote
// connectors currently available to an agent in a project.
type RemoteMCPContext struct {
	Resources []map[string]any `json:"resources"`
	Prompts   []map[string]any `json:"prompts"`
}

type remoteMCPContextConnector struct {
	app    *App
	client *Client
}

func (r *Registry) remoteMCPContextConnectors(agentID, projectID string) []remoteMCPContextConnector {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	apps := r.sortedConnectedCustomAppsLocked()
	connectors := make([]remoteMCPContextConnector, 0, len(apps))
	for _, app := range apps {
		if app == nil || (app.ProjectID != "" && app.ProjectID != projectID) || !r.isAppAllowedLocked(normAgent, app.ID) {
			continue
		}
		client := r.remoteClients[app.ID]
		if client == nil {
			continue
		}
		copy := *app
		connectors = append(connectors, remoteMCPContextConnector{app: &copy, client: client})
	}
	return connectors
}

// ListRemoteMCPContextForAgentInProject lists resources and prompts only from
// connectors enabled for the agent and visible to the current project. MCP
// servers that do not implement one of these optional features are skipped.
func (r *Registry) ListRemoteMCPContextForAgentInProject(ctx context.Context, agentID, projectID string) RemoteMCPContext {
	connectors := r.remoteMCPContextConnectors(agentID, projectID)
	result := RemoteMCPContext{Resources: []map[string]any{}, Prompts: []map[string]any{}}
	for _, connector := range connectors {
		resources, err := connector.client.ListResources(ctx)
		if err == nil {
			for _, resource := range resources {
				remoteURI, _ := resource["uri"].(string)
				if strings.TrimSpace(remoteURI) == "" {
					continue
				}
				copy := cloneJSONMap(resource)
				copy["uri"] = encodeRemoteResourceURI(connector.app.ID, remoteURI)
				meta, _ := copy["_meta"].(map[string]any)
				if meta == nil {
					meta = map[string]any{}
				}
				meta["cuanRemoteMCP"] = map[string]any{"connectorId": connector.app.ID, "connectorName": connector.app.Name, "remoteUri": remoteURI}
				copy["_meta"] = meta
				result.Resources = append(result.Resources, copy)
			}
		}
		prompts, err := connector.client.ListPrompts(ctx)
		if err == nil {
			for _, prompt := range prompts {
				remoteName, _ := prompt["name"].(string)
				if strings.TrimSpace(remoteName) == "" {
					continue
				}
				copy := cloneJSONMap(prompt)
				copy["name"] = encodeRemotePromptName(connector.app.ID, remoteName)
				meta, _ := copy["_meta"].(map[string]any)
				if meta == nil {
					meta = map[string]any{}
				}
				meta["cuanRemoteMCP"] = map[string]any{"connectorId": connector.app.ID, "connectorName": connector.app.Name, "remoteName": remoteName}
				copy["_meta"] = meta
				result.Prompts = append(result.Prompts, copy)
			}
		}
	}
	sort.Slice(result.Resources, func(i, j int) bool {
		return fmt.Sprint(result.Resources[i]["uri"]) < fmt.Sprint(result.Resources[j]["uri"])
	})
	sort.Slice(result.Prompts, func(i, j int) bool {
		return fmt.Sprint(result.Prompts[i]["name"]) < fmt.Sprint(result.Prompts[j]["name"])
	})
	return result
}

// ReadRemoteMCPResourceForAgentInProject resolves a Cuan-namespaced resource
// URI and checks connector and project access again before reading it.
func (r *Registry) ReadRemoteMCPResourceForAgentInProject(ctx context.Context, agentID, projectID, uri string) (map[string]any, error) {
	connectorID, remoteURI, err := decodeRemoteResourceURI(uri)
	if err != nil {
		return nil, err
	}
	connector, err := r.remoteMCPContextConnector(agentID, projectID, connectorID)
	if err != nil {
		return nil, err
	}
	return connector.client.ReadResource(ctx, remoteURI)
}

// GetRemoteMCPPromptForAgentInProject expands a namespaced prompt from a
// connector available to the agent and project.
func (r *Registry) GetRemoteMCPPromptForAgentInProject(ctx context.Context, agentID, projectID, name string, arguments map[string]any) (map[string]any, error) {
	connectorID, remoteName, err := decodeRemotePromptName(name)
	if err != nil {
		return nil, err
	}
	connector, err := r.remoteMCPContextConnector(agentID, projectID, connectorID)
	if err != nil {
		return nil, err
	}
	return connector.client.GetPrompt(ctx, remoteName, arguments)
}

func (r *Registry) remoteMCPContextConnector(agentID, projectID, connectorID string) (remoteMCPContextConnector, error) {
	normAgent := NormalizeSkillAgentID(agentID)
	projectID = strings.TrimSpace(projectID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	app := r.apps[connectorID]
	if app == nil || !app.IsCustom || app.Status != "connected" || (app.ProjectID != "" && app.ProjectID != projectID) {
		return remoteMCPContextConnector{}, fmt.Errorf("remote MCP connector not found or unavailable: %s", connectorID)
	}
	if !r.isAppAllowedLocked(normAgent, app.ID) {
		return remoteMCPContextConnector{}, fmt.Errorf("%w: agent %q is not permitted to use connector %q", ErrPermissionDenied, normAgent, app.Name)
	}
	client := r.remoteClients[app.ID]
	if client == nil {
		return remoteMCPContextConnector{}, fmt.Errorf("remote MCP client unavailable for connector %s", app.ID)
	}
	copy := *app
	return remoteMCPContextConnector{app: &copy, client: client}, nil
}

func encodeRemoteResourceURI(connectorID, remoteURI string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(connectorID + "\x00" + remoteURI))
	return remoteResourceScheme + "://" + encoded
}

func decodeRemoteResourceURI(uri string) (string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(uri))
	if err != nil || parsed.Scheme != remoteResourceScheme || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", errors.New("invalid Cuan remote MCP resource URI")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parsed.Host)
	if err != nil {
		return "", "", errors.New("invalid Cuan remote MCP resource URI")
	}
	parts := strings.SplitN(string(decoded), "\x00", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", errors.New("invalid Cuan remote MCP resource URI")
	}
	return parts[0], parts[1], nil
}

func encodeRemotePromptName(connectorID, remoteName string) string {
	return remotePromptPrefix + base64.RawURLEncoding.EncodeToString([]byte(connectorID)) + "." + remoteName
}

func decodeRemotePromptName(name string) (string, string, error) {
	if !strings.HasPrefix(name, remotePromptPrefix) {
		return "", "", errors.New("invalid Cuan remote MCP prompt name")
	}
	encodedID, remoteName, ok := strings.Cut(strings.TrimPrefix(name, remotePromptPrefix), ".")
	if !ok || encodedID == "" || strings.TrimSpace(remoteName) == "" {
		return "", "", errors.New("invalid Cuan remote MCP prompt name")
	}
	connectorID, err := base64.RawURLEncoding.DecodeString(encodedID)
	if err != nil || strings.TrimSpace(string(connectorID)) == "" {
		return "", "", errors.New("invalid Cuan remote MCP prompt name")
	}
	return string(connectorID), remoteName, nil
}

func cloneJSONMap(source map[string]any) map[string]any {
	copy := make(map[string]any, len(source))
	for key, value := range source {
		copy[key] = value
	}
	return copy
}
