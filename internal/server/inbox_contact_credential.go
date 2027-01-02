package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

type inboxContactCredentialAction struct {
	ContactID       string `json:"contact_id,omitempty"`
	Label           string `json:"label"`
	Host            string `json:"host,omitempty"`
	Username        string `json:"username,omitempty"`
	Secret          string `json:"secret"`
	Notes           string `json:"notes,omitempty"`
	AuthorizationID string `json:"authorization_message_id"`
}

func parseInboxContactCredential(content string) (string, *inboxContactCredentialAction, error) {
	const marker = "```cuan-credential\n"
	normalized := strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n")
	start := strings.Index(normalized, marker)
	if start < 0 || strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, fmt.Errorf("invalid contact credential action")
	}
	for _, other := range []string{"```cuan-delegate", "```cuan-task", "```cuan-approval", "```cuan-memory"} {
		if strings.Contains(normalized, other) {
			return "", nil, fmt.Errorf("contact credential action cannot be combined with other actions")
		}
	}
	body := normalized[start+len(marker) : len(normalized)-3]
	var action inboxContactCredentialAction
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&action); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return "", nil, fmt.Errorf("invalid contact credential payload")
	}
	action.ContactID = strings.TrimSpace(action.ContactID)
	action.Label = strings.TrimSpace(action.Label)
	action.Host = strings.TrimSpace(action.Host)
	action.Username = strings.TrimSpace(action.Username)
	action.Secret = strings.TrimSpace(action.Secret)
	action.Notes = strings.TrimSpace(action.Notes)
	action.AuthorizationID = strings.TrimSpace(action.AuthorizationID)
	if action.ContactID != "" && !db.IsValidUUID(action.ContactID) {
		return "", nil, fmt.Errorf("invalid contact_id")
	}
	if err := validateContactCredential(action.Label, action.Host, action.Username, action.Notes, action.Secret, true); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(normalized[:start]), &action, nil
}

func (s *Server) applyInboxContactCredential(ctx context.Context, q db.InboxRequest, content string) string {
	if !strings.Contains(content, "```cuan-credential") {
		return content
	}
	fail := func(reason string) string { return "Contact credential was not saved: " + reason }
	if ctx.Err() != nil {
		return fail("the request was cancelled.")
	}
	_, action, err := parseInboxContactCredential(content)
	if err != nil {
		return fail(err.Error() + ".")
	}
	if action.AuthorizationID != q.MessageID || q.OwnerID == "" || q.AgentID == "" {
		return fail("an explicit owner instruction in this conversation is required.")
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return fail("conversation context is unavailable.")
	}
	authorized := false
	for _, m := range messages {
		if m.ID == q.MessageID && m.AuthorType == "user" && !m.CreatedAt.After(q.CreatedAt) {
			authorized = true
			break
		}
	}
	accepted := false
	if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		if requests, e := store.ListInboxRequests(ctx, q.RoomID); e == nil {
			for _, r := range requests {
				if r.MessageID == q.MessageID && r.OwnerID == q.OwnerID && r.AgentID == q.AgentID && (r.State == "queued" || r.State == "running" || r.State == "completed") {
					accepted = true
				}
			}
		}
	}
	if !authorized || !accepted {
		return fail("please explicitly ask me to save this credential for a specific contact.")
	}

	var contact CRMContact
	roomContact, hasRoomContact := s.findContactForRoom(ctx, q.RoomID)
	if hasRoomContact && (action.ContactID == "" || action.ContactID == roomContact.ID) {
		contact = roomContact
	} else {
		contacts, listErr := s.crmList(ctx)
		if listErr != nil {
			return fail("contacts are unavailable.")
		}
		eligible := make([]db.ProjectMessage, 0, len(messages))
		for _, message := range messages {
			if !message.CreatedAt.After(q.CreatedAt) {
				eligible = append(eligible, message)
			}
		}
		matched := matchingInboxMemoryContacts(contacts, q, eligible)
		if len(matched) != 1 || (action.ContactID != "" && matched[0].ID != action.ContactID) {
			return fail("the contact is ambiguous. Please open the customer's chat or provide the exact name or email.")
		}
		found, findErr := s.crmFind(ctx, matched[0].ID)
		if findErr != nil {
			return fail("the contact could not be found.")
		}
		contact = found
	}

	ciphertext, err := agent.EncryptCredential(action.Secret)
	if err != nil {
		return fail("encryption failed.")
	}
	now := time.Now().UTC()

	// Update in place if a credential with the same label already exists on this
	// contact, so chat requests like "update password VPS Dracin" stay clean.
	var existing *ContactCredential
	if creds, listErr := s.credentialList(ctx, contact.ID); listErr == nil {
		for i := range creds {
			if strings.EqualFold(strings.TrimSpace(creds[i].Label), action.Label) {
				existing = &creds[i]
				break
			}
		}
	}

	verb := "Saved"
	if existing != nil {
		existing.Label = action.Label
		if action.Host != "" {
			existing.Host = action.Host
		}
		if action.Username != "" {
			existing.Username = action.Username
		}
		if action.Notes != "" {
			existing.Notes = action.Notes
		}
		existing.SecretCiphertext = ciphertext
		existing.UpdatedAt = now
		if _, err := s.credentialUpdate(ctx, *existing); err != nil {
			return fail("storage is unavailable. Check Contacts before retrying.")
		}
		verb = "Updated"
	} else {
		_, err = s.credentialSave(ctx, ContactCredential{
			ID:               delegationMessageID("contact-credential:" + q.RoomID + ":" + q.RequestID),
			ContactID:        contact.ID,
			Label:            action.Label,
			Host:             action.Host,
			Username:         action.Username,
			SecretCiphertext: ciphertext,
			Notes:            action.Notes,
			RecordedBy:       "Agent: " + q.AgentID,
			CreatedAt:        now,
			UpdatedAt:        now,
		})
		if err != nil {
			return fail("storage is unavailable or this request has already been saved. Check Contacts before retrying.")
		}
	}

	name := contact.Name
	if name == "" {
		name = contact.Email
	}
	name = strings.NewReplacer("[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_").Replace(name)
	meta := []string{}
	if action.Host != "" {
		meta = append(meta, "host: `"+action.Host+"`")
	}
	if action.Username != "" {
		meta = append(meta, "user: `"+action.Username+"`")
	}
	detail := ""
	if len(meta) > 0 {
		detail = " (" + strings.Join(meta, ", ") + ")"
	}
	// Never echo the plaintext secret in the confirmation message.
	return fmt.Sprintf("%s encrypted credential **%s**%s to [%s](/contacts?contact=%s). The secret is stored encrypted and hidden from chat.", verb, action.Label, detail, name, contact.ID)
}

// inboxContactCredentialContext exposes saved CRM credential metadata (never
// plaintext secrets) to the coordinator for the contact bound to this room.
func (s *Server) inboxContactCredentialContext(ctx context.Context, q db.InboxRequest) string {
	if q.OwnerID == "" || q.AgentID == "" {
		return ""
	}
	summary := s.formatContactCredentialSummary(ctx, q.RoomID)
	if summary == "" {
		return ""
	}
	return "\n" + summary + "\n"
}
