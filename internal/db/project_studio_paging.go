package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

const projectMessagePageColumns = `id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at`

// ListVisibleMessagesByRoomIDPage returns at most limit visible messages
// immediately before beforeID, in chronological order. An empty cursor selects
// the newest page. The SQL predicate shares the same prefix lists as the Go
// visibility classifier so hidden review jobs never consume a page.
func (r *SQLProjectStudioRepository) ListVisibleMessagesByRoomIDPage(ctx context.Context, roomID string, limit int, beforeID string, fileDeliveryReplyTo map[string]string) ([]ProjectMessage, int64, bool, error) {
	if !IsValidUUID(roomID) {
		return nil, 0, false, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	if limit <= 0 {
		return nil, 0, false, fmt.Errorf("message page limit must be positive")
	}
	if limit > 500 {
		limit = 500
	}
	var anchorID any
	if beforeID != "" {
		if !IsValidUUID(beforeID) {
			return nil, 0, false, fmt.Errorf("%w: message id %s", ErrInvalidUUID, beforeID)
		}
		anchorID = beforeID
	}
	visibleCondition, visibleArgs := visibleInboxSearchCondition(3)
	fileDeliveryCondition, fileDeliveryArgs := projectMessageFileDeliveryCondition("", fileDeliveryReplyTo, 3+len(visibleArgs))
	messageCondition := "(" + visibleCondition + ")"
	if fileDeliveryCondition != "" {
		messageCondition = "(" + visibleCondition + " OR " + fileDeliveryCondition + ")"
	}
	limitParam := 3 + len(visibleArgs) + len(fileDeliveryArgs)
	query := `
		WITH anchor AS (
			SELECT created_at, id
			FROM project_messages
			WHERE room_id = $1 AND id = $2 AND ` + messageCondition + `
		)
		SELECT p.` + strings.ReplaceAll(projectMessagePageColumns, ", ", ", p.") + `,
			(
				SELECT COUNT(*)
				FROM project_messages c
				WHERE c.room_id = $1 AND ` + messageCondition + `
					AND ($2::uuid IS NULL OR EXISTS (
						SELECT 1 FROM anchor a WHERE (c.created_at, c.id) < (a.created_at, a.id)
					))
			) AS visible_before
		FROM project_messages p
		WHERE p.room_id = $1 AND ` + messageCondition + `
			AND ($2::uuid IS NULL OR EXISTS (
				SELECT 1 FROM anchor a WHERE (p.created_at, p.id) < (a.created_at, a.id)
			))
		ORDER BY p.created_at DESC, p.id DESC
		LIMIT $` + fmt.Sprintf("%d", limitParam)

	args := make([]interface{}, 0, len(visibleArgs)+3)
	args = append(args, roomID, anchorID)
	args = append(args, visibleArgs...)
	args = append(args, fileDeliveryArgs...)
	args = append(args, limit+1)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, false, fmt.Errorf("list visible project message page: %w", err)
	}
	defer rows.Close()

	newestFirst := make([]ProjectMessage, 0, limit+1)
	var visibleBefore int64
	for rows.Next() {
		var message ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&message.ID,
			&message.RoomID,
			&message.AuthorType,
			&message.AuthorID,
			&message.AuthorName,
			&message.ActorType,
			&message.ActorHandle,
			&message.SourceTaskID,
			&message.Content,
			&rawPromptChoices,
			&message.ReplyToID,
			&message.CreatedAt,
			&message.UpdatedAt,
			&visibleBefore,
		); err != nil {
			return nil, 0, false, fmt.Errorf("scan visible project message page: %w", err)
		}
		message.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		newestFirst = append(newestFirst, message)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("iterate visible project message page: %w", err)
	}
	if len(newestFirst) == 0 {
		return []ProjectMessage{}, 0, false, nil
	}
	hasMore := len(newestFirst) > limit
	if hasMore {
		newestFirst = newestFirst[:limit]
	}
	for left, right := 0, len(newestFirst)-1; left < right; left, right = left+1, right-1 {
		newestFirst[left], newestFirst[right] = newestFirst[right], newestFirst[left]
	}
	return newestFirst, visibleBefore, hasMore, nil
}

