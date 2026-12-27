package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type mcpTaskPollResponse struct {
	Status         string          `json:"status"`
	StatusMessage  string          `json:"statusMessage"`
	PollIntervalMS int64           `json:"pollIntervalMs"`
	InputRequests  map[string]any  `json:"inputRequests"`
	Result         json.RawMessage `json:"result"`
	Error          map[string]any  `json:"error"`
}

func retryableMCPTaskReadError(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusRequestTimeout ||
			statusErr.StatusCode == http.StatusTooEarly ||
			statusErr.StatusCode == http.StatusTooManyRequests ||
			(statusErr.StatusCode >= http.StatusInternalServerError && statusErr.StatusCode <= 599)
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

func mcpTaskReadRetryDelay(attempt int) time.Duration {
	delay := 250 * time.Millisecond
	for i := 0; i < attempt && delay < 5*time.Second; i++ {
		delay *= 2
	}
	if delay > 5*time.Second {
		return 5 * time.Second
	}
	return delay
}

func (c *Client) pollMCPTask(ctx context.Context, taskID string, pollIntervalMS int64) (*ToolCallResponse, error) {
	readRetryAttempt := 0
	for {
		if pollIntervalMS <= 0 {
			pollIntervalMS = 1000
		}
		maxIntervalMS := int64((time.Duration(1<<63 - 1)) / time.Millisecond)
		if pollIntervalMS > maxIntervalMS {
			c.cancelMCPTask(taskID)
			return nil, errors.New("MCP task suggested a polling interval that is too large")
		}
		timer := time.NewTimer(time.Duration(pollIntervalMS) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			if shouldCancelTask(ctx) {
				c.cancelMCPTask(taskID)
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
		rpcResp, err := c.callJSONRPC(ctx, "tasks/get", map[string]any{"taskId": taskID})
		if err != nil {
			if ctx.Err() != nil || !retryableMCPTaskReadError(err) {
				return nil, fmt.Errorf("MCP task status could not be read; the provider task may still be running: %w", err)
			}
			retryTimer := time.NewTimer(mcpTaskReadRetryDelay(readRetryAttempt))
			select {
			case <-ctx.Done():
				retryTimer.Stop()
				if shouldCancelTask(ctx) {
					c.cancelMCPTask(taskID)
				}
				return nil, ctx.Err()
			case <-retryTimer.C:
			}
			readRetryAttempt++
			continue
		}
		readRetryAttempt = 0
		var state mcpTaskPollResponse
		if err := json.Unmarshal(rpcResp.Result, &state); err != nil {
			c.cancelMCPTask(taskID)
			return nil, fmt.Errorf("failed to decode MCP task status: %w", err)
		}
		nextPollIntervalMS := state.PollIntervalMS
		if nextPollIntervalMS <= 0 {
			nextPollIntervalMS = pollIntervalMS
		}
		result, err := c.consumeMCPTaskState(ctx, taskID, state.Status, nextPollIntervalMS, state.InputRequests, state.Result, state.Error)
		if err != nil {
			if strings.EqualFold(strings.TrimSpace(state.Status), "working") || strings.EqualFold(strings.TrimSpace(state.Status), "input_required") {
				c.cancelMCPTask(taskID)
			}
			return nil, err
		}
		if result != nil {
			return result, err
		}
		pollIntervalMS = nextPollIntervalMS
	}
}

func taskPollIntervalOr(value, fallback int64) int64 {
	if value > 0 {
		return value
	}
	if fallback > 0 {
		return fallback
	}
	return 1000
}

// consumeMCPTaskState returns nil while a task is still working. An input
// request is returned to Cuan's existing encrypted Inbox continuation flow.
func (c *Client) consumeMCPTaskState(ctx context.Context, taskID, status string, pollIntervalMS int64, inputRequests map[string]any, rawResult json.RawMessage, rpcError map[string]any) (*ToolCallResponse, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working":
		return nil, nil
	case "input_required":
		if len(inputRequests) == 0 {
			return nil, errors.New("MCP task requires input but did not include any input requests")
		}
		return &ToolCallResponse{IsError: true, ResultType: "input_required", RequestState: mcpTaskRequestState(taskID, pollIntervalMS), InputRequests: inputRequests}, nil
	case "completed":
		if len(rawResult) == 0 {
			return nil, errors.New("MCP task completed without a result")
		}
		var result struct {
			Content           []ToolContent  `json:"content"`
			StructuredContent map[string]any `json:"structuredContent"`
			IsErrorCamel      bool           `json:"isError"`
			IsErrorSnake      bool           `json:"is_error"`
		}
		if err := json.Unmarshal(rawResult, &result); err != nil {
			return nil, fmt.Errorf("failed to decode completed MCP task result: %w", err)
		}
		return &ToolCallResponse{Content: result.Content, StructuredContent: result.StructuredContent, IsError: result.IsErrorCamel || result.IsErrorSnake, ResultType: "complete"}, nil
	case "failed":
		return nil, fmt.Errorf("MCP task failed: %s", mcpTaskErrorMessage(rpcError))
	case "cancelled":
		return nil, errors.New("MCP task was cancelled by its server")
	default:
		return nil, fmt.Errorf("MCP server returned unknown task status %q", status)
	}
}

// mcpTaskRequestState retains the server's polling guidance while a task waits
// for owner input. The request state is opaque to callers and is persisted by
// Cuan's continuation flow, so it is the right place to keep the interval with
// the provider task handle.
func mcpTaskRequestState(taskID string, pollIntervalMS int64) string {
	if pollIntervalMS <= 0 {
		pollIntervalMS = 1000
	}
	encodedTaskID := base64.RawURLEncoding.EncodeToString([]byte(taskID))
	return fmt.Sprintf("%sv1:%d:%s", mcpTaskRequestStatePrefix, pollIntervalMS, encodedTaskID)
}

func parseMCPTaskRequestState(requestState string) (string, int64, error) {
	if !strings.HasPrefix(requestState, mcpTaskRequestStatePrefix) {
		return "", 0, errors.New("MCP task continuation is invalid")
	}
	state := strings.TrimPrefix(requestState, mcpTaskRequestStatePrefix)
	if strings.HasPrefix(state, "v1:") {
		parts := strings.SplitN(strings.TrimPrefix(state, "v1:"), ":", 2)
		if len(parts) != 2 {
			return "", 0, errors.New("MCP task continuation is invalid")
		}
		pollIntervalMS, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || pollIntervalMS <= 0 {
			return "", 0, errors.New("MCP task continuation has an invalid polling interval")
		}
		taskID, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil || len(taskID) == 0 {
			return "", 0, errors.New("MCP task continuation is missing its task ID")
		}
		return string(taskID), pollIntervalMS, nil
	}
	// Continue to accept request states saved before the interval was retained.
	if state == "" {
		return "", 0, errors.New("MCP task continuation is missing its task ID")
	}
	return state, 1000, nil
}

func mcpTaskErrorMessage(rpcError map[string]any) string {
	if message, ok := rpcError["message"].(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	return "the server did not provide an error message"
}

func (c *Client) cancelMCPTask(taskID string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = c.callJSONRPC(ctx, "tasks/cancel", map[string]any{"taskId": taskID})
}
