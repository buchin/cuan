package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const messageAttachmentEnvelopePrefix = "CUAN_MESSAGE_V1\n"

// AttachmentMessageContext holds the earliest room/message carrying an attachment.
type AttachmentMessageContext struct {
	AttachmentID string
	MessageID    string
	RoomID       string
	RoomTitle    string
	ProjectID    string
	AuthorID     string
	AuthorName   string
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// ExtractMessageAttachmentIDs returns deduplicated, lower-cased attachment IDs
// referenced by a CUAN_MESSAGE_V1 message envelope. Plain messages return nil.
func ExtractMessageAttachmentIDs(content string) []string {
	if !strings.HasPrefix(content, messageAttachmentEnvelopePrefix) {
		return nil
	}
	var payload struct {
		IDs []string `json:"ids"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(content, messageAttachmentEnvelopePrefix)), &payload) != nil || len(payload.IDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(payload.IDs))
	ids := make([]string, 0, len(payload.IDs))
	for _, raw := range payload.IDs {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || len(id) > 36 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// insertMessageAttachmentLinks records attachment references for a newly inserted message.
func insertMessageAttachmentLinks(ctx context.Context, exec sqlExecer, messageID, roomID, content string, createdAt time.Time) error {
	ids := ExtractMessageAttachmentIDs(content)
	if len(ids) == 0 {
		return nil
	}
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	values := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)*4)
	for _, id := range ids {
		base := len(args) + 1
		values = append(values, fmt.Sprintf("($%d,$%d,$%d,$%d)", base, base+1, base+2, base+3))
		args = append(args, id, messageID, roomID, createdAt.UTC())
	}
	_, err := exec.ExecContext(ctx,
		`INSERT INTO attachment_message_links (attachment_id, message_id, room_id, created_at) VALUES `+
			strings.Join(values, ",")+` ON CONFLICT (attachment_id, message_id) DO NOTHING`,
		args...,
	)
	return err
}

// replaceMessageAttachmentLinks updates attachment references after a message edit.
func replaceMessageAttachmentLinks(ctx context.Context, exec sqlExecer, messageID, roomID, content string, createdAt time.Time) error {
	if _, err := exec.ExecContext(ctx, `DELETE FROM attachment_message_links WHERE message_id = $1`, messageID); err != nil {
		return err
	}
	return insertMessageAttachmentLinks(ctx, exec, messageID, roomID, content, createdAt)
}

// LookupAttachmentMessageContexts resolves the earliest message context for the
// given attachment IDs using the indexed attachment_message_links table without
// scanning project_messages.content.
func LookupAttachmentMessageContexts(ctx context.Context, handle *sql.DB, ids []string) (map[string]AttachmentMessageContext, error) {
	out := make(map[string]AttachmentMessageContext)
	if handle == nil || len(ids) == 0 {
		return out, nil
	}
	clean := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for _, raw := range ids {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || len(id) > 36 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
		args = append(args, id)
		placeholders = append(placeholders, "$"+strconv.Itoa(len(args)))
	}
	if len(clean) == 0 {
		return out, nil
	}
	query := `SELECT DISTINCT ON (l.attachment_id)
	                 l.attachment_id, m.id, m.room_id, m.author_id, m.author_name,
	                 r.title, r.project_id
	          FROM attachment_message_links l
	          JOIN project_messages m ON m.id = l.message_id
	          JOIN project_rooms r ON r.id = l.room_id
	          WHERE l.attachment_id IN (` + strings.Join(placeholders, ",") + `)
	          ORDER BY l.attachment_id, l.created_at ASC, l.message_id ASC`
	rows, err := handle.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c AttachmentMessageContext
		if err := rows.Scan(&c.AttachmentID, &c.MessageID, &c.RoomID, &c.AuthorID, &c.AuthorName, &c.RoomTitle, &c.ProjectID); err != nil {
			return nil, err
		}
		out[strings.ToLower(c.AttachmentID)] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// BackfillAttachmentMessageLinks populates attachment_message_links for legacy
// CUAN_MESSAGE_V1 messages in bounded created_at/id cursor batches so it can run
// once in a background worker without holding large result sets or blocking reads.
func BackfillAttachmentMessageLinks(ctx context.Context, handle *sql.DB, batchSize int) error {
	if handle == nil {
		return nil
	}
	if batchSize <= 0 || batchSize > 1000 {
		batchSize = 500
	}
	var cursorTime time.Time
	cursorID := ""
	hasCursor := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var (
			rows *sql.Rows
			err  error
		)
		if !hasCursor {
			rows, err = handle.QueryContext(ctx, `
				SELECT id, room_id, content, created_at
				FROM project_messages
				ORDER BY created_at ASC, id ASC
				LIMIT $1`, batchSize)
		} else {
			rows, err = handle.QueryContext(ctx, `
				SELECT id, room_id, content, created_at
				FROM project_messages
				WHERE (created_at, id) > ($1, $2::uuid)
				ORDER BY created_at ASC, id ASC
				LIMIT $3`, cursorTime, cursorID, batchSize)
		}
		if err != nil {
			return err
		}
		type legacyRow struct {
			id        string
			roomID    string
			content   string
			createdAt time.Time
		}
		batch := make([]legacyRow, 0, batchSize)
		for rows.Next() {
			var r legacyRow
			if err := rows.Scan(&r.id, &r.roomID, &r.content, &r.createdAt); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		iterErr := rows.Err()
		rows.Close()
		if iterErr != nil {
			return iterErr
		}
		if len(batch) == 0 {
			return nil
		}
		for _, r := range batch {
			if err := insertMessageAttachmentLinks(ctx, handle, r.id, r.roomID, r.content, r.createdAt); err != nil {
				return err
			}
		}
		last := batch[len(batch)-1]
		cursorTime = last.createdAt
		cursorID = last.id
		hasCursor = true
		if len(batch) < batchSize {
			return nil
		}
	}
}
