package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// InboxPromptOption defines an individual choice button in a prompt card.
type InboxPromptOption struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Title   string `json:"title,omitempty"`
	Reason  string `json:"reason,omitempty"`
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
		if p.Options[i].Label == "" {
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
	nextOptionsStopID             = "stop_here"
	nextOptionsStopLabelID        = "Cukup, berhenti di sini"
	nextOptionsStopLabelEN        = "That's enough, stop here"
	nextOptionsResolveLabelID     = "Tandai selesai"
	nextOptionsResolveLabelEN     = "Mark resolved"
	nextOptionsDoAllID            = "do_all"
	nextOptionsDoAllLabelID       = "Kerjakan semua"
	nextOptionsDoAllLabelEN       = "Do all"
	nextOptionsOpenBlockedLabelID = "Bereskan: "
	nextOptionsOpenBlockedLabelEN = "Unblock: "
	nextOptionsStartBacklogLabelID = "Kerjakan: "
	nextOptionsStartBacklogLabelEN = "Start: "
	nextOptionsStartBacklogPrefix = "start_backlog:"
	nextOptionsOpenBlockedPrefix  = "open_blocked:"
)

// nextOptionsQualityRule is the single source of truth shared by both
// inbox_review_evaluation and inbox_post_done prompts so follow-up option
// quality stays consistent without duplicating prompt prose.
const nextOptionsQualityRule = `Strict priority order: (1) Security, reliability, data safety & active production risks FIRST (e.g. breaches, auth/secret/RCE exposure, data loss/backup gaps, disk >=80%, outages, failing live flows, critical blocked tasks) — NEVER recommend cosmetics, copy polish, or marketing/demo posts above an active security, reliability, or data-safety risk; (2) Core product capability, cost/performance (AI quota spikes, slow UX), or unblocking user value; (3) UX polish or growth/marketing only once production is secure, reliable, and affordable. Order next_options from highest value first, with variant="primary" on the single #1 option, "(rekomendasi)" / "(recommended)" appended to its label, and a concise 1-sentence plain-language "reason" (max 120 chars, no jargon) explaining why it matters to security, reliability, or the user's business goal (not why it makes code tidier); use variant="outline" on alternatives. Prefer complete, end-to-end executable outcomes (implement/fix + verify in one task) over thin read-only micro-steps (like "review prerequisites", "audit again", or "write another plan") whenever prior audit evidence already identifies the gap. Keep housekeeping and minor technical chores (branch reconciliation, internal doc checks, full rebuilds, minor copy polish, small refactors) between SM and Dev — NEVER put them as PO next_options unless they directly threaten users, security, or reliability. Offer 2-3 distinct, meaningful options (covering full execution vs focused/safer alternative) instead of thin single micro-steps. Keep labels short and scannable in plain everyday PO language (2-5 words, max 45 chars). Do not offer generic options to re-check or re-verify what was just completed. The server automatically appends a stop/resolve option, so do not add one manually.`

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
		if id == nextOptionsDoAllID {
			continue
		}
		label := strings.TrimSpace(opt.Label)
		if label == "" {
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
		reason := strings.TrimSpace(opt.Reason)
		if runes := []rune(reason); len(runes) > 160 {
			reason = string(runes[:157]) + "..."
		}
		cleaned = append(cleaned, InboxPromptOption{ID: id, Label: label, Title: strings.TrimSpace(opt.Title), Reason: reason, Variant: variant})
	}
	if len(cleaned) == 0 && !hasStop {
		return ""
	}
	isID := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "id")
	actionableCount := 0
	for _, opt := range cleaned {
		if opt.ID == "retry_task" || strings.HasPrefix(opt.ID, nextOptionsOpenBlockedPrefix) {
			continue
		}
		actionableCount++
	}
	if actionableCount >= 2 {
		doAllLabel := nextOptionsDoAllLabelEN
		if isID {
			doAllLabel = nextOptionsDoAllLabelID
		}
		cleaned = append(cleaned, InboxPromptOption{
			ID:      nextOptionsDoAllID,
			Label:   doAllLabel,
			Variant: "outline",
		})
	}
	stopLabel := nextOptionsStopLabelEN
	if isID {
		stopLabel = nextOptionsStopLabelID
	}
	if len(cleaned) == 0 {
		stopLabel = nextOptionsResolveLabelEN
		if isID {
			stopLabel = nextOptionsResolveLabelID
		}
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

func promptOptionReason(t *task.TaskItemResponse) string {
	if t == nil {
		return ""
	}
	if s := strings.Join(strings.Fields(strings.TrimSpace(t.Summary)), " "); s != "" {
		return s
	}
	for _, line := range strings.Split(t.Instructions, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "Cuan managed delegation") || strings.HasPrefix(trimmed, "Approved scope digest:") || strings.HasPrefix(trimmed, "Publication policy contract:") || strings.HasPrefix(trimmed, "Active Phase:") {
			continue
		}
		if r := []rune(trimmed); len(r) > 220 {
			return string(r[:219]) + "…"
		}
		return trimmed
	}
	return ""
}

