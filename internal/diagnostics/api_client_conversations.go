package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/buchin/cuan/internal/db"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (c *CuanClient) CreateConversation(ctx context.Context, agentID, projectID, title string) (map[string]any, error) {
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

	resp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/chat/conversations", payload)
	if err != nil {
		return nil, fmt.Errorf("create conversation: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create conversation failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return nil, fmt.Errorf("unmarshal create conversation response: %w", err)
	}

	// Ensure standard fields are populated
	roomID, _ := res["conversation_id"].(string)
	if roomID == "" {
		roomID = requestID
	}
	res["room_id"] = roomID
	res["agent_id"] = agentID
	res["project_id"] = projectID
	if title != "" && title != "New conversation" {
		res["title"] = title
	}
	if agName, _ := res["agent_name"].(string); strings.TrimSpace(agName) == "" {
		res["agent_name"] = c.resolveAgentName(ctx, agentID)
	}

	return res, nil
}

// GetAgent retrieves agent details by ID.
func (c *CuanClient) GetAgent(ctx context.Context, id string) (map[string]any, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/agents/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, fmt.Errorf("get agent: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get agent failed (status %d)", resp.StatusCode)
	}

	var res map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("unmarshal get agent response: %w", err)
	}
	return res, nil
}

// SendMessage sends a user message to an inbox conversation room.
func (c *CuanClient) SendMessage(ctx context.Context, roomID, message string) (map[string]any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, fmt.Errorf("message is required")
	}

	requestID := db.GenerateUUID()
	payload := map[string]string{
		"message":    message,
		"request_id": requestID,
	}

	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/messages", url.PathEscape(roomID))
	resp, err := c.doRequest(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("send message failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var res map[string]any
	_ = json.Unmarshal(bodyBytes, &res)
	if res == nil {
		res = map[string]any{
			"status":  "sent",
			"room_id": roomID,
		}
	}
	return res, nil
}

// WaitForReply polls for the assistant's reply in the specified conversation.
func (c *CuanClient) WaitForReply(ctx context.Context, roomID string, sentTime time.Time, timeout time.Duration) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	endpoint := fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=10", url.PathEscape(roomID))

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("timeout waiting for agent reply after %v", timeout)
			}

			resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				continue
			}

			bodyBytes, _ := io.ReadAll(resp.Body)
			resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				continue
			}

			var data struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(bodyBytes, &data); err != nil {
				continue
			}

			// Find assistant message created after sentTime
			for i := len(data.Messages) - 1; i >= 0; i-- {
				msg := data.Messages[i]
				authorType, _ := msg["author_type"].(string)
				if authorType == "agent" || authorType == "assistant" {
					createdAtStr, _ := msg["created_at"].(string)
					msgTime, err := time.Parse(time.RFC3339Nano, createdAtStr)
					if err != nil {
						msgTime, _ = time.Parse(time.RFC3339, createdAtStr)
					}

					// If msg was created around or after sentTime (with 2s clock skew margin)
					if msgTime.IsZero() || msgTime.Add(2*time.Second).After(sentTime) {
						return msg, nil
					}
				}
			}
		}
	}
}

// GetConversationMessages retrieves recent messages from a conversation room.
func (c *CuanClient) GetConversationMessages(ctx context.Context, roomID string, limit int) ([]map[string]any, error) {
	snapshot, err := c.GetConversationSnapshot(ctx, roomID, limit)
	if err != nil {
		return nil, err
	}
	return snapshot["messages"].([]map[string]any), nil
}

