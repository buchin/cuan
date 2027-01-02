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

type inboxSlashCommandKey struct{}

type inboxTurnContext struct {
	Prompt, Workspace  string
	Review             bool
	DirectWork         bool
	TerminalInspection bool
	PostDone           bool
	PostDoneTask       *task.TaskDetailResponse
	SlashCommand       string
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
		if cmd, cmdContext := s.inboxSlashCommandContext(ctx, q); cmd != "" {
			workspace, projectContext := s.inboxProjectContext(ctx, q)
			return inboxTurnContext{
				Prompt:       cmdContext + truncateProjectContextPreservingCritical(projectContext, 24000) + "\n\n" + s.inboxCoordinatorTopicContext(ctx, q) + prompt,
				Workspace:    workspace,
				SlashCommand: cmd,
			}, nil
		}
		if workContext, terminalInspection := s.inboxDirectWorkContext(ctx, q); workContext != "" {
			return inboxTurnContext{
				Prompt:             workContext + s.inboxCoordinatorTopicContext(ctx, q) + prompt,
				DirectWork:         true,
				TerminalInspection: terminalInspection,
			}, nil
		} else {
			var projectContext string
			workspace, projectContext = s.inboxProjectContext(ctx, q)
			prompt = truncateProjectContextPreservingCritical(projectContext, 24000) + "\n\n" + s.inboxCoordinatorTopicContext(ctx, q) + prompt
		}
	}
	return inboxTurnContext{Prompt: prompt, Workspace: workspace}, nil
}

const (
	statusCommandDirective = `Give the PO a clear, calm, plain-language snapshot of where things stand right now: active tasks in this room, any blockers or waiting approvals, latest completed/release status, and relevant open rooms or queued work elsewhere. Use the provided snapshot first; only use light read-only checks (like git log or health) if needed for accuracy. Avoid jargon and keep it concise and scannable.`
	reviewCommandDirective = `Audit the latest completed work, recent changes, or the focus area requested by the PO using read-only repository/doc/git tools. Give an honest, concrete PO-facing evaluation covering quality, usability, edge cases, and risks. Do not modify files. If you find actionable issues or improvements, offer them as a plain-language multi-select checklist in prompt_choices (multiple: true).`
	retroCommandDirective  = `Run a concise, honest Scrum retrospective for this room/sprint using the conversation history, task outcomes, and snapshot: briefly note what went smoothly, what caused friction, slowness, or rework, and propose practical process or product improvements. Do not modify files. Offer actionable follow-up improvements as an optional multi-select checklist in prompt_choices (multiple: true).`
)

type slashCommandSpec struct {
	name      string
	label     string
	stepKey   string
	stepMsg   string
	directive string
	noTopic   string
}

var poSlashCommands = map[string]slashCommandSpec{
	"plan": {
		name:      "plan",
		label:     "SPRINT PLANNING MODE (/plan)",
		stepKey:   "sprint_planning",
		stepMsg:   "Running Sprint Planning against codebase, backlog, and project goals.",
		directive: sprintPlanningDirective,
		noTopic:   `The PO intentionally sent /plan with no extra topic — do NOT ask "what topic do you want to plan?" and do NOT add a meta fallback option telling the team to check notes/projects. Inspect the repository, docs/priority files, recent git history, and snapshot (which covers all active projects when the room is unbound) now, then present only concrete prioritized work items with prompt_choices.`,
	},
	"status": {
		name:      "status",
		label:     "SPRINT STATUS MODE (/status)",
		stepKey:   "sprint_status",
		stepMsg:   "Summarizing active tasks, blockers, and release status.",
		directive: statusCommandDirective,
		noTopic:   `Answer immediately with the current room and project status from the snapshot without asking clarifying questions.`,
	},
	"review": {
		name:      "review",
		label:     "WORK REVIEW MODE (/review)",
		stepKey:   "work_review",
		stepMsg:   "Reviewing recent changes, quality, and risks.",
		directive: reviewCommandDirective,
		noTopic:   `Inspect the most recent completed work or git changes now without asking what to review unless nothing exists.`,
	},
	"retro": {
		name:      "retro",
		label:     "SPRINT RETROSPECTIVE MODE (/retro)",
		stepKey:   "sprint_retro",
		stepMsg:   "Running a concise Scrum retrospective for this sprint.",
		directive: retroCommandDirective,
		noTopic:   `Review the room history and snapshot now and deliver the retrospective directly.`,
	},
}

