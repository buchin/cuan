package server

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

type inboxTurnContext struct {
	Prompt, Workspace string
	Review            bool
	DirectWork        bool
	PostDone          bool
	PostDoneTask      *task.TaskDetailResponse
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
		if s.inboxProposalDecision(ctx, q) {
			// Proposal decision turns only authorize, clarify, or reject the
			// already-saved proposal in the conversation; skip the 24KB
			// repository catalog, UI architecture, and host telemetry dump.
			prompt = s.inboxCoordinatorTopicContext(ctx, q) + prompt
		} else if workContext := s.inboxDirectWorkContext(ctx, q); workContext != "" {
			return inboxTurnContext{
				Prompt:     workContext + s.inboxCoordinatorTopicContext(ctx, q) + prompt,
				DirectWork: true,
			}, nil
		} else {
			var projectContext string
			workspace, projectContext = s.inboxProjectContext(ctx, q)
			prompt = truncateProjectContextPreservingCritical(projectContext, 24000) + "\n\n" + s.inboxCoordinatorTopicContext(ctx, q) + prompt
		}
	}
	return inboxTurnContext{Prompt: prompt, Workspace: workspace}, nil
}

// Explicit project work can be delegated from the saved conversation. Source
// inspection belongs to the task runner. This classification only picks a
// prompt and route. The usual delegation authorization still applies.
func (s *Server) inboxDirectWorkContext(ctx context.Context, q db.InboxRequest) string {
	if s.projectSvc == nil || s.projectStudioRepo == nil {
		return ""
	}
	message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || message == nil || message.RoomID != q.RoomID || message.AuthorType != "user" || message.AuthorID != "operator_user" {
		return ""
	}
	text, attachments := decodeAttachmentMessage(message.Content)
	if len(attachments) != 0 || !isDirectProjectWork(text) {
		return ""
	}
	room, err := s.projectStudioRepo.GetRoomByID(ctx, q.RoomID)
	if err != nil || room == nil || roomAgentID(room.Topic) == "" || room.ProjectID == "" || room.ProjectID == "default" {
		return ""
	}
	project, err := s.projectSvc.Get(ctx, room.ProjectID)
	if err != nil || project == nil || project.IsArchived {
		return ""
	}
	return fmt.Sprintf("Registered project for this conversation: %q (project_id %q). Use this project for the task unless the user explicitly names a different target.\n\n", project.Name, project.ID)
}

func isDirectProjectWork(text string) bool {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	text = strings.TrimPrefix(strings.TrimPrefix(text, "tolong "), "please ")
	text = strings.TrimPrefix(text, "coba ")
	for _, command := range []string{"perbaiki ", "benahin ", "implementasikan ", "kerjakan ", "jalankan task ", "jalankan perbaikan", "fix ", "implement ", "buat task ", "bikin task ", "buat dan langsung jalankan ", "create a task ", "create and run a task "} {
		if strings.HasPrefix(text, command) {
			return true
		}
	}
	// Explicit terminal inspections need a runner, so the coordinator can
	// prepare the handoff from the room context without inspecting the repo.
	for _, command := range []string{"cek ", "periksa ", "jalankan ", "check ", "inspect ", "run "} {
		if !strings.HasPrefix(text, command) {
			continue
		}
		for _, access := range []string{" dari terminal ", " via terminal ", " lewat terminal ", " via ssh ", " lewat ssh ", " melalui ssh ", " from the terminal ", " in the terminal ", " over ssh "} {
			if strings.Contains(text+" ", access) {
				return true
			}
		}
		return false
	}
	return false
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
