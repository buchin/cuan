package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (c *Client) ensureSSEConnected(ctx context.Context) error {
	c.sseMu.Lock()
	if c.ssePostEndpoint != "" && c.sseClosed != nil {
		select {
		case <-c.sseClosed:
			// Stream closed; reconnect below.
		default:
			c.sseMu.Unlock()
			return nil
		}
	}
	c.sseMu.Unlock()

	sseHTTPClient := &http.Client{
		Transport: c.httpClient.Transport,
		Timeout:   0,
	}

	streamCtx, cancel := context.WithCancel(context.Background())

	sseURL := c.baseEndpoint()
	resp, usedURL, err := c.openSSEStream(ctx, streamCtx, sseHTTPClient, sseURL)
	if err != nil {
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed) {
			if parsed, pErr := url.Parse(sseURL); pErr == nil && !strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/sse") {
				if retryResp, retryURL, retryErr := c.openSSEStream(ctx, streamCtx, sseHTTPClient, sseURL+"/sse"); retryErr == nil {
					resp, usedURL, err = retryResp, retryURL, nil
				}
			}
		}
	}
	if err != nil {
		cancel()
		return err
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	endpointCh := make(chan string, 1)
	errCh := make(chan error, 1)
	closedCh := make(chan struct{})

	go func() {
		defer resp.Body.Close()
		defer close(closedCh)
		defer func() {
			c.sseMu.Lock()
			c.ssePostEndpoint = ""
			c.sseMu.Unlock()
			c.sessionMu.Lock()
			c.initialized = false
			c.sessionMu.Unlock()
		}()

		var eventType string
		var dataLines []string
		sentEndpoint := false

		flush := func() {
			if len(dataLines) == 0 {
				eventType = ""
				return
			}
			raw := strings.TrimSpace(strings.Join(dataLines, "\n"))
			dataLines = nil
			ev := strings.ToLower(strings.TrimSpace(eventType))
			eventType = ""

			if ev == "endpoint" {
				if !sentEndpoint {
					sentEndpoint = true
					endpointCh <- raw
				}
				return
			}
			if raw == "" || raw == "[DONE]" {
				return
			}
			var rpcResp jsonRPCResponse
			if uErr := json.Unmarshal([]byte(raw), &rpcResp); uErr != nil {
				return
			}
			if idNum, ok := parseRPCID(rpcResp.ID); ok {
				c.sseMu.Lock()
				ch, exists := c.ssePending[idNum]
				c.sseMu.Unlock()
				if exists {
					select {
					case ch <- sseRPCResult{resp: &rpcResp}:
					default:
					}
				}
			}
		}

		for {
			select {
			case <-streamCtx.Done():
				return
			default:
			}
			if !scanner.Scan() {
				flush()
				if !sentEndpoint {
					if sErr := scanner.Err(); sErr != nil {
						errCh <- fmt.Errorf("mcp sse stream error: %w", sErr)
					} else {
						errCh <- errors.New("mcp sse stream closed before endpoint event")
					}
				}
				return
			}
			line := strings.TrimRight(scanner.Text(), "\r")
			if line == "" {
				flush()
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "event:") {
				eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data := strings.TrimPrefix(line, "data:")
				data = strings.TrimPrefix(data, " ")
				dataLines = append(dataLines, data)
			}
		}
	}()

	select {
	case rawEndpoint := <-endpointCh:
		resolved, rErr := resolveSSEEndpoint(usedURL, rawEndpoint, c.cfg.AllowPrivateNetwork)
		if rErr != nil {
			cancel()
			return rErr
		}
		c.sseMu.Lock()
		if c.sseCancel != nil {
			c.sseCancel()
		}
		c.ssePostEndpoint = resolved
		c.sseCancel = cancel
		c.sseClosed = closedCh
		c.sseMu.Unlock()
		return nil
	case streamErr := <-errCh:
		cancel()
		return streamErr
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (c *Client) openSSEStream(handshakeCtx, streamCtx context.Context, hc *http.Client, targetURL string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("failed to prepare mcp sse request: %w", err)
	}
	if err := c.setHeaders(req); err != nil {
		return nil, "", fmt.Errorf("prepare mcp authorization: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	// Bound initial handshake by handshakeCtx without cancelling the long-lived body.
	type doRes struct {
		resp *http.Response
		err  error
	}
	ch := make(chan doRes, 1)
	go func() {
		r, e := hc.Do(req)
		ch <- doRes{resp: r, err: e}
	}()

	var resp *http.Response
	select {
	case res := <-ch:
		if res.err != nil {
			return nil, "", fmt.Errorf("mcp sse connect failed: %w", res.err)
		}
		resp = res.resp
	case <-handshakeCtx.Done():
		return nil, "", handshakeCtx.Err()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := c.readBodySnippet(resp.Body)
		resp.Body.Close()
		return nil, "", &httpStatusError{StatusCode: resp.StatusCode, Body: snippet}
	}
	return resp, targetURL, nil
}

func (c *Client) closeSSE() {
	c.sseMu.Lock()
	cancel := c.sseCancel
	c.sseCancel = nil
	c.ssePostEndpoint = ""
	c.sseMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func resolveSSEEndpoint(baseRaw, endpointRaw string, allowPrivate bool) (string, error) {
	baseURL, err := url.Parse(baseRaw)
	if err != nil {
		return "", fmt.Errorf("invalid sse base url: %w", err)
	}
	relURL, err := url.Parse(strings.TrimSpace(endpointRaw))
	if err != nil || strings.TrimSpace(endpointRaw) == "" {
		return "", errors.New("invalid sse endpoint event url")
	}
	resolved := baseURL.ResolveReference(relURL)
	if err := ValidateRemoteMCPURL(resolved.String(), allowPrivate); err != nil {
		return "", fmt.Errorf("unsafe sse endpoint url: %w", err)
	}
	return resolved.String(), nil
}

func parseRPCID(rawID json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(rawID))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	if idNum, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return idNum, true
	}
	var idStr string
	if err := json.Unmarshal(rawID, &idStr); err == nil {
		if idNum, err := strconv.ParseInt(idStr, 10, 64); err == nil {
			return idNum, true
		}
	}
	return 0, false
}
