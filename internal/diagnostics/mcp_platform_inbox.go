package diagnostics

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	dbPkg "github.com/buchin/cuan/internal/db"
)

// InboxConversation represents an inbox room / conversation.
type InboxConversation struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id"`
	Title          string `json:"title"`
	Topic          string `json:"topic"`
	TaskCount      int    `json:"task_count"`
	ActiveTasks    int    `json:"active_tasks"`
	DoneTasks      int    `json:"done_tasks,omitempty"`
	WorkflowStatus string `json:"workflow_status,omitempty"`
	SearchSnippet  string `json:"search_snippet,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// ListInboxConversations lists customer chat sessions and project rooms.
func ListInboxConversations(ctx context.Context, projectID string, limit int) (any, error) {
	return ListInboxConversationsWithOptions(ctx, projectID, limit, 0)
}

// ListInboxConversationsWithOptions lists customer chat sessions and project rooms with pagination.
func ListInboxConversationsWithOptions(ctx context.Context, projectID string, limit, offset int) (any, error) {
	return ListInboxConversationsWithSearch(ctx, projectID, "", "", limit, offset)
}

// ListInboxConversationsWithSearch lists inbox conversations with optional
// full-text search (room title, contact, project, message content) and a
// workflow status filter (all, done, working, discussion). Bound task
// sessions only ever see their own isolated test rooms; the search applies
// to that isolated list and never reaches Owner rooms or the host database.
func ListInboxConversationsWithSearch(ctx context.Context, projectID, query, status string, limit, offset int) (any, error) {
	query = strings.TrimSpace(query)
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "all" {
		status = ""
	}
	if boundTaskSession() {
		return listTaskSessionConversationsWithSearch(ctx, projectID, query, status, limit, offset)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		page, err := client.ListConversationsPageWithSearch(ctx, projectID, query, status, limit, offset)
		if err != nil {
			return nil, err
		}
		res := map[string]any{
			"conversations": page.Conversations,
			"total":         page.Total,
			"total_count":   page.TotalCount,
			"limit":         page.Limit,
			"offset":        page.Offset,
			"has_more":      page.HasMore,
		}
		if page.NextOffset != nil {
			res["next_offset"] = *page.NextOffset
		}
		return res, nil
	}
	db := getPlatformDB()
	if db == nil {
		return map[string]any{
			"conversations": []InboxConversation{},
			"total":         0,
			"status":        "database_offline",
		}, nil
	}

	taskCountsJoin := `
		LEFT JOIN (
			SELECT source_room_id,
			       COUNT(*) AS total,
			       COUNT(CASE WHEN status NOT IN ('done', 'canceled', 'cancelled') THEN 1 END) AS active,
			       COUNT(CASE WHEN status = 'done' THEN 1 END) AS done,
			       COUNT(CASE WHEN status IN ('canceled', 'cancelled') THEN 1 END) AS canceled
			FROM tasks
			WHERE source_room_id IS NOT NULL
			GROUP BY source_room_id
		) tc ON tc.source_room_id = r.id`

	whereClause := " WHERE 1=1"
	args := []any{}
	argIdx := 1
	if projectID != "" {
		whereClause += fmt.Sprintf(" AND (r.project_id = $%d OR r.project_id IN (SELECT id FROM projects WHERE LOWER(name) = LOWER($%d)))", argIdx, argIdx)
		args = append(args, projectID)
		argIdx++
	}
	if query != "" {
		whereClause += fmt.Sprintf(" AND (strpos(lower(r.title), lower($%d)) > 0 OR strpos(lower(COALESCE(r.topic,'')), lower($%d)) > 0 OR EXISTS (SELECT 1 FROM project_messages pm WHERE pm.room_id = r.id AND strpos(lower(pm.content), lower($%d)) > 0))", argIdx, argIdx, argIdx)
		args = append(args, query)
		argIdx++
	}
	switch status {
	case "done":
		whereClause += " AND (r.resolved_at IS NOT NULL OR (COALESCE(tc.total,0) > 0 AND COALESCE(tc.active,0) = 0 AND COALESCE(tc.done,0) + COALESCE(tc.canceled,0) >= COALESCE(tc.total,0)))"
	case "working":
		whereClause += " AND COALESCE(tc.active,0) > 0"
	case "discussion":
		whereClause += " AND r.resolved_at IS NULL AND COALESCE(tc.active,0) = 0 AND NOT (COALESCE(tc.total,0) > 0 AND COALESCE(tc.done,0) + COALESCE(tc.canceled,0) >= COALESCE(tc.total,0))"
	}

	var totalCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM project_rooms r"+taskCountsJoin+whereClause, args...).Scan(&totalCount); err != nil {
		return nil, fmt.Errorf("count inbox rooms: %w", err)
	}

	sqlQuery := `
		SELECT r.id, r.project_id, r.title, r.topic, r.created_at, r.updated_at, r.resolved_at,
		       COALESCE(tc.total, 0), COALESCE(tc.active, 0), COALESCE(tc.done, 0), COALESCE(tc.canceled, 0)
		FROM project_rooms r` + taskCountsJoin + whereClause
	sqlQuery += fmt.Sprintf(" ORDER BY r.updated_at DESC LIMIT $%d OFFSET $%d", argIdx, argIdx+1)
	queryArgs := append(append([]any{}, args...), limit, offset)

	rows, err := db.QueryContext(ctx, sqlQuery, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("query inbox rooms: %w", err)
	}
	defer rows.Close()

	var convs []InboxConversation
	for rows.Next() {
		var c InboxConversation
		var createdAt, updatedAt time.Time
		var resolvedAt sql.NullTime
		var canceledTasks int
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.Title, &c.Topic, &createdAt, &updatedAt, &resolvedAt, &c.TaskCount, &c.ActiveTasks, &c.DoneTasks, &canceledTasks); err != nil {
			return nil, err
		}
		c.CreatedAt = createdAt.Format(time.RFC3339)
		c.UpdatedAt = updatedAt.Format(time.RFC3339)
		switch {
		case resolvedAt.Valid || (c.TaskCount > 0 && c.ActiveTasks == 0 && c.DoneTasks+canceledTasks >= c.TaskCount):
			c.WorkflowStatus = "done"
		case c.ActiveTasks > 0:
			c.WorkflowStatus = "working"
		default:
			c.WorkflowStatus = "discussion"
		}
		if query != "" {
			var snippet string
			_ = db.QueryRowContext(ctx, "SELECT content FROM project_messages WHERE room_id = $1 AND strpos(lower(content), lower($2)) > 0 ORDER BY created_at DESC, id DESC LIMIT 1", c.ID, query).Scan(&snippet)
			if snippet != "" {
				runes := []rune(snippet)
				lowerSnippet := strings.ToLower(snippet)
				idx := strings.Index(lowerSnippet, strings.ToLower(query))
				start := 0
				if idx > 0 {
					start = len([]rune(lowerSnippet[:idx])) - 60
					if start < 0 {
						start = 0
					}
				}
				end := start + 180
				if end > len(runes) {
					end = len(runes)
				}
				c.SearchSnippet = string(runes[start:end])
			} else {
				c.SearchSnippet = c.Title
			}
		}

		convs = append(convs, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate inbox rooms: %w", err)
	}
	if convs == nil {
		convs = []InboxConversation{}
	}

	hasMore := offset+len(convs) < totalCount
	res := map[string]any{
		"conversations": convs,
		"total":         len(convs),
		"total_count":   totalCount,
		"limit":         limit,
		"offset":        offset,
		"has_more":      hasMore,
	}
	if hasMore {
		res["next_offset"] = offset + len(convs)
	}
	return res, nil
}

// InboxMessage represents a single message in an inbox room.
type InboxMessage struct {
	ID         string `json:"id"`
	RoomID     string `json:"room_id"`
	AuthorType string `json:"author_type"`
	AuthorName string `json:"author_name"`
	Content    string `json:"content"`
	CreatedAt  string `json:"created_at"`
}

// GetInboxMessages returns conversation messages for a room or visitor session UUID.
func GetInboxMessages(ctx context.Context, roomID string, limit int, beforeID ...string) (any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}
	if boundTaskSession() {
		return getTaskSessionMessages(ctx, roomID, limit, beforeID...)
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.GetConversationSnapshot(ctx, roomID, limit, beforeID...)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure the Cuan API to read conversation state")
	}

	dbLimit := limit
	if dbLimit <= 0 {
		dbLimit = 100
	} else if dbLimit > 500 {
		dbLimit = 500
	}

	rows, err := db.QueryContext(ctx,
		"SELECT id, room_id, author_type, author_name, content, created_at FROM (SELECT id, room_id, author_type, author_name, content, created_at FROM project_messages WHERE room_id::text = $1 ORDER BY created_at DESC LIMIT $2) AS sub ORDER BY created_at ASC",
		roomID, dbLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("query messages: %w", err)
	}
	defer rows.Close()

	var messages []InboxMessage
	for rows.Next() {
		var m InboxMessage
		var createdAt time.Time
		if err := rows.Scan(&m.ID, &m.RoomID, &m.AuthorType, &m.AuthorName, &m.Content, &createdAt); err != nil {
			return nil, err
		}
		m.CreatedAt = createdAt.Format(time.RFC3339)
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate messages: %w", err)
	}
	if messages == nil {
		messages = []InboxMessage{}
	}

	return map[string]any{
		"room_id":  roomID,
		"messages": messages,
		"total":    len(messages),
	}, nil
}

// DeleteInboxMessage deletes an inbox or conversation message by its UUID.
func DeleteInboxMessage(ctx context.Context, messageID string) (any, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, fmt.Errorf("message_id is required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.DeleteMessage(ctx, messageID)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("configure the Cuan API to manage conversation messages")
	}

	var roomID string
	err := db.QueryRowContext(ctx, "SELECT room_id::text FROM project_messages WHERE id::text = $1", messageID).Scan(&roomID)
	if err != nil {
		return nil, fmt.Errorf("message not found: %w", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE project_messages SET reply_to_id = NULL WHERE reply_to_id::text = $1", messageID); err != nil {
		return nil, fmt.Errorf("unlink replies: %w", err)
	}
	res, err := db.ExecContext(ctx, "DELETE FROM project_messages WHERE id::text = $1", messageID)
	if err != nil {
		return nil, fmt.Errorf("delete message: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return nil, fmt.Errorf("message not found")
	}
	return map[string]any{
		"ok":      true,
		"deleted": true,
		"id":      messageID,
		"room_id": roomID,
	}, nil
}
// CreateInboxConversation creates a new discussion room or agent topic conversation.
func CreateInboxConversation(ctx context.Context, agentID, projectID, title string) (any, error) {
	if boundTaskSession() {
		return createTaskSessionConversation(ctx, agentID, projectID, title)
	}

	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.CreateConversation(ctx, agentID, projectID, title)
	}

	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("cuan client is not configured and database connection is unavailable")
	}

	agentID = NormalizeAgentAlias(agentID)
	if projectID == "" {
		projectID = "default"
	} else if !strings.EqualFold(projectID, "default") {
		var resolvedProjID string
		if err := db.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = $1 OR LOWER(name) = LOWER($1) OR LOWER(repo_name) = LOWER($1) LIMIT 1", projectID).Scan(&resolvedProjID); err == nil && resolvedProjID != "" {
			projectID = resolvedProjID
		}
	}
	if title == "" {
		title = "New conversation"
	}
	roomID := dbPkg.GenerateUUID()
	now := time.Now().UTC()

	topic := "agent-topic:" + agentID
	_, err := db.ExecContext(ctx, "INSERT INTO project_rooms (id, project_id, title, topic, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)",
		roomID, projectID, title, topic, now)
	if err != nil {
		return nil, fmt.Errorf("create room in db: %w", err)
	}

	agentName := ResolveActiveAgentName(ctx, agentID)

	return map[string]any{
		"id":              "topic_" + roomID,
		"room_id":         roomID,
		"conversation_id": roomID,
		"agent_id":        agentID,
		"agent_name":      agentName,
		"project_id":      projectID,
		"title":           title,
		"topic":           topic,
		"status":          "created",
		"created_at":      now.Format(time.RFC3339),
	}, nil
}

// LinkTaskToRoom binds an existing task to an inbox room (source_room_id).
func LinkTaskToRoom(ctx context.Context, taskID, roomID string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	roomID = strings.TrimSpace(roomID)
	if taskID == "" || roomID == "" {
		return nil, fmt.Errorf("task_id and room_id are required")
	}
	if client := GetCuanClient(); client != nil && client.IsConfigured() {
		return client.LinkTaskToRoom(ctx, taskID, roomID)
	}
	db := getPlatformDB()
	if db == nil {
		return nil, fmt.Errorf("cuan client is not configured and database connection is unavailable")
	}
	res, err := db.ExecContext(ctx, "UPDATE tasks SET source_room_id = $1, updated_at = $2 WHERE id = $3", roomID, time.Now().UTC(), taskID)
	if err != nil {
		return nil, fmt.Errorf("link task to room in db: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return nil, fmt.Errorf("task not found: %s", taskID)
	}
	return map[string]any{
		"status":         "success",
		"task_id":        taskID,
		"source_room_id": roomID,
	}, nil
}

// CreateInboxConversationWithTask atomically creates an inbox room and a linked task.
func CreateInboxConversationWithTask(ctx context.Context, projectID, title, instructions, priority, agentID, initialMessage string, dodList []string) (any, error) {
	return CreateInboxConversationWithTaskCategory(ctx, projectID, title, instructions, priority, agentID, initialMessage, "", dodList)
}

// CreateInboxConversationWithTaskCategory atomically creates an inbox room and a linked task
// using an optional explicit execution_category (code, ops, or readonly).
func CreateInboxConversationWithTaskCategory(ctx context.Context, projectID, title, instructions, priority, agentID, initialMessage, executionCategory string, dodList []string) (any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	convRes, err := CreateInboxConversation(ctx, agentID, projectID, title)
	if err != nil {
		return nil, err
	}
	convMap, _ := convRes.(map[string]any)
	roomID, _ := convMap["room_id"].(string)
	if roomID == "" {
		roomID, _ = convMap["conversation_id"].(string)
	}
	if roomID == "" {
		return nil, fmt.Errorf("created conversation did not return a room_id")
	}
	taskRes, err := CreateTaskDraftWithRoomAndCategory(ctx, projectID, title, instructions, priority, roomID, executionCategory, dodList)
	if err != nil {
		return nil, fmt.Errorf("create linked task: %w", err)
	}
	var msgRes any
	if strings.TrimSpace(initialMessage) != "" {
		msgRes, _ = SendInboxMessage(ctx, roomID, initialMessage, false, 0)
	}
	return map[string]any{
		"status":       "success",
		"conversation": convMap,
		"room_id":      roomID,
		"task":         taskRes,
		"message":      msgRes,
	}, nil
}

// SendInboxMessage sends a user message to an inbox conversation and optionally waits for the agent's reply.
func SendInboxMessage(ctx context.Context, roomID, message string, waitForReply bool, waitSeconds int) (any, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, fmt.Errorf("room_id is required")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, fmt.Errorf("message is required")
	}
	if boundTaskSession() {
		return sendTaskSessionMessage(ctx, roomID, message, waitForReply, waitSeconds)
	}

	client := GetCuanClient()
	if client != nil && client.IsConfigured() {
		sentTime := time.Now().UTC()
		sendRes, err := client.SendMessage(ctx, roomID, message)
		if err != nil {
			return nil, err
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

		timeout := time.Duration(waitSeconds) * time.Second
		reply, err := client.WaitForReply(ctx, roomID, sentTime, timeout)
		if err != nil {
			return map[string]any{
				"send_result": sendRes,
				"warning":     fmt.Sprintf("Sent message, but waiting for agent reply timed out after %ds: %v", waitSeconds, err),
				"status":      "sent_waiting_timed_out",
			}, nil
		}

		replyContent, _ := reply["content"].(string)
		if replyContent == "" {
			replyContent, _ = reply["message"].(string)
		}

		return map[string]any{
			"status":     "replied",
			"room_id":    roomID,
			"reply":      replyContent,
			"agent_name": reply["author_name"],
			"agent_id":   reply["author_id"],
			"message_id": reply["uuid"],
			"created_at": reply["created_at"],
		}, nil
	}

	// A database connection is not an authenticated owner identity. Inserting an
	// artificial Owner/user message would also forge a source of authorization.
	return nil, fmt.Errorf("sending an owner message requires an authenticated Cuan API client; worker results must use task report")
}

