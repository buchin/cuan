package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const remoteResourceScheme = "cuan-remote-mcp"
const remotePromptPrefix = "cuan_remote_mcp."
const remoteMCPContextConcurrency = 8
const remoteMCPContextConnectorTimeout = 5 * time.Second

// RemoteMCPContext groups standard MCP resources and prompts from the remote
// connectors currently available to an agent in a project.
type RemoteMCPContext struct {
	Resources []map[string]any          `json:"resources"`
	Prompts   []map[string]any          `json:"prompts"`
	Warnings  []RemoteMCPContextWarning `json:"warnings,omitempty"`
}

// RemoteMCPContextWarning reports a failed optional capability without
// exposing provider response bodies or connector credentials to the agent.
type RemoteMCPContextWarning struct {
	ConnectorID   string `json:"connectorId"`
	ConnectorName string `json:"connectorName"`
	Capability    string `json:"capability"`
	Message       string `json:"message"`
}

// RemoteMCPToolDiscovery carries the tools and scoped availability warnings
// from the same registry snapshot.
type RemoteMCPToolDiscovery struct {
	Status   string                    `json:"status"`
	Tools    []ToolDefinition          `json:"tools"`
	Total    int                       `json:"total"`
	Warnings []RemoteMCPContextWarning `json:"warnings,omitempty"`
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
	perConnector := make([]RemoteMCPContext, len(connectors))
	sem := make(chan struct{}, remoteMCPContextConcurrency)
	var wg sync.WaitGroup
	for i, connector := range connectors {
		wg.Add(1)
		go func(i int, connector remoteMCPContextConnector) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			connectorCtx, cancel := context.WithTimeout(ctx, remoteMCPContextConnectorTimeout)
			defer cancel()
			perConnector[i] = listRemoteMCPConnectorContext(connectorCtx, connector)
		}(i, connector)
	}
	wg.Wait()
	for _, connectorContext := range perConnector {
		result.Resources = append(result.Resources, connectorContext.Resources...)
		result.Prompts = append(result.Prompts, connectorContext.Prompts...)
		result.Warnings = append(result.Warnings, connectorContext.Warnings...)
	}
	sort.Slice(result.Resources, func(i, j int) bool {
		return fmt.Sprint(result.Resources[i]["uri"]) < fmt.Sprint(result.Resources[j]["uri"])
	})
	sort.Slice(result.Prompts, func(i, j int) bool {
		return fmt.Sprint(result.Prompts[i]["name"]) < fmt.Sprint(result.Prompts[j]["name"])
	})
	sort.Slice(result.Warnings, func(i, j int) bool {
		if result.Warnings[i].ConnectorID == result.Warnings[j].ConnectorID {
			return result.Warnings[i].Capability < result.Warnings[j].Capability
		}
		return result.Warnings[i].ConnectorID < result.Warnings[j].ConnectorID
	})
	return result
}

func listRemoteMCPConnectorContext(ctx context.Context, connector remoteMCPContextConnector) RemoteMCPContext {
	result := RemoteMCPContext{Resources: []map[string]any{}, Prompts: []map[string]any{}}
	var resources []map[string]any
	var prompts []map[string]any
	var resourceErr, promptErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resources, resourceErr = connector.client.ListResources(ctx)
	}()
	go func() {
		defer wg.Done()
		prompts, promptErr = connector.client.ListPrompts(ctx)
	}()
	wg.Wait()
	if resourceErr == nil {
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
	} else if !isUnsupportedRemoteMethod(resourceErr) && !errors.Is(resourceErr, context.Canceled) {
		result.Warnings = append(result.Warnings, remoteMCPContextWarning(connector, "resources", resourceErr))
	}
	if promptErr == nil {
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
	} else if !isUnsupportedRemoteMethod(promptErr) && !errors.Is(promptErr, context.Canceled) {
		result.Warnings = append(result.Warnings, remoteMCPContextWarning(connector, "prompts", promptErr))
	}
	return result
}

func remoteMCPContextWarning(connector remoteMCPContextConnector, capability string, err error) RemoteMCPContextWarning {
	message := "The connected server could not provide this MCP capability."
	var rpcErr *remoteRPCError
	var statusErr *httpStatusError
	switch {
	case errors.As(err, &rpcErr):
		message = fmt.Sprintf("The connected server returned MCP error code %d.", rpcErr.Code)
	case errors.As(err, &statusErr):
		message = fmt.Sprintf("The connected server returned HTTP status %d.", statusErr.StatusCode)
	case errors.Is(err, context.DeadlineExceeded):
		message = "The connected server did not respond before the request timed out."
	}
	return RemoteMCPContextWarning{
		ConnectorID:   connector.app.ID,
		ConnectorName: connector.app.Name,
		Capability:    capability,
		Message:       message,
	}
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
