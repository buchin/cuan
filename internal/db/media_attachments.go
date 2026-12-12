package db

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AttachmentSource identifies where a stored attachment came from.
type AttachmentSource string

const (
	AttachmentSourceChat         AttachmentSource = "chat"
	AttachmentSourceVisitor      AttachmentSource = "visitor"
	AttachmentSourceTaskArtifact AttachmentSource = "task_artifact"
)

// MediaAttachment is one row of the attachments inventory (migration
// 000057). StoragePath is relative to the owner's attachment root; the
// on-disk metadata.json remains the source of truth for serving.
type MediaAttachment struct {
	ID          string           `json:"id"`
	OwnerID     string           `json:"owner_id"`
	Name        string           `json:"name"`
	MimeType    string           `json:"mime_type"`
	Size        int64            `json:"size"`
	StoragePath string           `json:"storage_path"`
	Source      AttachmentSource `json:"source"`
	CreatedAt   time.Time        `json:"created_at"`
	DeletedAt   *time.Time       `json:"deleted_at,omitempty"`
}

// MediaAttachmentFilter carries the owner-scoped list criteria for the
// Media endpoint. Type is a coarse bucket (image|document|text); Source is
// a single AttachmentSource value; RoomIDs restricts to messages in those
// rooms (resolved by the caller from CUAN_MESSAGE_V1 envelopes).
type MediaAttachmentFilter struct {
	OwnerID string
	Query   string // lower-cased substring match on name
	Type    string
	Source  string
	RoomIDs []string
	Sort    string // newest|name|size
	Limit   int
	Offset  int
}

// MediaAttachmentRepository mirrors attachment metadata into the database
// so the Media menu can list files without scanning the filesystem.
type MediaAttachmentRepository interface {
	InsertMediaAttachment(ctx context.Context, a *MediaAttachment) error
	ListMediaAttachments(ctx context.Context, f MediaAttachmentFilter) ([]MediaAttachment, int, error)
}

// mediaAttachmentTypeBucket maps a stored MIME type to the coarse filter
// buckets the Media endpoint accepts.
func mediaAttachmentTypeBucket(mimeType string) string {
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "text/"):
		return "text"
	case mimeType == "application/pdf":
		return "document"
	default:
		return ""
	}
}

func mediaAttachmentMatchesBucket(mimeType, bucket string) bool {
	if bucket == "" {
		return true
	}
	return mediaAttachmentTypeBucket(mimeType) == bucket
}

// SQLMediaAttachmentRepository persists the inventory in PostgreSQL.
type SQLMediaAttachmentRepository struct {
	db *sql.DB
}

func NewSQLMediaAttachmentRepository(db *sql.DB) *SQLMediaAttachmentRepository {
	return &SQLMediaAttachmentRepository{db: db}
}

func (r *SQLMediaAttachmentRepository) InsertMediaAttachment(ctx context.Context, a *MediaAttachment) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO attachments (id, owner_id, name, mime_type, size, storage_path, source, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (id) DO NOTHING`,
		a.ID, a.OwnerID, a.Name, a.MimeType, a.Size, a.StoragePath, string(a.Source), a.CreatedAt)
	return err
}

func (r *SQLMediaAttachmentRepository) ListMediaAttachments(ctx context.Context, f MediaAttachmentFilter) ([]MediaAttachment, int, error) {
	where := []string{"owner_id = $1", "deleted_at IS NULL"}
	args := []any{f.OwnerID}
	placeholder := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.Query != "" {
		where = append(where, "strpos(lower(name),"+placeholder(f.Query)+") > 0")
	}
	switch f.Type {
	case "image":
		where = append(where, "mime_type LIKE 'image/%'")
	case "text":
		where = append(where, "mime_type LIKE 'text/%'")
	case "document":
		where = append(where, "mime_type = 'application/pdf'")
	}
	if f.Source != "" {
		where = append(where, "source = "+placeholder(f.Source))
	}
	if len(f.RoomIDs) > 0 {
		marks := make([]string, len(f.RoomIDs))
		for i, id := range f.RoomIDs {
			marks[i] = placeholder(id)
		}
		where = append(where, "id::text = ANY(ARRAY["+strings.Join(marks, ",")+"])")
	}
	clause := strings.Join(where, " AND ")
	order := "created_at DESC, id DESC"
	switch f.Sort {
	case "name":
		order = "lower(name) ASC, id ASC"
	case "size":
		order = "size DESC, id DESC"
	}
	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM attachments WHERE "+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	pageArgs := append(append([]any{}, args...), f.Limit, f.Offset)
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, owner_id, name, mime_type, size, storage_path, source, created_at, deleted_at
		FROM attachments WHERE `+clause+`
		ORDER BY `+order+` LIMIT $`+strconv.Itoa(len(pageArgs)-1)+` OFFSET $`+strconv.Itoa(len(pageArgs)), pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []MediaAttachment{}
	for rows.Next() {
		var a MediaAttachment
		var source string
		var deleted sql.NullTime
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.Name, &a.MimeType, &a.Size, &a.StoragePath, &source, &a.CreatedAt, &deleted); err != nil {
			return nil, 0, err
		}
		a.Source = AttachmentSource(source)
		if deleted.Valid {
			a.DeletedAt = &deleted.Time
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// MemoryMediaAttachmentRepository keeps the inventory in process memory for
// tests and deployments without a database.
type MemoryMediaAttachmentRepository struct {
	mu   sync.RWMutex
	rows map[string]MediaAttachment
}

func NewMemoryMediaAttachmentRepository() *MemoryMediaAttachmentRepository {
	return &MemoryMediaAttachmentRepository{rows: map[string]MediaAttachment{}}
}

func (r *MemoryMediaAttachmentRepository) InsertMediaAttachment(_ context.Context, a *MediaAttachment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.rows[a.ID]; exists {
		return nil
	}
	r.rows[a.ID] = *a
	return nil
}

func (r *MemoryMediaAttachmentRepository) ListMediaAttachments(_ context.Context, f MediaAttachmentFilter) ([]MediaAttachment, int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	roomSet := map[string]bool{}
	for _, id := range f.RoomIDs {
		roomSet[id] = true
	}
	out := []MediaAttachment{}
	for _, a := range r.rows {
		if a.OwnerID != f.OwnerID || a.DeletedAt != nil {
			continue
		}
		if f.Query != "" && !strings.Contains(strings.ToLower(a.Name), f.Query) {
			continue
		}
		if !mediaAttachmentMatchesBucket(a.MimeType, f.Type) {
			continue
		}
		if f.Source != "" && string(a.Source) != f.Source {
			continue
		}
		if len(roomSet) > 0 && !roomSet[a.ID] {
			continue
		}
		out = append(out, a)
	}
	switch f.Sort {
	case "name":
		sort.Slice(out, func(i, j int) bool {
			li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
			if li != lj {
				return li < lj
			}
			return out[i].ID < out[j].ID
		})
	case "size":
		sort.Slice(out, func(i, j int) bool {
			if out[i].Size != out[j].Size {
				return out[i].Size > out[j].Size
			}
			return out[i].ID < out[j].ID
		})
	default:
		sort.Slice(out, func(i, j int) bool {
			if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
				return out[i].CreatedAt.After(out[j].CreatedAt)
			}
			return out[i].ID > out[j].ID
		})
	}
	total := len(out)
	if f.Offset >= total {
		return []MediaAttachment{}, total, nil
	}
	end := f.Offset + f.Limit
	if end > total {
		end = total
	}
	return out[f.Offset:end], total, nil
}
