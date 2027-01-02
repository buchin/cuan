package server

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

const inboxTerminalInspectionInstruction = `The owner requested an inspection that requires a terminal. Submit a read-only task for the runner to perform the check and report its actual results or a specific access blocker in this conversation. Do not call tools or report results. Preserve the target and constraints from the owner's request. Use the registered project from context and set authorization_message_id to the target message ID. The application will report the actual scheduling status. Return one raw JSON object with this shape:
{"reply":"","topic_title":"","action":{"kind":"delegation","payload":{"execution_category":"readonly","project_id":"registered project ID","authorization_message_id":"target message ID","title":"Short task title","description":"Requested inspection and required evidence"}}}`

const terminalInspectionReportInstruction = "Before ending the session, submit a final report through the runner's task reporting tool. Include the exact observed results and how they were verified, or the specific blocker. The Inbox delivers the saved task report, so a terminal chat reply alone does not deliver the findings."

func terminalInspectionHandoff(output string) string {
	_, delegation, err := parseInboxDelegation(output)
	if err != nil || delegation == nil || delegation.TaskID != "" || delegation.Reconcile ||
		delegation.Action == "save" || delegation.ProjectID == "" || delegation.ExecutionCategory != task.ExecutionCategoryReadOnly {
		return ""
	}
	delegation.Description = strings.TrimSpace(delegation.Description) + "\n\n" + terminalInspectionReportInstruction
	// Only the application can report whether this task actually started.
	payload, err := json.Marshal(delegation)
	if err != nil {
		return ""
	}
	return "```cuan-delegate\n" + string(payload) + "\n```"
}

type inboxTurnContext struct {
	Prompt, Workspace  string
	Review             bool
	DirectWork         bool
	TerminalInspection bool
	PostDone           bool
	PostDoneTask       *task.TaskDetailResponse
}

func (s *Server) prepareInboxTurnContext(ctx context.Context, q db.InboxRequest) (inboxTurnContext, error) {
	reconcile := db.InboxRetryNeedsReconciliation(q)
	if !reconcile {
		if postDonePrompt, postDoneTask, postDone := s.inboxPostDoneTurnPrompt(ctx, q); postDone {
			return inboxTurnContext{Prompt: postDonePrompt, PostDone: true, PostDoneTask: postDoneTask}, nil
		}
		if snapshot, review := s.inboxTaskReviewPrompt(ctx, q); review {
			workspace := ""
			// The native task binds the repository. Do not rediscover it from
			// conversational keywords or inspect source/backlog that review discards.
			if d := s.inboxReviewedTask(ctx, q); d != nil && s.projectSvc != nil && d.ProjectID != "" {
				if p, err := s.projectSvc.Get(ctx, d.ProjectID); err == nil && p != nil && p.LocalPath != "" {
					workspace = p.LocalPath
					if absolute, err := filepath.Abs(workspace); err == nil {
						workspace = absolute
					}
				}
			}
			return inboxTurnContext{Prompt: snapshot, Workspace: workspace, Review: true}, nil
		}
	}
	prompt, err := s.inboxContext(ctx, q, reconcile)
	if err != nil {
		return inboxTurnContext{}, err
	}
	workspace := ""
	if !reconcile {
		if workContext, terminalInspection := s.inboxDirectWorkContext(ctx, q); workContext != "" {
			return inboxTurnContext{
				Prompt:             workContext + s.inboxCoordinatorTopicContext(ctx, q) + prompt,
				DirectWork:         true,
				TerminalInspection: terminalInspection,
			}, nil
		} else {
			var projectContext string
			workspace, projectContext = s.inboxProjectContext(ctx, q)
			planContext := s.inboxPlanCommandContext(ctx, q)
			prompt = planContext + truncateProjectContextPreservingCritical(projectContext, 24000) + "\n\n" + s.inboxCoordinatorTopicContext(ctx, q) + prompt
		}
	}
	return inboxTurnContext{Prompt: prompt, Workspace: workspace}, nil
}

// parsePlanCommand matches an Owner message starting cleanly with /plan
// (exact "/plan" or "/plan <focus>"), case-insensitive.
func parsePlanCommand(content string) (focus string, ok bool) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if lower == "/plan" {
		return "", true
	}
	if strings.HasPrefix(lower, "/plan ") || strings.HasPrefix(lower, "/plan\t") || strings.HasPrefix(lower, "/plan\n") {
		return strings.TrimSpace(trimmed[len("/plan"):]), true
	}
	return "", false
}

