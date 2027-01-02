package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

// ContactCredential stores customer access credentials encrypted at rest using
// the same AES-GCM vault helper as provider credentials. Plaintext secrets are
// never returned in list/create/update responses, search, logs, or notifications.
type ContactCredential struct {
	ID               string     `json:"id"`
	ContactID        string     `json:"contact_id"`
	Label            string     `json:"label"`
	Host             string     `json:"host"`
	Username         string     `json:"username"`
	HasSecret        bool       `json:"has_secret"`
	SecretCiphertext string     `json:"-"`
	Notes            string     `json:"notes"`
	RecordedBy       string     `json:"recorded_by"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	DeletedAt        *time.Time `json:"-"`
}

const credentialColumns = `id,contact_id,label,host,username,secret_ciphertext,notes,recorded_by,created_at,updated_at,deleted_at`

func scanCredential(row interface{ Scan(...any) error }) (ContactCredential, error) {
	var c ContactCredential
	err := row.Scan(&c.ID, &c.ContactID, &c.Label, &c.Host, &c.Username, &c.SecretCiphertext, &c.Notes, &c.RecordedBy, &c.CreatedAt, &c.UpdatedAt, &c.DeletedAt)
	if err == nil {
		c.HasSecret = strings.TrimSpace(c.SecretCiphertext) != ""
	}
	return c, err
}

func validateContactCredential(label, host, username, notes, secret string, requireSecret bool) error {
	if n := utf8.RuneCountInString(label); n < 1 || n > 120 {
		return errors.New("Label must be 1–120 characters")
	}
	if utf8.RuneCountInString(host) > 255 {
		return errors.New("Host must be at most 255 characters")
	}
	if utf8.RuneCountInString(username) > 255 {
		return errors.New("Username must be at most 255 characters")
	}
	if utf8.RuneCountInString(notes) > 2000 {
		return errors.New("Notes must be at most 2000 characters")
	}
	if requireSecret && strings.TrimSpace(secret) == "" {
		return errors.New("Secret / password is required")
	}
	return nil
}

func sortCredentials(items []ContactCredential) {
	sort.Slice(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return items[i].ID > items[j].ID
	})
}

func (s *Server) credentialList(ctx context.Context, contactID string) ([]ContactCredential, error) {
	out := []ContactCredential{}
	if s.db != nil {
		rows, err := s.db.QueryContext(ctx, `SELECT `+credentialColumns+` FROM contact_credentials WHERE contact_id::text=$1 AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT 50`, contactID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCredential(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	for _, c := range s.crm.credentials {
		if c.ContactID == contactID && c.DeletedAt == nil {
			out = append(out, c)
		}
	}
	sortCredentials(out)
	return out, nil
}

func (s *Server) credentialFind(ctx context.Context, contactID, credID string) (ContactCredential, error) {
	if s.db != nil {
		return scanCredential(s.db.QueryRowContext(ctx, `SELECT `+credentialColumns+` FROM contact_credentials WHERE id::text=$1 AND contact_id::text=$2 AND deleted_at IS NULL`, credID, contactID))
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	c, ok := s.crm.credentials[credID]
	if !ok || c.ContactID != contactID || c.DeletedAt != nil {
		return ContactCredential{}, sql.ErrNoRows
	}
	return c, nil
}

func (s *Server) credentialSave(ctx context.Context, c ContactCredential) (ContactCredential, error) {
	if s.db != nil {
		_, err := s.db.ExecContext(ctx, `INSERT INTO contact_credentials(id,contact_id,label,host,username,secret_ciphertext,notes,recorded_by,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$9)`,
			c.ID, c.ContactID, c.Label, c.Host, c.Username, c.SecretCiphertext, c.Notes, c.RecordedBy, c.CreatedAt)
		if err != nil {
			return ContactCredential{}, err
		}
		c.HasSecret = strings.TrimSpace(c.SecretCiphertext) != ""
		return c, nil
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	if s.crm.credentials == nil {
		s.crm.credentials = map[string]ContactCredential{}
	}
	c.HasSecret = strings.TrimSpace(c.SecretCiphertext) != ""
	s.crm.credentials[c.ID] = c
	return c, nil
}

func (s *Server) credentialUpdate(ctx context.Context, c ContactCredential) (ContactCredential, error) {
	if s.db != nil {
		res, err := s.db.ExecContext(ctx, `UPDATE contact_credentials SET label=$1,host=$2,username=$3,secret_ciphertext=$4,notes=$5,updated_at=$6 WHERE id::text=$7 AND contact_id::text=$8 AND deleted_at IS NULL`,
			c.Label, c.Host, c.Username, c.SecretCiphertext, c.Notes, c.UpdatedAt, c.ID, c.ContactID)
		if err != nil {
			return ContactCredential{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ContactCredential{}, sql.ErrNoRows
		}
		c.HasSecret = strings.TrimSpace(c.SecretCiphertext) != ""
		return c, nil
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	existing, ok := s.crm.credentials[c.ID]
	if !ok || existing.ContactID != c.ContactID || existing.DeletedAt != nil {
		return ContactCredential{}, sql.ErrNoRows
	}
	c.HasSecret = strings.TrimSpace(c.SecretCiphertext) != ""
	s.crm.credentials[c.ID] = c
	return c, nil
}

func (s *Server) credentialDelete(ctx context.Context, contactID, credID string, now time.Time) error {
	if s.db != nil {
		res, err := s.db.ExecContext(ctx, `UPDATE contact_credentials SET deleted_at=$1,updated_at=$1 WHERE id::text=$2 AND contact_id::text=$3 AND deleted_at IS NULL`, now, credID, contactID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	c, ok := s.crm.credentials[credID]
	if !ok || c.ContactID != contactID || c.DeletedAt != nil {
		return sql.ErrNoRows
	}
	c.DeletedAt = &now
	c.UpdatedAt = now
	s.crm.credentials[credID] = c
	return nil
}

func (s *Server) handleContactCredentials(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	contactID := strings.TrimSpace(chi.URLParam(r, "id"))
	if !db.IsValidUUID(contactID) {
		respondJSONError(w, http.StatusBadRequest, "invalid contact id")
		return
	}
	if _, err := s.crmFind(r.Context(), contactID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondJSONError(w, http.StatusNotFound, "contact not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to load contact")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		items, err := s.credentialList(r.Context(), contactID)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to load credentials")
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	var req struct {
		Label    string `json:"label"`
		Host     string `json:"host"`
		Username string `json:"username"`
		Secret   string `json:"secret"`
		Notes    string `json:"notes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	label := strings.TrimSpace(req.Label)
	host := strings.TrimSpace(req.Host)
	username := strings.TrimSpace(req.Username)
	notes := strings.TrimSpace(req.Notes)
	secret := strings.TrimSpace(req.Secret)
	if err := validateContactCredential(label, host, username, notes, secret, true); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ciphertext, err := agent.EncryptCredential(secret)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to encrypt credential")
		return
	}
	now := time.Now().UTC()
	saved, err := s.credentialSave(r.Context(), ContactCredential{
		ID:               db.GenerateUUID(),
		ContactID:        contactID,
		Label:            label,
		Host:             host,
		Username:         username,
		SecretCiphertext: ciphertext,
		Notes:            notes,
		RecordedBy:       "owner",
		CreatedAt:        now,
		UpdatedAt:        now,
	})
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to save credential")
		return
	}
	respondJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleContactCredentialChange(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	contactID := strings.TrimSpace(chi.URLParam(r, "id"))
	credID := strings.TrimSpace(chi.URLParam(r, "credID"))
	if !db.IsValidUUID(contactID) || !db.IsValidUUID(credID) {
		respondJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodDelete {
		if err := s.credentialDelete(r.Context(), contactID, credID, time.Now().UTC()); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				respondJSONError(w, http.StatusNotFound, "credential not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to delete credential")
			return
		}
		respondJSON(w, http.StatusOK, map[string]bool{"deleted": true})
		return
	}
	existing, err := s.credentialFind(r.Context(), contactID, credID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondJSONError(w, http.StatusNotFound, "credential not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to load credential")
		return
	}
	var req struct {
		Label    *string `json:"label"`
		Host     *string `json:"host"`
		Username *string `json:"username"`
		Secret   *string `json:"secret"`
		Notes    *string `json:"notes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Label != nil {
		existing.Label = strings.TrimSpace(*req.Label)
	}
	if req.Host != nil {
		existing.Host = strings.TrimSpace(*req.Host)
	}
	if req.Username != nil {
		existing.Username = strings.TrimSpace(*req.Username)
	}
	if req.Notes != nil {
		existing.Notes = strings.TrimSpace(*req.Notes)
	}
	newSecret := ""
	if req.Secret != nil {
		newSecret = strings.TrimSpace(*req.Secret)
	}
	if err := validateContactCredential(existing.Label, existing.Host, existing.Username, existing.Notes, newSecret, false); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if newSecret != "" {
		ciphertext, err := agent.EncryptCredential(newSecret)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to encrypt credential")
			return
		}
		existing.SecretCiphertext = ciphertext
	}
	existing.UpdatedAt = time.Now().UTC()
	updated, err := s.credentialUpdate(r.Context(), existing)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to update credential")
		return
	}
	respondJSON(w, http.StatusOK, updated)
}

func (s *Server) handleContactCredentialReveal(w http.ResponseWriter, r *http.Request) {
	if s.accountOwner(w, r) == "" {
		return
	}
	contactID := strings.TrimSpace(chi.URLParam(r, "id"))
	credID := strings.TrimSpace(chi.URLParam(r, "credID"))
	if !db.IsValidUUID(contactID) || !db.IsValidUUID(credID) {
		respondJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	existing, err := s.credentialFind(r.Context(), contactID, credID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondJSONError(w, http.StatusNotFound, "credential not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to load credential")
		return
	}
	secret, err := agent.DecryptCredential(existing.SecretCiphertext)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to decrypt credential")
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"secret": secret})
}

// findContactForRoom resolves the CRM contact linked to a customer chat room.
func (s *Server) findContactForRoom(ctx context.Context, roomID string) (CRMContact, bool) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return CRMContact{}, false
	}
	if s.db != nil {
		c, err := scanCRM(s.db.QueryRowContext(ctx, `SELECT `+crmColumns+` FROM crm_contacts WHERE session_uuid::text=$1 LIMIT 1`, roomID))
		if err != nil {
			return CRMContact{}, false
		}
		return c, true
	}
	s.crm.Lock()
	defer s.crm.Unlock()
	for _, c := range s.crm.contacts {
		if c.SessionUUID == roomID {
			return c, true
		}
	}
	return CRMContact{}, false
}

// handleTaskAgentContactCredentials lists saved CRM credential metadata
// strictly scoped to the contact bound to the task's SourceRoomID. Plaintext
// secrets are never included in list responses.
func (s *Server) handleTaskAgentContactCredentials(w http.ResponseWriter, r *http.Request) {
	_, detail, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	contact, found := s.findContactForRoom(r.Context(), detail.SourceRoomID)
	if !found {
		respondJSON(w, http.StatusOK, map[string]any{"items": []ContactCredential{}})
		return
	}
	items, err := s.credentialList(r.Context(), contact.ID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to load credentials")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"contact_id": contact.ID, "items": items})
}

// handleTaskAgentContactCredentialReveal decrypts a single CRM credential
// strictly scoped to the contact bound to the task's SourceRoomID.
func (s *Server) handleTaskAgentContactCredentialReveal(w http.ResponseWriter, r *http.Request) {
	_, detail, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	credID := strings.TrimSpace(chi.URLParam(r, "credID"))
	if !db.IsValidUUID(credID) {
		respondJSONError(w, http.StatusBadRequest, "invalid credential id")
		return
	}
	contact, found := s.findContactForRoom(r.Context(), detail.SourceRoomID)
	if !found {
		respondJSONError(w, http.StatusNotFound, "credential not found")
		return
	}
	existing, err := s.credentialFind(r.Context(), contact.ID, credID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondJSONError(w, http.StatusNotFound, "credential not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to load credential")
		return
	}
	secret, err := agent.DecryptCredential(existing.SecretCiphertext)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to decrypt credential")
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{
		"id":       existing.ID,
		"label":    existing.Label,
		"host":     existing.Host,
		"username": existing.Username,
		"secret":   secret,
	})
}

// formatContactCredentialSummary lists saved CRM credential metadata (never
// plaintext secrets!) so a worker executing an Owner-authorized customer task
// knows what access records exist on the contact and how to fetch them safely.
func (s *Server) formatContactCredentialSummary(ctx context.Context, roomID string) string {
	contact, ok := s.findContactForRoom(ctx, roomID)
	if !ok {
		return ""
	}
	creds, err := s.credentialList(ctx, contact.ID)
	if err != nil || len(creds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Customer Contact Access (CRM)\n")
	for _, c := range creds {
		parts := []string{c.Label}
		if c.Host != "" {
			parts = append(parts, "host="+c.Host)
		}
		if c.Username != "" {
			parts = append(parts, "user="+c.Username)
		}
		b.WriteString("- " + strings.Join(parts, " | ") + " (contact " + contact.ID + ", credential_id=" + c.ID + ")\n")
		if c.Notes != "" {
			b.WriteString("  Notes: " + c.Notes + "\n")
		}
	}
	b.WriteString("To read/reveal a secret at runtime:\n")
	b.WriteString("- Preferred MCP tools: `list_current_task_contact_credentials` and `reveal_current_task_contact_credential` (pass `credential_id`)\n")
	b.WriteString("- HTTP fallback (with CUAN_TASK_CAPABILITY_JSON `api` and Bearer `token`): `GET <api>/contact-credentials` / `POST <api>/contact-credentials/<credential_id>/reveal`\n")
	b.WriteString("Credential hygiene: never print, log, echo, commit, or include the revealed secret in chat replies, task summaries, or diffs.")
	return strings.TrimRight(b.String(), "\n")
}