func truncatePromptLabel(prefix, title string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(title)), " ")
	if clean == "" {
		return ""
	}
	return prefix + clean
}

// formatTaskNextOptionsFence renders structured next_options into a cuan-prompt
// fence with stop_here automatically appended, falling back to real project
// board options (blocked tasks, then backlog tasks ordered by priority) when
// no actionable options were supplied.
func (s *Server) formatTaskNextOptionsFence(ctx context.Context, projectID, excludeTaskID string, options []InboxPromptOption, lang string) string {
	hasActionable := false
	for _, opt := range options {
		id := strings.TrimSpace(opt.ID)
		if id != "" && id != nextOptionsStopID {
			hasActionable = true
			break
		}
	}
	if !hasActionable && s != nil {
		if fallback := s.resolveFallbackNextOptions(ctx, projectID, excludeTaskID, lang); len(fallback) > 0 {
			return formatNextOptionsOrStopFence(fallback, lang)
		}
	}
	return formatNextOptionsOrStopFence(options, lang)
}

func backlogPriorityRank(priority string) int {
	switch strings.ToLower(strings.TrimSpace(priority)) {
	case "urgent":
		return 4
	case "high":
		return 3
	case "normal", "":
		return 2
	case "low":
		return 1
	default:
		return 2
	}
}

// resolveFallbackNextOptions surfaces real, non-speculative next steps from the
// project board when a completed task has no direct review/diff findings:
//  1. Up to 2 active blocked tasks in the same project (open_blocked:<id>)
//  2. Otherwise up to 2 backlog tasks with no active attempts, ordered urgent > high > normal > low (start_backlog:<id>)
//  3. Otherwise nil (caller emits stop_here only).
func (s *Server) resolveFallbackNextOptions(ctx context.Context, projectID, excludeTaskID, lang string) []InboxPromptOption {
	if s == nil || s.taskSvc == nil || strings.TrimSpace(projectID) == "" {
		return nil
	}
	isID := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "id")
	openBlockedPrefix := nextOptionsOpenBlockedLabelEN
	startBacklogPrefix := nextOptionsStartBacklogLabelEN
	if isID {
		openBlockedPrefix = nextOptionsOpenBlockedLabelID
		startBacklogPrefix = nextOptionsStartBacklogLabelID
	}
	blocked, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: projectID, Status: "blocked"})
	if err == nil && len(blocked) > 0 {
		opts := make([]InboxPromptOption, 0, 2)
		for _, t := range blocked {
			if t.ID == "" || t.ID == excludeTaskID {
				continue
			}
			label := truncatePromptLabel(openBlockedPrefix, t.Title)
			if label == "" {
				continue
			}
			opts = append(opts, InboxPromptOption{
				ID:      nextOptionsOpenBlockedPrefix + t.ID,
				Label:   label,
				Title:   strings.Join(strings.Fields(strings.TrimSpace(t.Title)), " "),
				Reason:  promptOptionReason(t),
				Variant: "outline",
			})
			if len(opts) >= 2 {
				break
			}
		}
		if len(opts) > 0 {
			return opts
		}
	}

	backlog, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{ProjectID: projectID, Status: "backlog"})
	if err != nil || len(backlog) == 0 {
		return nil
	}
	candidates := make([]*task.TaskItemResponse, 0, len(backlog))
	for _, t := range backlog {
		if t.ID == "" || t.ID == excludeTaskID {
			continue
		}
		if backlogPriorityRank(t.Priority) == 0 {
			continue
		}
		candidates = append(candidates, t)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ri, rj := backlogPriorityRank(candidates[i].Priority), backlogPriorityRank(candidates[j].Priority)
		if ri != rj {
			return ri > rj
		}
		return candidates[i].UpdatedAt.After(candidates[j].UpdatedAt)
	})
	opts := make([]InboxPromptOption, 0, 2)
	for _, t := range candidates {
		if detail, derr := s.taskSvc.GetTaskDetail(ctx, t.ID); derr == nil && detail != nil {
			if detail.Status != "backlog" || (detail.LatestAttempt != nil && (detail.LatestAttempt.Status == "queued" || detail.LatestAttempt.Status == "running")) {
				continue
			}
		}
		label := truncatePromptLabel(startBacklogPrefix, t.Title)
		if label == "" {
			continue
		}
		opts = append(opts, InboxPromptOption{
			ID:      nextOptionsStartBacklogPrefix + t.ID,
			Label:   label,
			Title:   strings.Join(strings.Fields(strings.TrimSpace(t.Title)), " "),
			Reason:  promptOptionReason(t),
			Variant: "outline",
		})
		if len(opts) >= 2 {
			break
		}
	}
	return opts
}

