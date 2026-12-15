package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/db"
)

// mediaRepoFor picks the SQL inventory when a database is configured and
// the in-memory inventory otherwise (tests, DB-less deployments).
func mediaRepoFor(handle *sql.DB) db.MediaAttachmentRepository {
	if handle != nil {
		return db.NewSQLMediaAttachmentRepository(handle)
	}
	return db.NewMemoryMediaAttachmentRepository()
}

func (s *Server) mediaStore() db.MediaAttachmentRepository {
	if s.mediaRepo != nil {
		return s.mediaRepo
	}
	return mediaRepoFor(s.db)
}

// mediaAttachmentRow is the inventory row written beside every stored file.
func mediaAttachmentRow(owner string, a conversationAttachment, source db.AttachmentSource) *db.MediaAttachment {
	id := strings.ToLower(a.ID)
	return &db.MediaAttachment{
		ID:          id,
		OwnerID:     owner,
		Name:        a.Name,
		MimeType:    a.Type,
		Size:        a.Size,
		StoragePath: filepath.Join(id, "content"+filepath.Ext(a.Name)),
		Source:      source,
		CreatedAt:   time.Now().UTC(),
	}
}

// recordMediaAttachment mirrors a just-stored file into the inventory. The
// caller treats a failure like a failed store: remove the files and fail
// the upload, so the inventory never silently drifts from disk.
func (s *Server) recordMediaAttachment(ctx context.Context, row *db.MediaAttachment) error {
	return s.mediaStore().InsertMediaAttachment(ctx, row)
}

// backfillMediaAttachments imports legacy metadata.json files (written
// before the inventory existed) into the attachments table. It is
// idempotent: known ids are skipped by ON CONFLICT DO NOTHING (SQL) or the
// in-memory map check, and source files are never touched.
func (s *Server) backfillMediaAttachments(ctx context.Context, owner string) error {
	store := s.mediaStore()
	sources := []string{owner}
	if owner != "visitor" {
		sources = append(sources, "visitor")
	}
	for _, dirOwner := range sources {
		root, err := attachmentRoot(dirOwner)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() || !db.IsValidUUID(entry.Name()) {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, entry.Name(), "metadata.json"))
			if err != nil {
				continue
			}
			var a conversationAttachment
			if json.Unmarshal(raw, &a) != nil || a.ID == "" {
				continue
			}
			source := db.AttachmentSourceChat
			if dirOwner == "visitor" || strings.HasPrefix(a.URL, "/api/chat/attachments/") {
				source = db.AttachmentSourceVisitor
			}
			if err := store.InsertMediaAttachment(ctx, mediaAttachmentRow(owner, a, source)); err != nil {
				return err
			}
		}
	}
	return nil
}

type mediaRoomRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type mediaItem struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Type      string     `json:"type"`
	Size      int64      `json:"size"`
	URL       string     `json:"url"`
	PublicURL string     `json:"public_url,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	Source    string     `json:"source"`
	Room      mediaRoomRef `json:"room"`
	MessageID string     `json:"message_id,omitempty"`
	Sender    string     `json:"sender,omitempty"`
	ProjectID string     `json:"project_id,omitempty"`
}

// attachmentMessageContext resolves, for each attachment id, the first
// message that carries it (room, sender, project). Orphan files without a
// message keep an empty context.
func (s *Server) attachmentMessageContext(ctx context.Context, ids []string) map[string]mediaItem {
	out := map[string]mediaItem{}
	if s.projectStudioRepo == nil || len(ids) == 0 {
		return out
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[strings.ToLower(id)] = true
	}
	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return out
	}
	roomByID := map[string]db.ProjectRoom{}
	for _, r := range rooms {
		roomByID[r.ID] = r
	}
	for _, room := range rooms {
		messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.ID)
		if err != nil {
			continue
		}
		sort.SliceStable(messages, func(i, j int) bool { return messages[i].CreatedAt.Before(messages[j].CreatedAt) })
		for _, m := range messages {
			_, refs := decodeAttachmentMessage(m.Content)
			for _, ref := range refs {
				key := strings.ToLower(ref)
				if !want[key] {
					continue
				}
				if _, done := out[key]; done {
					continue
				}
				sender := m.AuthorName
				if sender == "" {
					sender = m.AuthorID
				}
				out[key] = mediaItem{
					Room:      mediaRoomRef{ID: room.ID, Title: room.Title},
					MessageID: m.ID,
					Sender:    sender,
					ProjectID: room.ProjectID,
				}
			}
		}
		if len(out) == len(want) {
			break
		}
	}
	return out
}

// attachmentIDsByRoom returns the attachment ids referenced by messages in
// the given rooms, used to honor the room_id/project_id filters.
func (s *Server) attachmentIDsByRoom(ctx context.Context, roomIDs []string) []string {
	if s.projectStudioRepo == nil {
		return nil
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, roomID := range roomIDs {
		messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
		if err != nil {
			continue
		}
		for _, m := range messages {
			_, refs := decodeAttachmentMessage(m.Content)
			for _, ref := range refs {
				key := strings.ToLower(ref)
				if !seen[key] {
					seen[key] = true
					ids = append(ids, key)
				}
			}
		}
	}
	return ids
}

func (s *Server) handleListMedia(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	if q != "" && (utf8.RuneCountInString(q) < 2 || utf8.RuneCountInString(q) > 200) {
		respondJSONError(w, 400, "Use a search of 2–200 characters")
		return
	}
	typ := strings.ToLower(strings.TrimSpace(query.Get("type")))
	if typ != "" && typ != "image" && typ != "document" && typ != "text" {
		respondJSONError(w, 400, "Use type image, document or text")
		return
	}
	source := strings.ToLower(strings.TrimSpace(query.Get("source")))
	if source != "" && source != string(db.AttachmentSourceChat) && source != string(db.AttachmentSourceVisitor) && source != string(db.AttachmentSourceTaskArtifact) {
		respondJSONError(w, 400, "Use source chat, visitor or task_artifact")
		return
	}
	sortParam := strings.ToLower(strings.TrimSpace(query.Get("sort")))
	if sortParam == "" {
		sortParam = "newest"
	}
	if sortParam != "newest" && sortParam != "name" && sortParam != "size" {
		respondJSONError(w, 400, "Use sort newest, name or size")
		return
	}
	limit := 50
	if raw := query.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	if err := s.backfillMediaAttachments(ctx, owner); err != nil {
		respondJSONError(w, 503, "Media is temporarily unavailable")
		return
	}

	filter := db.MediaAttachmentFilter{
		OwnerID: owner,
		Query:   strings.ToLower(q),
		Type:    typ,
		Source:  source,
		Sort:    sortParam,
		Limit:   limit,
		Offset:  offset,
	}

	if roomID := strings.TrimSpace(query.Get("room_id")); roomID != "" {
		filter.RoomIDs = s.attachmentIDsByRoom(ctx, []string{roomID})
	} else if projectID := strings.TrimSpace(query.Get("project_id")); projectID != "" {
		if s.projectStudioRepo != nil {
			if rooms, err := s.projectStudioRepo.ListRoomsByProjectID(ctx, projectID); err == nil {
				roomIDs := make([]string, 0, len(rooms))
				for _, room := range rooms {
					roomIDs = append(roomIDs, room.ID)
				}
				filter.RoomIDs = s.attachmentIDsByRoom(ctx, roomIDs)
			}
		}
	}

	// A room/project filter that references no files is an empty page, not
	// an unfiltered list.
	if (query.Get("room_id") != "" || query.Get("project_id") != "") && len(filter.RoomIDs) == 0 {
		respondJSON(w, 200, map[string]any{"items": []mediaItem{}, "total": 0, "has_more": false})
		return
	}

	rows, total, err := s.mediaStore().ListMediaAttachments(ctx, filter)
	if err != nil {
		respondJSONError(w, 503, "Media is temporarily unavailable")
		return
	}

	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	contexts := s.attachmentMessageContext(ctx, ids)
	publicBase := customerAttachmentBaseURL(s)

	items := make([]mediaItem, 0, len(rows))
	for _, row := range rows {
		item := mediaItem{
			ID:        row.ID,
			Name:      row.Name,
			Type:      row.MimeType,
			Size:      row.Size,
			URL:       "/api/v1/chat/attachments/" + row.ID,
			CreatedAt: row.CreatedAt,
			Source:    string(row.Source),
		}
		if publicBase != "" {
			item.PublicURL = publicBase + "/api/chat/attachments/" + row.ID
		}
		if found, ok := contexts[strings.ToLower(row.ID)]; ok {
			item.Room = found.Room
			item.MessageID = found.MessageID
			item.Sender = found.Sender
			item.ProjectID = found.ProjectID
		}
		items = append(items, item)
	}

	respondJSON(w, 200, map[string]any{
		"items":    items,
		"total":    total,
		"has_more": offset+len(items) < total,
	})
}