// inboxPlanCommandContext adds a Sprint Planning directive and project snapshot
// when the PO explicitly sends /plan in a non-customer room, keeping full
// read-only codebase/docs/git access intact.
func (s *Server) inboxPlanCommandContext(ctx context.Context, q db.InboxRequest) string {
	if s == nil || s.projectStudioRepo == nil || s.isCustomerRoom(ctx, q.RoomID) {
		return ""
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || m.AuthorType != "user" {
		return ""
	}
	focus, ok := parsePlanCommand(m.Content)
	if !ok {
		return ""
	}
	var projectID string
	if room, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID); err == nil && room != nil {
		projectID = room.ProjectID
	}
	snapshot := map[string]any{}
	if goal := s.postDoneProjectGoal(ctx, projectID); goal != "" {
		snapshot["project_goal"] = goal
	}
	if board := s.postDoneProjectBoardSnapshot(ctx, projectID, ""); len(board) > 0 {
		snapshot["project_board"] = board
	}
	if openRooms := s.postDoneOpenRoomsSnapshot(ctx, q.RoomID); len(openRooms) > 0 {
		snapshot["open_rooms"] = openRooms
	}
	if brand := s.postDoneBrandMemorySnapshot(q.OwnerID); len(brand) > 0 {
		snapshot["brand_memory"] = brand
	}
	if focus != "" {
		snapshot["focus"] = focus
	}
	raw, _ := json.Marshal(snapshot)
	return "Sprint Planning mode (/plan): Conduct a real, high-value Sprint Planning pass grounded in the actual codebase, docs/priority files, recent git history, and the project snapshot below. Rank the most valuable next steps honestly by impact (reliability/security, core product value/speed, then UX/growth). Surface the prioritized shortlist clearly in your reply and offer clickable options via prompt_choices so the PO can pick what to pull into the sprint. Avoid internal busywork or re-checking already-healthy releases.\n\nPlanning snapshot:\n" + string(raw) + "\n\n"
}

// Explicit project work can be delegated from the saved conversation. Source
// inspection belongs to the task runner. This classification only picks a
// prompt and route. The usual delegation authorization still applies.
func (s *Server) inboxDirectWorkContext(ctx context.Context, q db.InboxRequest) (string, bool) {
	if s.projectSvc == nil || s.projectStudioRepo == nil {
		return "", false
	}
	message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || message == nil || message.RoomID != q.RoomID || message.AuthorType != "user" || message.AuthorID != "operator_user" {
		return "", false
	}
	text, attachments := decodeAttachmentMessage(message.Content)
	if len(attachments) != 0 || !isDirectProjectWork(text) {
		return "", false
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID)
	if err != nil || room == nil || roomAgentID(room.Topic) == "" || room.ProjectID == "" || room.ProjectID == "default" {
		return "", false
	}
	project, err := s.projectSvc.Get(ctx, room.ProjectID)
	if err != nil || project == nil || project.IsArchived {
		return "", false
	}
	return fmt.Sprintf("Registered project for this conversation: %q (project_id %q). Use this project for the task unless the user explicitly names a different target.\n\n", project.Name, project.ID), isTerminalInspectionRequest(normalizeDirectWorkRequest(text))
}

func normalizeDirectWorkRequest(text string) string {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	for {
		trimmed := text
		for _, prefix := range []string{"please ", "tolong ", "gaspol, ", "gaspol ", "gas, ", "gas ", "oke, ", "oke ", "ok, ", "ok ", "ya, ", "ya ", "sip, ", "sip "} {
			trimmed = strings.TrimPrefix(trimmed, prefix)
		}
		if trimmed != text && strings.TrimSpace(trimmed) != "" {
			text = strings.TrimSpace(trimmed)
			continue
		}
		// Peel a single leading scope clause like "di proyek cuan (branch dev), "
		// or "in project foo: " so polite scoped instructions match the action verb
		// while status questions ("di proyek cuan, apa statusnya?") still fail.
		if hasLeadingScopeClause(text) {
			if idx := strings.IndexAny(text, ",:"); idx > 0 && idx < 80 {
				rest := strings.TrimSpace(text[idx+1:])
				if rest != "" {
					text = rest
					continue
				}
			}
		}
		break
	}
	return text
}

