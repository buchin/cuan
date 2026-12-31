package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/taskcli"
)

func loadTaskSessionCapability() (taskcli.Capability, error) {
	capData, err := readTaskSessionCapability()
	if err != nil {
		return taskcli.Capability{}, err
	}
	u, err := url.Parse(capData.API)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") {
		return taskcli.Capability{}, fmt.Errorf("task capability requires a loopback API: %w", taskSessionOwnerWriteError())
	}
	return capData, nil
}

func readTaskSessionCapability() (taskcli.Capability, error) {
	var raw []byte
	if inline := strings.TrimSpace(os.Getenv("CUAN_TASK_CAPABILITY_JSON")); inline != "" {
		raw = []byte(inline)
	} else {
		path := strings.TrimSpace(os.Getenv("CUAN_TASK_CAPABILITY_FILE"))
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return taskcli.Capability{}, fmt.Errorf("task capability is unavailable or not private: %w", taskSessionOwnerWriteError())
		}
		raw, err = os.ReadFile(path)
		if err != nil {
			return taskcli.Capability{}, fmt.Errorf("cannot read task capability: %w", taskSessionOwnerWriteError())
		}
	}
	var capData taskcli.Capability
	if err := json.Unmarshal(raw, &capData); err != nil || capData.Token == "" || capData.TaskID == "" {
		return taskcli.Capability{}, fmt.Errorf("invalid task capability: %w", taskSessionOwnerWriteError())
	}
	return capData, nil
}