func (s *Server) inboxAgentName(ctx context.Context, agentID string) string {
	name := db.DefaultAgentHandle
	if s.agentRepo != nil {
		if registered, err := s.runtimeAgent(ctx, agentID); err == nil && registered != nil {
			name = registered.Name
		}
	}
	return name
}

func (s *Server) startBacklogTaskFromChoice(ctx context.Context, taskID, ownerID string) (string, bool) {
	if s == nil || s.taskSvc == nil || taskID == "" {
		return "Task backlog tidak ditemukan.", false
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || detail == nil {
		return "Task backlog tidak ditemukan.", false
	}
	if detail.Status != "backlog" {
		return fmt.Sprintf("Task **%s** sudah berstatus `%s`.\n\n[Lihat pekerjaan](%s)", detail.Title, detail.Status, taskWebPath(detail.ProjectID, detail.ID)), false
	}
	if detail.LatestAttempt != nil && (detail.LatestAttempt.Status == "queued" || detail.LatestAttempt.Status == "running") {
		return fmt.Sprintf("Task **%s** sudah masuk antrean/sedang dikerjakan.\n\n[Lihat pekerjaan](%s)", detail.Title, taskWebPath(detail.ProjectID, detail.ID)), false
	}
	agentName := strings.TrimSpace(detail.AssignedAgent)
	if agentName == "" {
		agentName = "agent_cuan"
	}
	if _, err := s.taskSvc.CreateAttempt(ctx, detail.ID, ownerID, task.CreateAttemptRequest{
		RunnerID:  "cuan-runner",
		AgentName: agentName,
	}); err != nil {
		return fmt.Sprintf("Gagal memulai task **%s**: %v", detail.Title, err), false
	}
	return fmt.Sprintf("Siap, task backlog **%s** langsung dimasukkan ke antrean.\n\n[Lihat pekerjaan](%s)", detail.Title, taskWebPath(detail.ProjectID, detail.ID)), true
}

func (s *Server) handleStructuredPromptChoiceAction(ctx context.Context, q db.InboxRequest, opt InboxPromptOption) (*db.ProjectMessage, string, bool) {
	now := time.Now().UTC()
	name := s.inboxAgentName(ctx, q.AgentID)
	makeReply := func(content string) *db.ProjectMessage {
		return &db.ProjectMessage{
			ID:         q.ReplyID,
			RoomID:     q.RoomID,
			AuthorType: "agent",
			AuthorID:   q.AgentID,
			AuthorName: name,
			Content:    content,
			ReplyToID:  &q.MessageID,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
	}

	if strings.HasPrefix(opt.ID, nextOptionsStartBacklogPrefix) {
		taskID := strings.TrimPrefix(opt.ID, nextOptionsStartBacklogPrefix)
		body, _ := s.startBacklogTaskFromChoice(ctx, taskID, q.OwnerID)
		return makeReply(body), "", true
	}

	if strings.HasPrefix(opt.ID, nextOptionsOpenBlockedPrefix) {
		taskID := strings.TrimPrefix(opt.ID, nextOptionsOpenBlockedPrefix)
		if s.taskSvc == nil {
			return makeReply("Daftar task belum tersedia."), "", true
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, taskID)
		if err != nil || detail == nil {
			return makeReply("Task blocked tidak ditemukan."), "", true
		}
		summary := strings.TrimSpace(detail.ReviewFinding)
		if summary == "" {
			summary = strings.TrimSpace(detail.Summary)
		}
		body := fmt.Sprintf("Task **%s** berstatus `%s`.", detail.Title, detail.Status)
		if summary != "" {
			body += "\n\n" + summary
		}
		body += fmt.Sprintf("\n\n[Lihat pekerjaan](%s)", taskWebPath(detail.ProjectID, detail.ID))
		return makeReply(body), "", true
	}

	if opt.ID == nextOptionsDoAllID {
		return s.handleDoAllBacklogChoice(ctx, q, makeReply)
	}

	return nil, "", false
}

func (s *Server) isStructuredPromptChoice(ctx context.Context, q db.InboxRequest, opt InboxPromptOption) bool {
	if strings.HasPrefix(opt.ID, nextOptionsStartBacklogPrefix) || strings.HasPrefix(opt.ID, nextOptionsOpenBlockedPrefix) {
		return true
	}
	if opt.ID == nextOptionsDoAllID {
		backlogIDs, ok := s.previousBacklogOptionIDs(ctx, q.RoomID, q.MessageID)
		return ok && len(backlogIDs) > 0
	}
	return false
}

func (s *Server) previousBacklogOptionIDs(ctx context.Context, roomID, excludeMessageID string) ([]string, bool) {
	if s == nil || s.projectStudioRepo == nil {
		return nil, false
	}
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		return nil, false
	}
	var prevOptions []InboxPromptOption
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].ID == excludeMessageID {
			continue
		}
		_, parsed := splitMessagePromptChoices(msgs[i].AuthorType, msgs[i].Content, msgs[i].PromptChoices)
		if parsed != nil && len(parsed.Options) > 0 {
			prevOptions = parsed.Options
			break
		}
	}
	if len(prevOptions) == 0 {
		return nil, false
	}
	backlogIDs := make([]string, 0, len(prevOptions))
	for _, po := range prevOptions {
		if po.ID == nextOptionsStopID || po.ID == nextOptionsDoAllID {
			continue
		}
		if !strings.HasPrefix(po.ID, nextOptionsStartBacklogPrefix) {
			return nil, false
		}
		backlogIDs = append(backlogIDs, strings.TrimPrefix(po.ID, nextOptionsStartBacklogPrefix))
	}
	return backlogIDs, len(backlogIDs) > 0
}