// ListInboxMessageStateCandidates loads only messages that can change the
// approval or submitted-input state of a requested page. Receipt messages use
// reply_to_id; approval decisions use the stable JSON field encoded in the
// attachment envelope. Callers still validate both structures in Go.
func (r *SQLProjectStudioRepository) ListInboxMessageStateCandidates(ctx context.Context, roomID string, replyToIDs []string, contentNeedle string) ([]ProjectMessage, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	conditions := make([]string, 0, 2)
	args := []interface{}{roomID}
	if contentNeedle != "" {
		args = append(args, contentNeedle)
		conditions = append(conditions, fmt.Sprintf("(author_type = 'user' AND strpos(content, $%d) > 0)", len(args)))
	}
	placeholders := make([]string, 0, len(replyToIDs))
	seen := make(map[string]bool, len(replyToIDs))
	for _, id := range replyToIDs {
		if !IsValidUUID(id) || seen[id] {
			continue
		}
		seen[id] = true
		args = append(args, id)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	if len(placeholders) > 0 {
		conditions = append(conditions, "reply_to_id IN ("+strings.Join(placeholders, ",")+")")
	}
	if len(conditions) == 0 {
		return []ProjectMessage{}, nil
	}
	query := `SELECT ` + projectMessagePageColumns + ` FROM project_messages WHERE room_id = $1 AND (` + strings.Join(conditions, " OR ") + `) ORDER BY created_at ASC, id ASC`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list Inbox message state candidates: %w", err)
	}
	defer rows.Close()
	messages := []ProjectMessage{}
	for rows.Next() {
		var message ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&message.ID,
			&message.RoomID,
			&message.AuthorType,
			&message.AuthorID,
			&message.AuthorName,
			&message.ActorType,
			&message.ActorHandle,
			&message.SourceTaskID,
			&message.Content,
			&rawPromptChoices,
			&message.ReplyToID,
			&message.CreatedAt,
			&message.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan Inbox message state candidate: %w", err)
		}
		message.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate Inbox message state candidates: %w", err)
	}
	return messages, nil
}

func (m *MemoryProjectStudioRepository) ListVisibleMessagesByRoomIDPage(ctx context.Context, roomID string, limit int, beforeID string, fileDeliveryReplyTo map[string]string) ([]ProjectMessage, int64, bool, error) {
	if limit <= 0 {
		return nil, 0, false, fmt.Errorf("message page limit must be positive")
	}
	if limit > 500 {
		limit = 500
	}
	messages, err := m.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		return nil, 0, false, err
	}
	visible := make([]ProjectMessage, 0, len(messages))
	for _, message := range messages {
		if !IsHiddenFromInboxSearch(message) || isInboxFileDelivery(message, fileDeliveryReplyTo) {
			visible = append(visible, message)
		}
	}
	before := len(visible)
	if beforeID != "" {
		before = -1
		for i, message := range visible {
			if message.ID == beforeID {
				before = i
				break
			}
		}
		if before < 0 {
			return []ProjectMessage{}, 0, false, nil
		}
	}
	start := before - limit
	if start < 0 {
		start = 0
	}
	page := append([]ProjectMessage(nil), visible[start:before]...)
	return page, int64(before), start > 0, nil
}

func projectMessageFileDeliveryCondition(_ string, replyToByID map[string]string, firstParam int) (string, []interface{}) {
	if len(replyToByID) == 0 {
		return "", nil
	}
	ids := make([]string, 0, len(replyToByID))
	for id, replyTo := range replyToByID {
		if IsValidUUID(id) && (replyTo == "" || IsValidUUID(replyTo)) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids))
	args := make([]interface{}, 0, len(ids)*2)
	for _, id := range ids {
		idParam := firstParam + len(args)
		args = append(args, id)
		if replyToByID[id] == "" {
			parts = append(parts, fmt.Sprintf("(author_type = 'agent' AND id = $%d AND reply_to_id IS NULL)", idParam))
			continue
		}
		replyParam := firstParam + len(args)
		args = append(args, replyToByID[id])
		parts = append(parts, fmt.Sprintf("(author_type = 'agent' AND id = $%d AND reply_to_id = $%d)", idParam, replyParam))
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func isInboxFileDelivery(message ProjectMessage, replyToByID map[string]string) bool {
	replyTo, ok := replyToByID[message.ID]
	if !ok || message.AuthorType != "agent" {
		return false
	}
	if replyTo == "" {
		return message.ReplyToID == nil || *message.ReplyToID == ""
	}
	return message.ReplyToID != nil && *message.ReplyToID == replyTo
}

func (m *MemoryProjectStudioRepository) ListInboxMessageStateCandidates(ctx context.Context, roomID string, replyToIDs []string, contentNeedle string) ([]ProjectMessage, error) {
	messages, err := m.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	replyIDs := make(map[string]bool, len(replyToIDs))
	for _, id := range replyToIDs {
		replyIDs[id] = true
	}
	candidates := make([]ProjectMessage, 0)
	for _, message := range messages {
		isDecision := message.AuthorType == "user" && contentNeedle != "" && strings.Contains(message.Content, contentNeedle)
		isReceipt := message.ReplyToID != nil && replyIDs[*message.ReplyToID]
		if isDecision || isReceipt {
			candidates = append(candidates, message)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	return candidates, nil
}