func doTaskSessionCapabilityRequest(ctx context.Context, capData taskcli.Capability, method, subPath string, body any) (int, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}
	endpoint := strings.TrimRight(capData.API, "/") + subPath
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+capData.Token)

	client := &http.Client{Timeout: 65 * time.Second}
	if method == http.MethodPatch {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func reportTaskSessionBoundaryEvent(ctx context.Context, code, tool string) {
	ev := task.PlatformBoundaryEvent{Code: code, Tool: strings.TrimSpace(tool)}
	if !ev.Valid() {
		return
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return
	}
	eventCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _, _ = doTaskSessionCapabilityRequest(eventCtx, capData, http.MethodPost, "/events/boundary", ev)
}

func doTaskSessionChatRequest(ctx context.Context, capData taskcli.Capability, method, subPath string, body any) (int, []byte, error) {
	return doTaskSessionCapabilityRequest(ctx, capData, method, "/chat"+subPath, body)
}

func discoverTaskSessionRemoteMCPTools(ctx context.Context) (mcp.RemoteMCPToolDiscovery, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return mcp.RemoteMCPToolDiscovery{}, err
	}
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodGet, "/mcp/remote-tools", nil)
	if err != nil {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("list task session remote mcp tools: %w", err)
	}
	if status < 200 || status >= 300 {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("list task session remote mcp tools failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var payload mcp.RemoteMCPToolDiscovery
	if err := json.Unmarshal(raw, &payload); err != nil {
		return mcp.RemoteMCPToolDiscovery{}, fmt.Errorf("unmarshal task session remote mcp tools: %w", err)
	}
	return payload, nil
}

func listTaskSessionRemoteMCPContext(ctx context.Context, kind mcp.RemoteMCPContextKind) (mcp.RemoteMCPContext, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return mcp.RemoteMCPContext{}, err
	}
	path := "/mcp/remote-context"
	if kind != mcp.RemoteMCPAllContext {
		path += "?" + url.Values{"kind": {string(kind)}}.Encode()
	}
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodGet, path, nil)
	if err != nil {
		return mcp.RemoteMCPContext{}, fmt.Errorf("list task session remote mcp context: %w", err)
	}
	if status < 200 || status >= 300 {
		return mcp.RemoteMCPContext{}, fmt.Errorf("list task session remote mcp context failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var result mcp.RemoteMCPContext
	if err := json.Unmarshal(raw, &result); err != nil {
		return mcp.RemoteMCPContext{}, fmt.Errorf("unmarshal task session remote mcp context: %w", err)
	}
	return result, nil
}

func readTaskSessionRemoteMCPResource(ctx context.Context, uri string) (map[string]any, error) {
	return taskSessionRemoteMCPContextCall(ctx, "/mcp/remote-context/resources/read", map[string]any{"uri": uri})
}

func getTaskSessionRemoteMCPPrompt(ctx context.Context, name string, arguments map[string]any) (map[string]any, error) {
	return taskSessionRemoteMCPContextCall(ctx, "/mcp/remote-context/prompts/get", map[string]any{"name": name, "arguments": arguments})
}

func taskSessionRemoteMCPContextCall(ctx context.Context, path string, payload map[string]any) (map[string]any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodPost, path, payload)
	if err != nil {
		return nil, fmt.Errorf("task session remote mcp context request: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("task session remote mcp context request failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("unmarshal task session remote mcp context result: %w", err)
	}
	return result, nil
}

func executeTaskSessionRemoteMCPTool(ctx context.Context, name string, args map[string]any, requestState string, inputResponses map[string]any) (*mcp.ToolCallResponse, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"name":      name,
		"arguments": args,
	}
	if invocationID := remoteMCPInvocationID(ctx); invocationID != "" {
		payload["invocation_id"] = invocationID
	}
	if strings.TrimSpace(requestState) != "" {
		payload["request_state"] = requestState
	}
	if len(inputResponses) > 0 {
		payload["input_responses"] = inputResponses
	}
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodPost, "/mcp/remote-tools/call", payload)
	if err != nil {
		return nil, fmt.Errorf("execute task session remote mcp tool: %w", err)
	}
	if status == http.StatusNotFound {
		return nil, errRemoteMCPToolNotFound
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("execute remote mcp tool failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var callResp mcp.ToolCallResponse
	if err := json.Unmarshal(raw, &callResp); err != nil {
		return nil, fmt.Errorf("unmarshal remote mcp tool response: %w", err)
	}
	return &callResp, nil
}

func searchTaskResources(ctx context.Context, query, category string) (map[string]any, error) {
	if !boundTaskSession() {
		return nil, errors.New("resource broker is available only in a bound task session")
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	values := url.Values{}
	if strings.TrimSpace(query) != "" {
		values.Set("q", strings.TrimSpace(query))
	}
	if strings.TrimSpace(category) != "" {
		values.Set("category", strings.TrimSpace(category))
	}
	path := "/resources/search"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return taskResourceRequest(ctx, capData, http.MethodGet, path, nil)
}

func readTaskResource(ctx context.Context, id string) (map[string]any, error) {
	if !boundTaskSession() {
		return nil, errors.New("resource broker is available only in a bound task session")
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	return taskResourceRequest(ctx, capData, http.MethodPost, "/resources/read", map[string]any{"id": id})
}

func invokeTaskResource(ctx context.Context, name, invocationID string, arguments map[string]any) (map[string]any, error) {
	if !boundTaskSession() {
		return nil, errors.New("resource broker is available only in a bound task session")
	}
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	return taskResourceRequest(ctx, capData, http.MethodPost, "/resources/invoke", map[string]any{"name": name, "invocation_id": invocationID, "arguments": arguments})
}

func taskResourceRequest(ctx context.Context, capData taskcli.Capability, method, path string, payload any) (map[string]any, error) {
	status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, method, path, payload)
	if err != nil {
		return nil, fmt.Errorf("task resource broker request: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("task resource broker request failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("unmarshal task resource broker result: %w", err)
	}
	return result, nil
}

func createTaskSessionConversation(ctx context.Context, agentID, projectID, title string) (any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	agentID = NormalizeAgentAlias(agentID)
	if projectID == "" {
		projectID = "default"
	}
	requestID := db.GenerateUUID()
	payload := map[string]string{
		"agent_id":   agentID,
		"request_id": requestID,
		"project_id": projectID,
	}
	if title != "" && title != "New conversation" {
		payload["title"] = title
	}
	status, raw, err := doTaskSessionChatRequest(ctx, capData, http.MethodPost, "/conversations", payload)
	if err != nil {
		return nil, fmt.Errorf("create isolated test conversation: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("create isolated test conversation failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("unmarshal create conversation response: %w", err)
	}
	if roomID, _ := res["conversation_id"].(string); roomID != "" {
		res["room_id"] = roomID
	} else {
		res["room_id"] = requestID
	}
	return res, nil
}

func listTaskSessionConversations(ctx context.Context, projectID string, limit int) (any, error) {
	return listTaskSessionConversationsWithSearch(ctx, projectID, "", "", limit, 0)
}

// listTaskSessionConversationsWithSearch lists only the bound task's isolated
// test rooms (via its capability endpoint) and applies the same query/status
// filters to that isolated list. It never contacts the Owner API or host DB.
func listTaskSessionConversationsWithSearch(ctx context.Context, projectID, query, status string, limit, offset int) (any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	httpStatus, raw, err := doTaskSessionChatRequest(ctx, capData, http.MethodGet, "/conversations", nil)
	if err != nil {
		return nil, fmt.Errorf("list isolated test conversations: %w", err)
	}
	if httpStatus < 200 || httpStatus >= 300 {
		return nil, fmt.Errorf("list isolated test conversations failed (status %d): %s", httpStatus, strings.TrimSpace(string(raw)))
	}
	var data struct {
		Contacts []map[string]any `json:"contacts"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("unmarshal contacts: %w", err)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	filtered := []map[string]any{}
	for _, contact := range data.Contacts {
		convID, _ := contact["conversation_id"].(string)
		title, _ := contact["name"].(string)
		lastMessage, _ := contact["last_message"].(string)
		if needle != "" && !strings.Contains(strings.ToLower(title+" "+lastMessage), needle) {
			continue
		}
		workflow := "discussion"
		if resolved, _ := contact["resolved"].(bool); resolved {
			workflow = "done"
		} else if active, _ := contact["active_tasks"].(float64); active > 0 {
			workflow = "working"
		}
		if status != "" && status != "all" && workflow != status {
			continue
		}
		item := map[string]any{
			"id":                 convID,
			"conversation_id":    convID,
			"title":              contact["name"],
			"agent_id":           contact["agent_id"],
			"actor_type":         contact["actor_type"],
			"actor_handle":       contact["actor_handle"],
			"created_by_task_id": contact["created_by_task_id"],
			"last_message":       contact["last_message"],
			"updated_at":         contact["updated_at"],
			"workflow_status":    workflow,
			"resolved":           contact["resolved"],
			"task_count":         contact["task_count"],
			"active_tasks":       contact["active_tasks"],
			"done_tasks":         contact["done_tasks"],
		}
		if needle != "" {
			item["search_snippet"] = lastMessage
		}
		filtered = append(filtered, item)
	}
	totalCount := len(filtered)
	page := []map[string]any{}
	if offset < totalCount {
		end := offset + limit
		if end > totalCount {
			end = totalCount
		}
		page = filtered[offset:end]
	}
	res := map[string]any{
		"conversations": page,
		"total":         len(page),
		"total_count":   totalCount,
		"limit":         limit,
		"offset":        offset,
		"has_more":      offset+len(page) < totalCount,
	}
	if res["has_more"].(bool) {
		res["next_offset"] = offset + len(page)
	}
	return res, nil
}

func getTaskSessionMessages(ctx context.Context, roomID string, limit int) (any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	var subPath string
	if limit < 0 {
		subPath = fmt.Sprintf("/conversations/%s/messages?limit=all", url.PathEscape(roomID))
	} else {
		if limit == 0 {
			limit = 50
		} else if limit > 500 {
			limit = 500
		}
		subPath = fmt.Sprintf("/conversations/%s/messages?limit=%d", url.PathEscape(roomID), limit)
	}
	status, raw, err := doTaskSessionChatRequest(ctx, capData, http.MethodGet, subPath, nil)
	if err != nil {
		return nil, fmt.Errorf("get isolated test messages: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("get conversation messages failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var data struct {
		Messages []map[string]any `json:"messages"`
		Requests []map[string]any `json:"requests"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("unmarshal messages: %w", err)
	}
	if data.Messages == nil {
		data.Messages = []map[string]any{}
	}
	return map[string]any{"room_id": roomID, "messages": data.Messages, "total": len(data.Messages), "requests": data.Requests}, nil
}

func sendTaskSessionMessage(ctx context.Context, roomID, message string, waitForReply bool, waitSeconds int) (any, error) {
	capData, err := loadTaskSessionCapability()
	if err != nil {
		return nil, err
	}
	sentTime := time.Now().UTC()
	payload := map[string]string{
		"message":    message,
		"request_id": db.GenerateUUID(),
	}
	subPath := fmt.Sprintf("/conversations/%s/messages", url.PathEscape(roomID))
	status, raw, err := doTaskSessionChatRequest(ctx, capData, http.MethodPost, subPath, payload)
	if err != nil {
		return nil, fmt.Errorf("send isolated test message: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("send message failed (status %d): %s", status, strings.TrimSpace(string(raw)))
	}
	var sendRes map[string]any
	_ = json.Unmarshal(raw, &sendRes)
	if sendRes == nil {
		sendRes = map[string]any{"status": "sent", "room_id": roomID}
	}
	if !waitForReply {
		return sendRes, nil
	}
	if waitSeconds <= 0 {
		waitSeconds = 30
	}
	if waitSeconds > 120 {
		waitSeconds = 120
	}
	deadline := time.Now().Add(time.Duration(waitSeconds) * time.Second)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	pollPath := fmt.Sprintf("/conversations/%s/messages?limit=10", url.PathEscape(roomID))
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			if time.Now().After(deadline) {
				return map[string]any{
					"send_result": sendRes,
					"warning":     fmt.Sprintf("Sent message, but waiting for agent reply timed out after %ds", waitSeconds),
					"status":      "sent_waiting_timed_out",
				}, nil
			}
			pStatus, pRaw, pErr := doTaskSessionChatRequest(ctx, capData, http.MethodGet, pollPath, nil)
			if pErr != nil || pStatus < 200 || pStatus >= 300 {
				continue
			}
			var data struct {
				Messages []map[string]any `json:"messages"`
			}
			if json.Unmarshal(pRaw, &data) != nil {
				continue
			}
			for i := len(data.Messages) - 1; i >= 0; i-- {
				msg := data.Messages[i]
				authorType, _ := msg["author_type"].(string)
				if authorType != "agent" {
					continue
				}
				createdAtStr, _ := msg["created_at"].(string)
				createdAt, err := time.Parse(time.RFC3339Nano, createdAtStr)
				if err != nil {
					createdAt, err = time.Parse(time.RFC3339, createdAtStr)
				}
				if err == nil && createdAt.After(sentTime.Add(-2*time.Second)) {
					replyContent, _ := msg["content"].(string)
					if replyContent == "" {
						replyContent, _ = msg["message"].(string)
					}
					return map[string]any{
						"status":     "replied",
						"room_id":    roomID,
						"reply":      replyContent,
						"agent_name": msg["author_name"],
						"agent_id":   msg["author_id"],
						"message_id": msg["uuid"],
						"created_at": msg["created_at"],
					}, nil
				}
			}
		}
	}
}
