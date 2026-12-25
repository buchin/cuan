package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/buchin/cuan/internal/db"
)

// InboxPromptOption defines an individual choice button in a prompt card.
type InboxPromptOption struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Variant string `json:"variant,omitempty"` // "primary" | "outline" | "ghost"
}

// InboxPromptInput declares a native HTML input control rendered inline
// inside a prompt card so non-developer users can pick dates, times, ranges,
// numbers, emails, URLs, or passwords directly instead of typing free-form text.
type InboxPromptInput struct {
	Type        string `json:"type"`                   // "text" | "password" | "number" | "email" | "url" | "date" | "time" | "datetime-local" | "datetime-range"
	Label       string `json:"label,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Min         string `json:"min,omitempty"`
	Max         string `json:"max,omitempty"`
	Step        string `json:"step,omitempty"`
	StartLabel  string `json:"start_label,omitempty"`  // for datetime-range
	EndLabel    string `json:"end_label,omitempty"`    // for datetime-range
	MaxHours    int    `json:"max_hours,omitempty"`    // for datetime-range validation
	SubmitLabel string `json:"submit_label,omitempty"`
}

// InboxPromptChoices represents interactive discrete options and/or a typed
// native HTML input control presented to the user.
type InboxPromptChoices struct {
	Question   string              `json:"question,omitempty"`
	Options    []InboxPromptOption `json:"options,omitempty"`
	AllowOther bool                `json:"allow_other,omitempty"`
	Input      *InboxPromptInput   `json:"input,omitempty"`
}

func isAllowedPromptInputType(t string) bool {
	switch t {
	case "text", "password", "number", "email", "url", "date", "time", "datetime-local", "datetime-range":
		return true
	default:
		return false
	}
}

func normalizeInboxPromptInput(in *InboxPromptInput) *InboxPromptInput {
	if in == nil {
		return nil
	}
	in.Type = strings.ToLower(strings.TrimSpace(in.Type))
	if !isAllowedPromptInputType(in.Type) {
		return nil
	}
	in.Label = strings.TrimSpace(in.Label)
	in.Placeholder = strings.TrimSpace(in.Placeholder)
	in.Min = strings.TrimSpace(in.Min)
	in.Max = strings.TrimSpace(in.Max)
	in.Step = strings.TrimSpace(in.Step)
	in.StartLabel = strings.TrimSpace(in.StartLabel)
	in.EndLabel = strings.TrimSpace(in.EndLabel)
	in.SubmitLabel = strings.TrimSpace(in.SubmitLabel)
	if len([]rune(in.Label)) > 80 || len([]rune(in.Placeholder)) > 120 ||
		len([]rune(in.StartLabel)) > 60 || len([]rune(in.EndLabel)) > 60 ||
		len([]rune(in.SubmitLabel)) > 40 {
		return nil
	}
	if in.MaxHours < 0 || in.MaxHours > 8760 {
		in.MaxHours = 0
	}
	return in
}

func splitInboxPromptChoices(author, content string) (string, *InboxPromptChoices) {
	if author != "agent" {
		return content, nil
	}
	const marker = "```cuan-prompt\n"
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.LastIndex(trimmed, marker)
	if start < 0 || !strings.HasSuffix(trimmed, "```") || strings.Count(trimmed, marker) != 1 {
		return content, nil
	}
	raw := strings.TrimSpace(trimmed[start+len(marker) : len(trimmed)-3])
	if len(raw) > 32000 {
		return content, nil
	}
	var p InboxPromptChoices
	if json.Unmarshal([]byte(raw), &p) != nil {
		return content, nil
	}
	if p.Input != nil {
		p.Input = normalizeInboxPromptInput(p.Input)
		if p.Input == nil {
			return content, nil
		}
	}
	if (len(p.Options) == 0 && p.Input == nil) || len(p.Options) > 8 {
		return content, nil
	}
	for i := range p.Options {
		p.Options[i].Label = strings.TrimSpace(p.Options[i].Label)
		if p.Options[i].Label == "" || len([]rune(p.Options[i].Label)) > 80 {
			return content, nil
		}
		if p.Options[i].ID == "" {
			p.Options[i].ID = fmt.Sprintf("opt_%d", i+1)
		}
	}
	return strings.TrimSpace(trimmed[:start]), &p
}

func normalizePromptChoiceText(text string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(text))), " ")
}

// inboxSelectedPromptChoice reports whether the owner's current message
// exactly selects an option from the most recent agent prompt-choice card in
// this room. Chip clicks send the option label verbatim as the owner message,
// so an exact normalized match against the stored card is a deterministic
// selection signal; no reply wording is inferred. It returns the selected
// option's label.
func (s *Server) inboxSelectedPromptChoice(ctx context.Context, q db.InboxRequest) (string, bool) {
	if s.projectStudioRepo == nil || q.MessageID == "" {
		return "", false
	}
	message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || message == nil || message.RoomID != q.RoomID || message.AuthorType != "user" {
		return "", false
	}
	text, _ := decodeAttachmentMessage(message.Content)
	selected := normalizePromptChoiceText(text)
	if selected == "" {
		return "", false
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return "", false
	}
	ordered := append([]db.ProjectMessage(nil), messages...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].ID < ordered[j].ID
		}
		return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
	})
	var preceding *db.ProjectMessage
	found := false
	for i := range ordered {
		m := &ordered[i]
		if m.ID == message.ID || matchMessageID(m.ID, message.ID) {
			found = true
			break
		}
		if m.AuthorType == "agent" {
			preceding = m
		}
	}
	if !found || preceding == nil {
		return "", false
	}
	content, _ := decodeAttachmentMessage(preceding.Content)
	_, choices := splitInboxPromptChoices(preceding.AuthorType, content)
	if choices == nil {
		return "", false
	}
	for _, option := range choices.Options {
		if normalizePromptChoiceText(option.Label) == selected || normalizePromptChoiceText(option.ID) == selected {
			return option.Label, true
		}
	}
	return "", false
}
