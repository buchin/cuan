package server

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/db"
)

type inboxTurnContext struct {
	Prompt, Workspace string
	Review            bool
}

func (s *Server) prepareInboxTurnContext(ctx context.Context, q db.InboxRequest) (inboxTurnContext, error) {
	reconcile := db.InboxRetryNeedsReconciliation(q)
	if !reconcile {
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
		} else {
			var projectContext string
			workspace, projectContext = s.inboxProjectContext(ctx, q)
			prompt = truncateProjectContextPreservingCritical(projectContext, 24000) + "\n\n" + s.inboxCoordinatorTopicContext(ctx, q) + prompt
		}
	}
	return inboxTurnContext{Prompt: prompt, Workspace: workspace}, nil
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