func hasLeadingScopeClause(text string) bool {
	for _, prefix := range []string{"di ", "in ", "on ", "untuk ", "for ", "pada "} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func isDirectProjectWork(text string) bool {
	raw := strings.TrimSpace(text)
	if isTrailingQuestion(raw) {
		return false
	}
	text = normalizeDirectWorkRequest(text)
	if question := strings.LastIndex(text, "? "); question >= 0 {
		text = strings.TrimSpace(text[question+2:])
	}
	if text == "" || isTrailingQuestion(text) {
		return false
	}
	for _, command := range []string{
		"perbaiki ", "benahin ", "implementasikan ", "kerjakan ",
		"jalankan task ", "jalankan perbaikan",
		"lanjutkan task ", "lanjutkan perbaikan", "lanjut task ",
		"tambahkan ", "tambah ", "ubah ", "ganti ", "hapus ",
		"perbarui ", "update ", "lengkapi ", "bangun ", "integrasikan ",
		"terapkan ", "siapkan ", "setup ", "refaktor ", "refactor ", "optimasi ",
		"fix ", "implement ", "push ", "deploy ", "merge ", "publish ", "ship ",
		"run ", "create ", "add ", "change ", "remove ", "delete ",
		"buat ", "bikin ", "buat task ", "bikin task ", "buatkan ", "bikinkan ",
		"start ", "mulai pekerjaan ", "mulai task ",
		"buat dan langsung jalankan ", "create a task ", "create and run a task ",
	} {
		if strings.HasPrefix(text, command) {
			return true
		}
	}
	return isTerminalInspectionRequest(text)
}

func isTerminalInspectionRequest(text string) bool {
	verb, _, _ := strings.Cut(text, " ")
	switch verb {
	case "cek", "periksa", "check", "inspect":
	default:
		return false
	}
	for _, access := range []string{" dari terminal ", " via terminal ", " lewat terminal ", " via ssh ", " lewat ssh ", " melalui ssh ", " from the terminal ", " in the terminal ", " over ssh "} {
		if strings.Contains(text+" ", access) {
			return true
		}
	}
	return false
}

func inboxWorkInferenceContext(ctx context.Context, turn inboxTurnContext) context.Context {
	if turn.DirectWork {
		ctx = context.WithValue(ctx, inboxWorkRouteKey{}, true)
		ctx = context.WithValue(ctx, inboxCoordinatorDirectKey{}, true)
	}
	if turn.TerminalInspection {
		ctx = context.WithValue(ctx, inboxTerminalInspectionKey{}, true)
	}
	return ctx
}

// truncateProjectContextPreservingCritical enforces the byte limit while
// keeping Project Runner State & Concurrency Lock and Recent commits intact
// even when preceding linked room/task context or project guidance is large.
func truncateProjectContextPreservingCritical(projectContext string, limit int) string {
	if len(projectContext) <= limit {
		return projectContext
	}
	if limit <= 0 {
		return ""
	}

	runnerStart, runnerEnd := findContextSectionSpan(
		projectContext,
		"Project Runner State & Concurrency Lock:\n",
		[]string{
			"\nLive Deployment Environment:",
			"\nServer Infrastructure & Host Telemetry:",
			"\nRepository not connected:",
			"\nInvalid workspace.",
			"\nWorkspace unavailable",
			"\nProject workspace:",
			"\nSprint & Backlog Metrics:",
			"\nProject backlog:",
		},
	)
	commitsStart, commitsEnd := findContextSectionSpan(
		projectContext,
		"Recent commits (local snapshot, not fetched from GitHub):\n",
		[]string{
			"\nRecent changes (HEAD diffstat):",
			"\nSprint & Backlog Metrics:",
			"\nProject backlog:",
			"\nProject UI Feature & Component Architecture:",
			"\nBackend API Route Catalog",
			"\nTracked files",
		},
	)

	var preserved []string
	if runnerStart >= 0 && runnerEnd > limit {
		preserved = append(preserved, strings.TrimSpace(truncateProjectText(projectContext[runnerStart:runnerEnd], 4000)))
	}
	if commitsStart >= 0 && commitsEnd > limit {
		preserved = append(preserved, strings.TrimSpace(truncateProjectText(projectContext[commitsStart:commitsEnd], 3000)))
	}
	if len(preserved) == 0 {
		return truncateProjectText(projectContext, limit)
	}

	tail := "\n\n" + strings.Join(preserved, "\n\n")
	headBudget := limit - len(tail)
	if headBudget < 2000 {
		headBudget = 2000
	}
	head := truncateProjectText(projectContext, headBudget)

	// Re-check if tightening headBudget pushed a previously-safe section past headBudget.
	var extra []string
	if runnerStart >= 0 && runnerEnd <= limit && runnerEnd > headBudget {
		extra = append(extra, strings.TrimSpace(truncateProjectText(projectContext[runnerStart:runnerEnd], 4000)))
	}
	if commitsStart >= 0 && commitsEnd <= limit && commitsEnd > headBudget {
		extra = append(extra, strings.TrimSpace(truncateProjectText(projectContext[commitsStart:commitsEnd], 3000)))
	}
	if len(extra) > 0 {
		preserved = append(extra, preserved...)
		tail = "\n\n" + strings.Join(preserved, "\n\n")
		headBudget = limit - len(tail)
		if headBudget < 2000 {
			headBudget = 2000
		}
		head = truncateProjectText(projectContext, headBudget)
	}

	return head + tail
}

func findContextSectionSpan(text, marker string, nextMarkers []string) (int, int) {
	start := strings.Index(text, marker)
	if start < 0 {
		return -1, -1
	}
	rest := text[start+len(marker):]
	end := len(text)
	for _, next := range nextMarkers {
		if idx := strings.Index(rest, next); idx >= 0 {
			cand := start + len(marker) + idx
			if cand < end {
				end = cand
			}
		}
	}
	return start, end
}
