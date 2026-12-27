package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

// TerminalQuickReply represents a saved prompt template for the terminal composer,
// persisted server-side so edits sync across all devices.
type TerminalQuickReply struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Shortcut  string    `json:"shortcut,omitempty"`
	SortOrder int       `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type terminalQuickReplyStore struct {
	sync.RWMutex
	items map[string]TerminalQuickReply
}

const terminalQuickReplyColumns = `id, title, content, shortcut, sort_order, created_at, updated_at`

var validTerminalQuickReplyID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func scanTerminalQuickReply(row interface{ Scan(...any) error }) (TerminalQuickReply, error) {
	var item TerminalQuickReply
	err := row.Scan(&item.ID, &item.Title, &item.Content, &item.Shortcut, &item.SortOrder, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func defaultTerminalQuickReplies() []TerminalQuickReply {
	now := time.Now().UTC()
	return []TerminalQuickReply{
		{
			ID:        "term-qr-continue",
			Shortcut:  "lanjut",
			Title:     "Lanjutkan",
			Content:   "Lanjutkan langkah berikutnya dan verifikasi hasilnya.",
			SortOrder: 0,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "term-qr-status",
			Shortcut:  "status",
			Title:     "Cek status",
			Content:   "Jelaskan status progres saat ini dan kendala yang ada.",
			SortOrder: 1,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "term-qr-test",
			Shortcut:  "test",
			Title:     "Jalankan test",
			Content:   "Jalankan test terkait dan tampilkan hasilnya.",
			SortOrder: 2,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "term-qr-fix",
			Shortcut:  "fix",
			Title:     "Perbaiki error",
			Content:   "Analisis akar masalah error terakhir dan perbaiki.",
			SortOrder: 3,
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
}

func newTerminalQuickReplyStore() *terminalQuickReplyStore {
	store := &terminalQuickReplyStore{
		items: make(map[string]TerminalQuickReply),
	}
	for _, item := range defaultTerminalQuickReplies() {
		store.items[item.ID] = item
	}
	return store
}

func normalizeTerminalQuickReplyShortcut(raw string) string {
	return strings.TrimLeft(strings.TrimSpace(raw), "/")
}

func validateTerminalQuickReply(title, content, shortcut string) error {
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	shortcut = normalizeTerminalQuickReplyShortcut(shortcut)

	if title == "" {
		return errors.New("Title is required")
	}
	if utf8.RuneCountInString(title) > 80 || strings.ContainsAny(title, "\r\n\x00") {
		return errors.New("Title must be 1–80 characters without newlines")
	}
	if content == "" {
		return errors.New("Content is required")
	}
	if utf8.RuneCountInString(content) > 4000 {
		return errors.New("Content cannot exceed 4000 characters")
	}
	if shortcut != "" && (utf8.RuneCountInString(shortcut) > 32 || strings.ContainsAny(shortcut, " \t\r\n\x00")) {
		return errors.New("Shortcut must not contain spaces or control characters (up to 32 chars)")
	}
	return nil
}

func (s *Server) terminalQuickReplyList(ctx context.Context) ([]TerminalQuickReply, error) {
	if s.db != nil {
		rows, err := s.db.QueryContext(ctx, `SELECT `+terminalQuickReplyColumns+` FROM terminal_quick_replies ORDER BY created_at DESC, sort_order ASC`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var list []TerminalQuickReply
		for rows.Next() {
			item, err := scanTerminalQuickReply(rows)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		return list, rows.Err()
	}

	if s.terminalQuickReplies == nil {
		s.terminalQuickReplies = newTerminalQuickReplyStore()
	}
	s.terminalQuickReplies.RLock()
	defer s.terminalQuickReplies.RUnlock()

	list := make([]TerminalQuickReply, 0, len(s.terminalQuickReplies.items))
	for _, item := range s.terminalQuickReplies.items {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.After(list[j].CreatedAt)
		}
		return list[i].SortOrder < list[j].SortOrder
	})
	return list, nil
}

func (s *Server) terminalQuickReplyCreate(ctx context.Context, item TerminalQuickReply) (TerminalQuickReply, bool, error) {
	now := time.Now().UTC()
	item.Title = strings.TrimSpace(item.Title)
	item.Content = strings.TrimSpace(item.Content)
	item.Shortcut = normalizeTerminalQuickReplyShortcut(item.Shortcut)
	item.CreatedAt = now
	item.UpdatedAt = now
	if item.ID == "" {
		item.ID = "term-qr-" + db.GenerateUUID()
	}

	if s.db != nil {
		row := s.db.QueryRowContext(ctx,
			`INSERT INTO terminal_quick_replies (id, title, content, shortcut, sort_order, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, 0, $5, $6)
			 ON CONFLICT (id) DO NOTHING
			 RETURNING `+terminalQuickReplyColumns,
			item.ID, item.Title, item.Content, item.Shortcut, item.CreatedAt, item.UpdatedAt,
		)
		created, err := scanTerminalQuickReply(row)
		if err == nil {
			return created, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return TerminalQuickReply{}, false, err
		}
		// Idempotent replay (e.g. concurrent browser migration of the same local item).
		existingRow := s.db.QueryRowContext(ctx,
			`SELECT `+terminalQuickReplyColumns+` FROM terminal_quick_replies WHERE id = $1`,
			item.ID,
		)
		existing, getErr := scanTerminalQuickReply(existingRow)
		return existing, false, getErr
	}

	if s.terminalQuickReplies == nil {
		s.terminalQuickReplies = newTerminalQuickReplyStore()
	}
	s.terminalQuickReplies.Lock()
	defer s.terminalQuickReplies.Unlock()

	if existing, exists := s.terminalQuickReplies.items[item.ID]; exists {
		return existing, false, nil
	}
	s.terminalQuickReplies.items[item.ID] = item
	return item, true, nil
}

func (s *Server) terminalQuickReplyUpdate(ctx context.Context, id string, item TerminalQuickReply) (TerminalQuickReply, error) {
	now := time.Now().UTC()
	item.Title = strings.TrimSpace(item.Title)
	item.Content = strings.TrimSpace(item.Content)
	item.Shortcut = normalizeTerminalQuickReplyShortcut(item.Shortcut)
	item.UpdatedAt = now

	if s.db != nil {
		row := s.db.QueryRowContext(ctx,
			`UPDATE terminal_quick_replies SET title = $1, content = $2, shortcut = $3, updated_at = $4 WHERE id = $5 RETURNING `+terminalQuickReplyColumns,
			item.Title, item.Content, item.Shortcut, item.UpdatedAt, id,
		)
		return scanTerminalQuickReply(row)
	}

	if s.terminalQuickReplies == nil {
		s.terminalQuickReplies = newTerminalQuickReplyStore()
	}
	s.terminalQuickReplies.Lock()
	defer s.terminalQuickReplies.Unlock()

	existing, ok := s.terminalQuickReplies.items[id]
	if !ok {
		return TerminalQuickReply{}, sql.ErrNoRows
	}
	item.ID = id
	item.SortOrder = existing.SortOrder
	item.CreatedAt = existing.CreatedAt
	s.terminalQuickReplies.items[id] = item
	return item, nil
}

func (s *Server) terminalQuickReplyDelete(ctx context.Context, id string) error {
	if s.db != nil {
		res, err := s.db.ExecContext(ctx, `DELETE FROM terminal_quick_replies WHERE id = $1`, id)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return sql.ErrNoRows
		}
		return nil
	}

	if s.terminalQuickReplies == nil {
		s.terminalQuickReplies = newTerminalQuickReplyStore()
	}
	s.terminalQuickReplies.Lock()
	defer s.terminalQuickReplies.Unlock()

	if _, ok := s.terminalQuickReplies.items[id]; !ok {
		return sql.ErrNoRows
	}
	delete(s.terminalQuickReplies.items, id)
	return nil
}

// GET /api/v1/terminal/quick-replies
func (s *Server) handleListTerminalQuickReplies(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	items, err := s.terminalQuickReplyList(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not list quick replies")
		return
	}
	if items == nil {
		items = []TerminalQuickReply{}
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, http.StatusOK, map[string]any{
		"quick_replies": items,
		"total":         len(items),
	})
}

// POST /api/v1/terminal/quick-replies
func (s *Server) handleCreateTerminalQuickReply(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	var payload struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Content  string `json:"content"`
		Shortcut string `json:"shortcut"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	cleanID := strings.TrimSpace(payload.ID)
	if cleanID != "" && !validTerminalQuickReplyID.MatchString(cleanID) {
		respondJSONError(w, http.StatusBadRequest, "Invalid quick reply id")
		return
	}
	if err := validateTerminalQuickReply(payload.Title, payload.Content, payload.Shortcut); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, created, err := s.terminalQuickReplyCreate(r.Context(), TerminalQuickReply{
		ID:       cleanID,
		Title:    payload.Title,
		Content:  payload.Content,
		Shortcut: payload.Shortcut,
	})
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not save quick reply")
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	respondJSON(w, status, item)
}

// PUT/PATCH /api/v1/terminal/quick-replies/{id}
func (s *Server) handleUpdateTerminalQuickReply(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var payload struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Shortcut string `json:"shortcut"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if err := validateTerminalQuickReply(payload.Title, payload.Content, payload.Shortcut); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.terminalQuickReplyUpdate(r.Context(), id, TerminalQuickReply{
		Title:    payload.Title,
		Content:  payload.Content,
		Shortcut: payload.Shortcut,
	})
	if errors.Is(err, sql.ErrNoRows) {
		respondJSONError(w, http.StatusNotFound, "Quick reply not found")
		return
	}
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not update quick reply")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}

// DELETE /api/v1/terminal/quick-replies/{id}
func (s *Server) handleDeleteTerminalQuickReply(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	err := s.terminalQuickReplyDelete(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		respondJSONError(w, http.StatusNotFound, "Quick reply not found")
		return
	}
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not delete quick reply")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"ok": true})
}
