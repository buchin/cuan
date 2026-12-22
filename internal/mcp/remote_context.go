package mcp

import (
	"context"
	"encoding/base64"
	"encoding/hex"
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

type RemoteMCPContextKind string

const (
	RemoteMCPAllContext        RemoteMCPContextKind = ""
	RemoteMCPResources         RemoteMCPContextKind = "resources"
	RemoteMCPResourceTemplates RemoteMCPContextKind = "resourceTemplates"
	RemoteMCPPrompts           RemoteMCPContextKind = "prompts"
)

func (kind RemoteMCPContextKind) Valid() bool {
	switch kind {
	case RemoteMCPAllContext, RemoteMCPResources, RemoteMCPResourceTemplates, RemoteMCPPrompts:
		return true
	default:
		return false
	}
}

// RemoteMCPContext groups MCP resources, resource templates and prompts from the remote
// connectors currently available to an agent in a project.
type RemoteMCPContext struct {
	Resources         []map[string]any          `json:"resources"`
	ResourceTemplates []map[string]any          `json:"resourceTemplates"`
	Prompts           []map[string]any          `json:"prompts"`
	Warnings          []RemoteMCPContextWarning `json:"warnings,omitempty"`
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

// ListRemoteMCPContextForAgentInProject lists context only from
// connectors enabled for the agent and visible to the current project. MCP
// servers that do not implement one of these optional features are skipped.
func (r *Registry) ListRemoteMCPContextForAgentInProject(ctx context.Context, agentID, projectID string, kind RemoteMCPContextKind) RemoteMCPContext {
	connectors := r.remoteMCPContextConnectors(agentID, projectID)
	result := RemoteMCPContext{Resources: []map[string]any{}, ResourceTemplates: []map[string]any{}, Prompts: []map[string]any{}}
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
			perConnector[i] = listRemoteMCPConnectorContext(connectorCtx, connector, kind)
		}(i, connector)
	}
	wg.Wait()
	for _, connectorContext := range perConnector {
		result.Resources = append(result.Resources, connectorContext.Resources...)
		result.ResourceTemplates = append(result.ResourceTemplates, connectorContext.ResourceTemplates...)
		result.Prompts = append(result.Prompts, connectorContext.Prompts...)
		result.Warnings = append(result.Warnings, connectorContext.Warnings...)
	}
	sort.Slice(result.Resources, func(i, j int) bool {
		return fmt.Sprint(result.Resources[i]["uri"]) < fmt.Sprint(result.Resources[j]["uri"])
	})
	sort.Slice(result.ResourceTemplates, func(i, j int) bool {
		return fmt.Sprint(result.ResourceTemplates[i]["uriTemplate"]) < fmt.Sprint(result.ResourceTemplates[j]["uriTemplate"])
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

func listRemoteMCPConnectorContext(ctx context.Context, connector remoteMCPContextConnector, kind RemoteMCPContextKind) RemoteMCPContext {
	var result RemoteMCPContext
	var resources []map[string]any
	var templates []map[string]any
	var prompts []map[string]any
	var resourceErr, templateErr, promptErr error
	var wg sync.WaitGroup
	if kind == RemoteMCPAllContext || kind == RemoteMCPResources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resources, resourceErr = connector.client.ListResources(ctx)
		}()
	}
	if kind == RemoteMCPAllContext || kind == RemoteMCPResourceTemplates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			templates, templateErr = connector.client.ListResourceTemplates(ctx)
		}()
	}
	if kind == RemoteMCPAllContext || kind == RemoteMCPPrompts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prompts, promptErr = connector.client.ListPrompts(ctx)
		}()
	}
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
	if templateErr == nil {
		for _, template := range templates {
			remoteTemplate, _ := template["uriTemplate"].(string)
			if strings.TrimSpace(remoteTemplate) == "" {
				continue
			}
			copy := cloneJSONMap(template)
			copy["uriTemplate"] = encodeRemoteResourceTemplate(connector.app.ID, remoteTemplate)
			meta, _ := copy["_meta"].(map[string]any)
			meta = cloneJSONMap(meta)
			meta["cuanRemoteMCP"] = map[string]any{"connectorId": connector.app.ID, "connectorName": connector.app.Name, "remoteUriTemplate": remoteTemplate}
			copy["_meta"] = meta
			result.ResourceTemplates = append(result.ResourceTemplates, copy)
		}
	} else if !isUnsupportedRemoteMethod(templateErr) && !errors.Is(templateErr, context.Canceled) {
		result.Warnings = append(result.Warnings, remoteMCPContextWarning(connector, "resourceTemplates", templateErr))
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
	result, err := connector.client.ReadResource(ctx, remoteURI)
	if err != nil {
		return nil, err
	}
	contents, _ := result["contents"].([]any)
	for _, entry := range contents {
		content, _ := entry.(map[string]any)
		contentURI, _ := content["uri"].(string)
		if contentURI == remoteURI {
			content["uri"] = strings.TrimSpace(uri)
		} else if strings.TrimSpace(contentURI) != "" {
			content["uri"] = encodeRemoteResourceURI(connectorID, contentURI)
		}
	}
	return result, nil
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

// Keep the URI template expressions visible so an MCP client can expand them.
// The connector identifier occupies the fixed authority, outside the template.
func encodeRemoteResourceTemplate(connectorID, template string) string {
	return remoteResourceScheme + "://" + hex.EncodeToString([]byte(connectorID)) + "/" + template
}

func decodeRemoteResourceURI(uri string) (string, string, error) {
	uri = strings.TrimSpace(uri)
	if namespaced, ok := strings.CutPrefix(uri, remoteResourceScheme+"://"); ok {
		if authority, remoteURI, ok := strings.Cut(namespaced, "/"); ok {
			connectorID, err := hex.DecodeString(authority)
			parsed, parseErr := url.Parse(remoteURI)
			if err != nil || strings.TrimSpace(string(connectorID)) == "" || parseErr != nil || !parsed.IsAbs() || strings.ContainsAny(remoteURI, "{}") {
				return "", "", errors.New("invalid expanded Cuan remote MCP resource URI")
			}
			return string(connectorID), remoteURI, nil
		}
	}
	parsed, err := url.Parse(uri)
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