func (s *Server) handleDoAllBacklogChoice(ctx context.Context, q db.InboxRequest, makeReply func(string) *db.ProjectMessage) (*db.ProjectMessage, string, bool) {
	backlogIDs, ok := s.previousBacklogOptionIDs(ctx, q.RoomID, q.MessageID)
	if !ok || len(backlogIDs) == 0 {
		return nil, "", false
	}
	lines := make([]string, 0, len(backlogIDs))
	for _, id := range backlogIDs {
		body, _ := s.startBacklogTaskFromChoice(ctx, id, q.OwnerID)
		lines = append(lines, "- "+strings.ReplaceAll(body, "\n\n", " "))
	}
	return makeReply("Siap, semua item backlog pilihan langsung diproses:\n\n" + strings.Join(lines, "\n")), "", true
}

// applyFallbackNextOptionsToContent ensures a terminal message's trailing
// cuan-prompt fence includes real project board fallback options (blocked or
// backlog tasks) when direct task findings returned none or stop_here only.
func (s *Server) applyFallbackNextOptionsToContent(ctx context.Context, content, projectID, excludeTaskID, lang string) string {
	if s == nil || strings.TrimSpace(projectID) == "" || strings.Contains(content, "```cuan-approval") {
		return content
	}
	cleanBody, parsed := splitInboxPromptChoices("agent", content)
	var existing []InboxPromptOption
	if parsed != nil {
		if parsed.AllowOther || parsed.Input != nil {
			return content
		}
		existing = parsed.Options
	}
	return strings.TrimSpace(cleanBody) + s.formatTaskNextOptionsFence(ctx, projectID, excludeTaskID, existing, lang)
}