func (c *CuanClient) GetConversationSnapshot(ctx context.Context, roomID string, limit int, beforeID ...string) (map[string]any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}

	var endpoint string
	if limit < 0 {
		endpoint = fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=all", url.PathEscape(roomID))
	} else {
		if limit == 0 {
			limit = 50
		} else if limit > 50 {
			limit = 50
		}
		endpoint = fmt.Sprintf("/api/v1/chat/conversations/%s/messages?limit=%d", url.PathEscape(roomID), limit)
	}
	if len(beforeID) > 0 && strings.TrimSpace(beforeID[0]) != "" {
		endpoint += "&before_id=" + url.QueryEscape(strings.TrimSpace(beforeID[0]))
	}
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint+"&redact_customer_credentials=1", nil)
	if err != nil {
		return nil, fmt.Errorf("get conversation messages: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("get conversation messages failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Messages      []map[string]any `json:"messages"`
		Requests      []map[string]any `json:"requests"`
		Tasks         []map[string]any `json:"tasks"`
		TaskCount     int              `json:"task_count"`
		ActiveTasks   int              `json:"active_tasks"`
		ReviewTasks   int              `json:"review_tasks"`
		QueuedTasks   int              `json:"queued_tasks"`
		DoneTasks     int              `json:"done_tasks"`
		FailedTasks   int              `json:"failed_tasks"`
		CanceledTasks int              `json:"canceled_tasks"`
		HasMore       bool             `json:"has_more"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal messages: %w", err)
	}

	if data.Messages == nil {
		data.Messages = []map[string]any{}
	}
	compactTasks, moreTasks := compactInboxTaskSummaries(data.Tasks)
	compactRequests, moreRequests := compactInboxRequestSummaries(data.Requests)
	data.Tasks = compactTasks
	data.Requests = compactRequests
	res := map[string]any{
		"room_id":           roomID,
		"messages":          data.Messages,
		"total":             len(data.Messages),
		"requests":          data.Requests,
		"task_count":        data.TaskCount,
		"active_tasks":      data.ActiveTasks,
		"review_tasks":      data.ReviewTasks,
		"queued_tasks":      data.QueuedTasks,
		"done_tasks":        data.DoneTasks,
		"failed_tasks":      data.FailedTasks,
		"canceled_tasks":    data.CanceledTasks,
		"has_more":          data.HasMore,
		"tasks_has_more":    moreTasks,
		"requests_has_more": moreRequests,
	}
	if data.Tasks != nil {
		res["tasks"] = data.Tasks
	}
	return res, nil
}

const (
	conversationTaskSummaryLimit    = 12
	conversationRequestSummaryLimit = 12
)

func compactInboxTaskSummaries(tasks []map[string]any) ([]map[string]any, bool) {
	active := make([]map[string]any, 0, len(tasks))
	other := make([]map[string]any, 0, len(tasks))
	for _, item := range tasks {
		if item == nil {
			continue
		}
		status, _ := item["status"].(string)
		switch status {
		case "queued", "todo", "doing", "in_progress", "working", "review", "blocked":
			active = append(active, item)
		default:
			other = append(other, item)
		}
	}
	ordered := append(active, other...)
	more := len(ordered) > conversationTaskSummaryLimit
	if len(ordered) > conversationTaskSummaryLimit {
		ordered = ordered[:conversationTaskSummaryLimit]
	}

	compact := make([]map[string]any, 0, len(ordered))
	for i, item := range ordered {
		row := make(map[string]any, 12)
		for _, key := range []string{
			"id", "title", "status", "execution_category", "summary", "latest_progress",
			"created_at", "updated_at", "completed_at", "source_room_id", "publication_status",
		} {
			if value, ok := item[key]; ok && value != nil {
				row[key] = value
			}
		}
		if note, ok := item["complete_note"].(string); ok && strings.TrimSpace(note) != "" {
			limit := 350
			if i < len(active) {
				limit = 1800
			}
			row["complete_note"] = truncateConversationText(note, limit)
		}
		if attempt, ok := item["latest_attempt"].(map[string]any); ok {
			latest := make(map[string]any, 6)
			for _, key := range []string{"id", "status", "created_at", "started_at", "finished_at", "exit_code"} {
				if value, exists := attempt[key]; exists && value != nil {
					latest[key] = value
				}
			}
			row["latest_attempt"] = latest
		}
		compact = append(compact, row)
	}
	return compact, more
}

func compactInboxRequestSummaries(requests []map[string]any) ([]map[string]any, bool) {
	more := len(requests) > conversationRequestSummaryLimit
	if more {
		requests = requests[len(requests)-conversationRequestSummaryLimit:]
	}
	compact := make([]map[string]any, 0, len(requests))
	for _, item := range requests {
		if item == nil {
			continue
		}
		row := make(map[string]any, 12)
		for _, key := range []string{"request_id", "message_id", "reply_id", "created_at", "state", "recovery_action", "queue_reason", "step_count", "steps_truncated"} {
			if value, ok := item[key]; ok && value != nil {
				row[key] = value
			}
		}
		if safeError, ok := item["safe_error"].(string); ok && safeError != "" {
			row["safe_error"] = truncateConversationText(safeError, 700)
		}
		if steps, ok := item["steps"].([]any); ok {
			if len(steps) > 6 {
				steps = steps[len(steps)-6:]
				row["steps_truncated"] = true
			}
			trimmed := make([]map[string]any, 0, len(steps))
			for _, raw := range steps {
				step, ok := raw.(map[string]any)
				if !ok || step == nil {
					continue
				}
				entry := make(map[string]any, 4)
				for _, key := range []string{"seq", "at", "kind"} {
					if value, exists := step[key]; exists && value != nil {
						entry[key] = value
					}
				}
				if text, ok := step["text"].(string); ok && text != "" {
					entry["text"] = truncateConversationText(text, 450)
				}
				trimmed = append(trimmed, entry)
			}
			row["steps"] = trimmed
		}
		compact = append(compact, row)
	}
	return compact, more
}

func truncateConversationText(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "… [truncated]"
}

// ReadInboxAttachment downloads an attachment only after confirming that the
// exact message in the requested conversation references it. The server API
// remains the authority for Owner access; callers cannot use this method to
// fetch an arbitrary attachment ID from another conversation.
func (c *CuanClient) ReadInboxAttachment(ctx context.Context, roomID, messageID, attachmentID string) (string, string, []byte, error) {
	roomID, messageID, attachmentID = strings.TrimSpace(roomID), strings.TrimSpace(messageID), strings.TrimSpace(attachmentID)
	if roomID == "" || messageID == "" || attachmentID == "" {
		return "", "", nil, fmt.Errorf("room_id, message_id, and attachment_id are required")
	}
	snapshot, err := c.GetConversationSnapshot(ctx, roomID, -1)
	if err != nil {
		return "", "", nil, err
	}
	messages, _ := snapshot["messages"].([]map[string]any)
	var name, mimeType string
	found := false
	for _, message := range messages {
		id := fmt.Sprint(message["id"])
		uuid, _ := message["uuid"].(string)
		if id != messageID && uuid != messageID {
			continue
		}
		attachments, _ := message["attachments"].([]any)
		for _, raw := range attachments {
			attachment, _ := raw.(map[string]any)
			id := fmt.Sprint(attachment["id"])
			if id != attachmentID {
				continue
			}
			name, _ = attachment["name"].(string)
			mimeType, _ = attachment["type"].(string)
			found = true
			break
		}
		break
	}
	if !found {
		return "", "", nil, fmt.Errorf("attachment is not referenced by that message in this conversation")
	}
	response, err := c.doRequest(ctx, http.MethodGet, "/api/v1/chat/attachments/"+url.PathEscape(attachmentID), nil)
	if err != nil {
		return "", "", nil, fmt.Errorf("download inbox attachment: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", "", nil, fmt.Errorf("download inbox attachment failed (status %d)", response.StatusCode)
	}
	const maxAttachmentBytes = 10 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAttachmentBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxAttachmentBytes {
		return "", "", nil, fmt.Errorf("inbox attachment was empty, incomplete, or exceeded 10 MB")
	}
	if contentType := strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]); contentType != "" {
		mimeType = contentType
	}
	return name, mimeType, data, nil
}

// DeleteMessage deletes a message by its UUID via /api/v1/messages/{id}.
func (c *CuanClient) DeleteMessage(ctx context.Context, messageID string) (map[string]any, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, fmt.Errorf("message_id is required")
	}
	endpoint := fmt.Sprintf("/api/v1/messages/%s", url.PathEscape(messageID))
	resp, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("delete message: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("delete message failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var result map[string]any
	if err := json.Unmarshal(bodyBytes, &result); err != nil || result == nil {
		return map[string]any{"ok": true, "deleted": true, "id": messageID}, nil
	}
	return result, nil
}

// ConversationListPage represents a paginated list of inbox conversations.
type ConversationListPage struct {
	Conversations []map[string]any `json:"conversations"`
	Total         int              `json:"total"`
	TotalCount    int              `json:"total_count"`
	Limit         int              `json:"limit"`
	Offset        int              `json:"offset"`
	HasMore       bool             `json:"has_more"`
	NextOffset    *int             `json:"next_offset,omitempty"`
}

// ListConversations returns available inbox conversations and contacts.
func (c *CuanClient) ListConversations(ctx context.Context, projectID string, limit int) ([]map[string]any, error) {
	page, err := c.ListConversationsPage(ctx, projectID, limit, 0)
	if err != nil {
		return nil, err
	}
	return page.Conversations, nil
}

// ListConversationsPage returns a paginated list of inbox conversations with optional project filtering.
func (c *CuanClient) ListConversationsPage(ctx context.Context, projectID string, limit, offset int) (*ConversationListPage, error) {
	return c.ListConversationsPageWithSearch(ctx, projectID, "", "", limit, offset)
}

// ListConversationsPageWithSearch is ListConversationsPage with inbox search:
// query matches room title, contact name/email, project, and message content;
// status is a workflow tab filter (all, done, working, discussion).
func (c *CuanClient) ListConversationsPageWithSearch(ctx context.Context, projectID, query, status string, limit, offset int) (*ConversationListPage, error) {
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	projectID = strings.TrimSpace(projectID)
	query = strings.TrimSpace(query)
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "all" {
		status = ""
	}

	params := url.Values{}
	if projectID != "" {
		params.Set("project_id", projectID)
	}
	if query != "" {
		params.Set("q", query)
		params.Set("view", "list")
	}
	if status != "" {
		params.Set("tab", status)
		params.Set("view", "list")
	}
	endpoint := "/api/v1/chat/contacts"
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list conversations failed (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var data struct {
		Contacts          []map[string]any `json:"contacts"`
		FilteredProjectID string           `json:"filtered_project_id"`
	}
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		return nil, fmt.Errorf("unmarshal contacts: %w", err)
	}
	serverFilteredProject := strings.TrimSpace(data.FilteredProjectID) != ""

	filtered := make([]map[string]any, 0, len(data.Contacts))
	for _, contact := range data.Contacts {
		convID, _ := contact["conversation_id"].(string)
		title, _ := contact["name"].(string)
		agentID, _ := contact["agent_id"].(string)
		lastMsg, _ := contact["last_message"].(string)
		updatedAt, _ := contact["updated_at"].(string)
		rowProjectID, _ := contact["project_id"].(string)
		rowProduct, _ := contact["product"].(string)

		if projectID != "" && !serverFilteredProject {
			matchesProject := strings.EqualFold(strings.TrimSpace(rowProjectID), projectID) ||
				(strings.TrimSpace(rowProjectID) == "" && strings.EqualFold(strings.TrimSpace(rowProduct), projectID))
			if !matchesProject {
				continue
			}
		}

		item := map[string]any{
			"id":                     convID,
			"conversation_id":        convID,
			"title":                  title,
			"agent_id":               agentID,
			"last_message":           lastMsg,
			"updated_at":             updatedAt,
			"resolved":               contact["resolved"],
			"resolved_at":            contact["resolved_at"],
			"resolution_observed_at": contact["resolution_observed_at"],
			"has_messages":           contact["has_messages"],
		}
		for _, optKey := range []string{
			"project_id", "project_name", "type", "product", "actor_type", "actor_handle", "created_by_task_id",
			"message_count", "task_count", "active_tasks", "review_tasks", "queued_tasks",
			"done_tasks", "failed_tasks", "canceled_tasks", "active_substage",
			"name", "email", "last_message_at", "workflow_status",
			"search_snippet", "search_message_id", "related_tasks",
		} {
			if val, exists := contact[optKey]; exists && val != nil && val != "" {
				item[optKey] = val
			}
		}
		filtered = append(filtered, item)
	}

	totalCount := len(filtered)
	var pageItems []map[string]any
	if offset >= totalCount {
		pageItems = []map[string]any{}
	} else {
		end := offset + limit
		if end > totalCount {
			end = totalCount
		}
		pageItems = filtered[offset:end]
	}

	hasMore := offset+len(pageItems) < totalCount
	var nextOffset *int
	if hasMore {
		next := offset + len(pageItems)
		nextOffset = &next
	}

	return &ConversationListPage{
		Conversations: pageItems,
		Total:         len(pageItems),
		TotalCount:    totalCount,
		Limit:         limit,
		Offset:        offset,
		HasMore:       hasMore,
		NextOffset:    nextOffset,
	}, nil
}

// TaskListPage represents a paginated response from the tasks API.
