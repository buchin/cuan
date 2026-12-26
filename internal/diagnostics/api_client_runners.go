package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// ListRunners queries registered runners and their heartbeat/status via GET /api/v1/runners.
func (c *CuanClient) ListRunners(ctx context.Context) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/runners", nil)
	if err != nil {
		return nil, fmt.Errorf("list runners: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list runners failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var parsed any
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal runners: %w", err)
	}
	if mapped, ok := parsed.(map[string]any); ok {
		return mapped, nil
	}
	if list, ok := parsed.([]any); ok {
		return map[string]any{"runners": list, "total": len(list)}, nil
	}
	return map[string]any{"runners": []any{}, "total": 0}, nil
}

// GetInstaboxStatus queries the Instabox runner lifecycle status via GET /api/v1/settings/instabox/runner.
// Never exposes API keys or secrets.
func (c *CuanClient) GetInstaboxStatus(ctx context.Context) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/settings/instabox/runner", nil)
	if err != nil {
		return nil, fmt.Errorf("get instabox status: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get instabox status failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal instabox status: %w", err)
	}
	return res, nil
}