// parseSlashCommand matches an Owner message starting cleanly with a supported
// PO slash command (/plan, /status, /review, /retro), case-insensitive, with
// optional whitespace and focus text.
func parseSlashCommand(content string) (cmd, focus string, ok bool) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	rest := trimmed[1:]
	idx := strings.IndexAny(rest, " \t\n\r")
	var name, tail string
	if idx == -1 {
		name = rest
	} else {
		name = rest[:idx]
		tail = strings.TrimSpace(rest[idx:])
	}
	name = strings.ToLower(name)
	if _, supported := poSlashCommands[name]; !supported {
		return "", "", false
	}
	return name, tail, true
}

// inboxSlashCommandContext adds the command directive and project snapshot when
// the PO explicitly sends a supported slash command in a non-customer room,
// keeping read-only codebase/docs/git access intact.
func (s *Server) inboxSlashCommandContext(ctx context.Context, q db.InboxRequest) (string, string) {
	if s == nil || s.projectStudioRepo == nil || s.isCustomerRoom(ctx, q.RoomID) {
		return "", ""
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || m.AuthorType != "user" {
		return "", ""
	}
	cmd, focus, ok := parseSlashCommand(m.Content)
	if !ok {
		return "", ""
	}
	spec := poSlashCommands[cmd]
	var projectID string
	if room, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID); err == nil && room != nil {
		projectID = room.ProjectID
	}
	snapshot := map[string]any{}
	if goal := s.postDoneProjectGoal(ctx, projectID); goal != "" {
		snapshot["project_goal"] = goal
	}
	var board []map[string]string
	if b := s.postDoneProjectBoardSnapshot(ctx, projectID, ""); len(b) > 0 {
		board = b
		snapshot["project_board"] = board
	}
	if recentDone := s.recentDoneTasksSnapshot(ctx, projectID, ""); len(recentDone) > 0 {
		snapshot["recently_completed_tasks"] = recentDone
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
	extra := ""
	if cmd == "plan" && focus == "" && len(board) < 3 && !s.roomHasRecentReadonlyTask(ctx, q.RoomID) {
		targetProjectID := strings.TrimSpace(projectID)
		if targetProjectID == "" || targetProjectID == "default" {
			targetProjectID = "registered project ID from context"
		}
		extra = fmt.Sprintf(
			"Discovery rule (thin backlog): project_board has fewer than 3 open items and no focus was given. Delegate one quick read-only discovery task now so the dev runner inspects the real codebase, docs/, git history, and AARRR + Foundation lifecycle (skipping recently_completed_tasks). Return one raw JSON object with this shape:\n{\"reply\":\"Ane minta tim cek dulu kondisi kode dan dokumentasi terbaru supaya rencana sprint-nya akurat dan bernilai.\",\"topic_title\":\"\",\"action\":{\"kind\":\"delegation\",\"payload\":{\"execution_category\":\"readonly\",\"project_id\":\"%s\",\"authorization_message_id\":\"%s\",\"title\":\"Audit codebase dan susun backlog prioritas\",\"description\":\"Read-only audit of codebase, docs/, git history against AARRR + Reliability/Security/Performance lifecycle; skip recently_completed_tasks; split god scopes and bundle ant scopes; propose 4-8+ right-sized, plain-language business-value backlog items. End your complete_note with one ```cuan-prompt JSON block containing every prioritized item in {\"question\":\"Prioritas berikutnya\",\"multiple\":true,\"options\":[{\"id\":\"...\",\"label\":\"...\",\"reason\":\"...\",\"variant\":\"primary|outline\"}]} (mark #1 primary with (rekomendasi); rest outline) so the server renders the exact checklist directly without dropping items.\"}}}\n\n",
			targetProjectID,
			q.MessageID,
		)
	}
	return cmd, spec.label + ": " + spec.directive + "\n\n" + extra + "Command snapshot:\n" + string(raw) + "\n\n"
}

func (s *Server) roomHasRecentReadonlyTask(ctx context.Context, roomID string) bool {
	if s == nil || s.taskSvc == nil || strings.TrimSpace(roomID) == "" {
		return false
	}
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{SourceRoomID: roomID})
	if err != nil {
		return false
	}
	for _, t := range tasks {
		if t == nil || t.ExecutionCategory != "readonly" {
			continue
		}
		switch t.Status {
		case task.TaskStatusQueued, task.TaskStatusDoing, task.TaskStatusReview, task.TaskStatusDone:
			return true
		}
	}
	return false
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
