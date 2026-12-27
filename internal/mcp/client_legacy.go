package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

func (c *Client) baseEndpoint() string {
	return strings.TrimRight(strings.TrimSpace(c.cfg.BaseURL), "/")
}

func (c *Client) streamableEndpoint() string {
	c.sessionMu.Lock()
	resolved := c.resolvedEndpoint
	c.sessionMu.Unlock()
	if resolved != "" {
		return resolved
	}
	return c.baseEndpoint()
}

func (c *Client) isExplicitMCPEndpoint() bool {
	endpoint := c.streamableEndpoint()
	if parsed, err := url.Parse(endpoint); err == nil {
		p := strings.TrimRight(parsed.Path, "/")
		return strings.HasSuffix(p, "/mcp")
	}
	return strings.HasSuffix(endpoint, "/mcp")
}

func (c *Client) shouldFallbackToLegacy(err error) bool {
	if c.isExplicitMCPEndpoint() {
		return false
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed
	}
	return false
}

func (c *Client) discoverToolsLegacy(ctx context.Context) ([]ToolDefinition, error) {
	endpoint := c.streamableEndpoint() + "/mcp/tools"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare tool discovery request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, fmt.Errorf("prepare mcp authorization: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tool discovery failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcp server returned status %d", resp.StatusCode)
	}

	var payload struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("failed to decode mcp tools: %w", err)
	}

	return payload.Tools, nil
}

func (c *Client) executeToolLegacy(ctx context.Context, toolName string, args map[string]interface{}) (*ToolCallResponse, error) {
	endpoint := c.streamableEndpoint() + "/mcp/tools/call"
	bodyBytes, err := json.Marshal(map[string]interface{}{
		"name":      toolName,
		"arguments": args,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode tool call arguments: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare tool execution request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, fmt.Errorf("prepare mcp authorization: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp tool execution request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcp server returned error status %d", resp.StatusCode)
	}

	var callResp ToolCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&callResp); err != nil {
		return nil, fmt.Errorf("failed to decode tool execution response: %w", err)
	}

	return &callResp, nil
}

func readBodySnippet(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, mcpMaxErrBodyBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (c *Client) readBodySnippet(r io.Reader) string {
	snippet := readBodySnippet(r)
	secrets := make(map[string]struct{}, len(c.cfg.Headers)+len(c.cfg.Env)+2)
	addSecret := func(value string) {
		if value != "" {
			secrets[value] = struct{}{}
		}
	}
	addSecret(c.cfg.APIKey)
	for _, value := range c.cfg.Headers {
		addSecret(value)
	}
	for _, value := range c.cfg.Env {
		addSecret(value)
	}
	c.authMu.Lock()
	addSecret(c.oauthToken)
	c.authMu.Unlock()
	ordered := make([]string, 0, len(secrets))
	for value := range secrets {
		ordered = append(ordered, value)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, value := range ordered {
		snippet = strings.ReplaceAll(snippet, value, "[redacted]")
	}
	return snippet
}
