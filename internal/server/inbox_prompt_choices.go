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

// splitMessagePromptChoices prefers the structured DB prompt_choices column
// when present and falls back to legacy ```cuan-prompt markdown fences for
// older messages.
func splitMessagePromptChoices(author, content string, stored []byte) (string, *InboxPromptChoices) {
	if author == "agent" && len(stored) > 0 {
		var p InboxPromptChoices
		if json.Unmarshal(stored, &p) == nil && (len(p.Options) > 0 || p.Input != nil) {
			clean, _ := splitInboxPromptChoices(author, content)
			return clean, &p
		}
	}
	return splitInboxPromptChoices(author, content)
}

func splitInboxPromptChoices(author, content string) (string, *InboxPromptChoices) {
	if author != "agent" {
		return content, nil
	}
	const marker = "```cuan-prompt\n"
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.LastIndex(trimmed, marker)
	if start < 0 || strings.Count(trimmed, marker) != 1 {
		return content, nil
	}
	bodyStart := start + len(marker)
	relEnd := strings.Index(trimmed[bodyStart:], "\n```")
	if relEnd < 0 {
		return content, nil
	}
	bodyEnd := bodyStart + relEnd
	afterStart := bodyEnd + len("\n```")
	if afterStart < len(trimmed) && trimmed[afterStart] != '\n' && trimmed[afterStart] != ' ' {
		return content, nil
	}
	raw := strings.TrimSpace(trimmed[bodyStart:bodyEnd])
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
	before := strings.TrimSpace(trimmed[:start])
	after := strings.TrimSpace(trimmed[afterStart:])
	clean := before
	if after != "" {
		if clean != "" {
			clean += "\n\n" + after
		} else {
			clean = after
		}
	}
	return clean, &p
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
	option, ok := s.inboxSelectedPromptChoiceOption(ctx, q)
	if !ok {
		return "", false
	}
	return option.Label, true
}

func (s *Server) inboxSelectedPromptChoiceOption(ctx context.Context, q db.InboxRequest) (InboxPromptOption, bool) {
	if s.projectStudioRepo == nil || q.MessageID == "" {
		return InboxPromptOption{}, false
	}
	message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || message == nil || message.RoomID != q.RoomID || message.AuthorType != "user" {
		return InboxPromptOption{}, false
	}
	text, _ := decodeAttachmentMessage(message.Content)
	selected := normalizePromptChoiceText(text)
	if selected == "" {
		return InboxPromptOption{}, false
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, q.RoomID)
	if err != nil {
		return InboxPromptOption{}, false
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
		return InboxPromptOption{}, false
	}
	content, _ := decodeAttachmentMessage(preceding.Content)
	_, choices := splitMessagePromptChoices(preceding.AuthorType, content, preceding.PromptChoices)
	if choices == nil {
		return InboxPromptOption{}, false
	}
	for _, option := range choices.Options {
		if normalizePromptChoiceText(option.Label) == selected || normalizePromptChoiceText(option.ID) == selected {
			return option, true
		}
	}
	return InboxPromptOption{}, false
}

const (
	nextOptionsStopID      = "stop_here"
	nextOptionsStopLabelID = "Cukup, berhenti di sini"
	nextOptionsStopLabelEN = "That's enough, stop here"
)

// nextOptionsQualityRule is the single source of truth shared by both
// inbox_review_evaluation and inbox_post_done prompts so follow-up option
// quality stays consistent without duplicating prompt prose.
const nextOptionsQualityRule = `Order next_options from highest immediate business value first (actions that solve the user's real goal over extra audits), with variant="primary" on the single highest-value #1 option and "(rekomendasi)" / "(recommended)" appended to its label, and variant="outline" on alternatives; keep labels <= 80 chars, use direct action verbs (e.g. "Clean up ...", "Fix ..."), avoid vague/bureaucratic phrasing (e.g. "review retention policy"), and avoid git/technical jargon. Do not offer generic options to re-check or re-verify what was just completed, do not invent speculative "if any" / "check elsewhere" follow-ups, and after an audit/check finds issues offer a concrete fix/cleanup action as #1 instead of another check; only suggest options grounded in real findings or concrete needs, otherwise return []. The server automatically appends a stop option ("Cukup, berhenti di sini" / "That's enough, stop here"), so do not add one manually.`

// formatNextOptionsPromptFence converts structured coordinator next_options
// into a calm cuan-prompt fence with an automatic stop option. Returns "" when
// no options were provided so callers never invent boilerplate choices.
func formatNextOptionsPromptFence(options []InboxPromptOption, lang string) string {
	if len(options) == 0 {
		return ""
	}
	cleaned := make([]InboxPromptOption, 0, 4)
	hasPrimary := false
	hasStop := false
	for _, opt := range options {
		id := strings.TrimSpace(opt.ID)
		if id == nextOptionsStopID {
			hasStop = true
			continue
		}
		label := strings.TrimSpace(opt.Label)
		if label == "" || len([]rune(label)) > 80 {
			continue
		}
		if len(cleaned) >= 3 {
			continue
		}
		if id == "" {
			id = fmt.Sprintf("next_%d", len(cleaned)+1)
		}
		variant := strings.ToLower(strings.TrimSpace(opt.Variant))
		if variant == "primary" {
			if hasPrimary {
				variant = "outline"
			} else {
				hasPrimary = true
			}
		} else if variant != "ghost" {
			variant = "outline"
		}
		cleaned = append(cleaned, InboxPromptOption{ID: id, Label: label, Variant: variant})
	}
	if len(cleaned) == 0 && !hasStop {
		return ""
	}
	stopLabel := nextOptionsStopLabelEN
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "id") {
		stopLabel = nextOptionsStopLabelID
	}
	cleaned = append(cleaned, InboxPromptOption{
		ID:      nextOptionsStopID,
		Label:   stopLabel,
		Variant: "ghost",
	})
	raw, err := json.Marshal(InboxPromptChoices{
		Options:    cleaned,
		AllowOther: false,
	})
	if err != nil {
		return ""
	}
	return "\n\n```cuan-prompt\n" + string(raw) + "\n```"
}

// formatNextOptionsOrStopFence converts structured next_options into a
// cuan-prompt fence with stop_here automatically appended, or emits a
// stop_here-only fence when no options remain. Use this on terminal done or
// blocked surfaces so non-customer Inbox rooms never end as buttonless
// dead-ends.
func formatNextOptionsOrStopFence(options []InboxPromptOption, lang string) string {
	if fence := formatNextOptionsPromptFence(options, lang); fence != "" {
		return fence
	}
	return formatNextOptionsPromptFence([]InboxPromptOption{{ID: nextOptionsStopID}}, lang)
}

// populateMessagePromptChoices extracts any trailing cuan-prompt fence from
// msg.Content into the structured msg.PromptChoices JSONB field so new
// messages persist choices structurally while remaining compatible with older
// readers.
func populateMessagePromptChoices(msg *db.ProjectMessage) {
	if msg == nil || len(msg.PromptChoices) > 0 {
		return
	}
	_, choices := splitInboxPromptChoices(msg.AuthorType, msg.Content)
	if choices == nil || (len(choices.Options) == 0 && choices.Input == nil) {
		return
	}
	if raw, err := json.Marshal(choices); err == nil {
		msg.PromptChoices = raw
	}
}
