package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// enrichGenericPublicationGap appends concrete incomplete checklist items when
// a blocked review message would otherwise show only the generic uncontained
// publication finding. Exact constant match only; no prose heuristics.
func enrichGenericPublicationGap(text string, d *task.TaskDetailResponse) string {
	trimmed := strings.TrimSpace(text)
	if trimmed != publicationGapUncontained || d == nil || len(d.DoDChecklist) == 0 {
		return text
	}
	var pending []string
	for _, item := range d.DoDChecklist {
		if !item.Completed && !item.NotApplicable && strings.TrimSpace(item.Text) != "" {
			pending = append(pending, "- "+strings.TrimSpace(item.Text))
			if len(pending) == 3 {
				break
			}
		}
	}
	if len(pending) == 0 {
		return text
	}
	return trimmed + "\n\nYang belum tuntas:\n" + strings.Join(pending, "\n")
}

func (s *Server) formatAcceptedTaskDoneForInbox(ctx context.Context, roomID string, d *task.TaskDetailResponse, allowProposal bool) string {
	if d == nil {
		return ""
	}
	if s.isCustomerRoom(ctx, roomID) {
		return acceptedCustomerTaskResult(d, d.Summary)
	}
	return s.applyFallbackNextOptionsToContent(ctx, formatTaskCompletionForInboxWithOptions(d, false, allowProposal), d.ProjectID, d.ID, "id")
}

func resolveAcceptedDeliverables(d *task.TaskDetailResponse, decision inboxReviewEvaluation) []string {
	if len(decision.Deliverables) > 0 {
		return decision.Deliverables
	}
	if d == nil {
		return nil
	}
	if len(d.Deliverables) > 0 {
		return d.Deliverables
	}
	return task.TaskDeliverables(d)
}

func (s *Server) persistCoordinatorDeliverables(ctx context.Context, d *task.TaskDetailResponse, deliverables []string) {
	if d == nil || len(deliverables) == 0 {
		return
	}
	clean, err := task.NormalizeDeliverables(deliverables)
	if err != nil || len(clean) == 0 {
		return
	}
	d.Deliverables = clean
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil {
		return
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return
	}
	var attemptID *string
	actKey := d.ID
	if d.LatestAttempt != nil && d.LatestAttempt.ID != "" {
		id := d.LatestAttempt.ID
		attemptID = &id
		actKey = d.ID + ":" + id
	}
	act := &task.TaskActivity{
		ID:           delegationMessageID("coord-deliverables:" + actKey),
		TaskID:       d.ID,
		AttemptID:    attemptID,
		ActivityType: task.ActivityTypeCoordinatorDeliverables,
		Author:       "coordinator",
		NewStatus:    d.Status,
		Message:      string(encoded),
		CreatedAt:    time.Now().UTC(),
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, act); err == nil {
		d.Activities = append(d.Activities, act)
	}
}

func formatUnifiedTaskCompletionMessage(d *task.TaskDetailResponse, decision inboxReviewEvaluation) string {
	if d != nil && parseInboxApprovalPlan(d.Summary) != nil {
		return formatTaskCompletionForInbox(d, false)
	}
	var sb strings.Builder
	title := ""
	summary := ""
	completeNote := ""
	taskID := ""
	if d != nil {
		title = strings.TrimSpace(d.Title)
		summary = strings.TrimSpace(d.Summary)
		completeNote = strings.TrimSpace(d.CompleteNote)
		taskID = d.ID
	}
	explanation := strings.TrimSpace(decision.Explanation)

	hasCompletionIntro := strings.Contains(explanation, "telah selesai") ||
		strings.Contains(explanation, "sudah selesai") ||
		strings.Contains(explanation, "selesai dan diverifikasi") ||
		(title != "" && strings.Contains(explanation, title))

	lc := completionLocaleCopy(decision.ResponseLanguage)
	if !hasCompletionIntro {
		liveInProd := d != nil && (d.ExecutionCategory == "" || d.ExecutionCategory == task.ExecutionCategoryCode) &&
			(strings.Contains(completeNote, "telah diverifikasi aktif pada rilis live") || strings.Contains(completeNote, "Perubahan telah berhasil diterapkan"))
		if title != "" {
			if liveInProd {
				sb.WriteString(fmt.Sprintf(lc.liveWithTitle, title))
			} else {
				sb.WriteString(fmt.Sprintf(lc.doneWithTitle, title))
			}
		} else {
			if liveInProd {
				sb.WriteString(lc.liveNoTitle)
			} else {
				sb.WriteString(lc.doneNoTitle)
			}
		}
	}

	writeTaskCompletionResults(&sb, summary, explanation, resolveAcceptedDeliverables(d, decision))

	includeNote := completeNote != "" && !strings.Contains(explanation, completeNote)
	if details := formatChatTechnicalDetails(d, includeNote); details != "" {
		sb.WriteString(details)
		sb.WriteString("\n\n")
	}

	content := strings.TrimSpace(sb.String())
	if taskID != "" && !strings.Contains(content, "/tasks/"+taskID) {
		taskLink := fmt.Sprintf("[%s](%s)", lc.viewDetails, taskWebPath(d.ProjectID, taskID))
		content = content + "\n\n" + taskLink
	}
	nextOptions := decision.NextOptions
	if workerOptions := extractTaskPromptOptions(d); len(workerOptions) > 0 {
		nextOptions = workerOptions
	}
	content += formatNextOptionsOrStopFence(nextOptions, decision.ResponseLanguage)
	return content
}

func writeTaskCompletionResults(sb *strings.Builder, summary, explanation string, deliverables []string) {
	// Show the coordinator's concise, owner-facing explanation alone when
	// available (never repeating both explanation and worker summary), then
	// surface concrete non-duplicate deliverables (e.g. published URLs). Full
	// technical summary stays inside cuan-details and the task detail view.
	if explanation != "" {
		sb.WriteString(explanation)
		sb.WriteString("\n\n")
	} else if summary != "" {
		sb.WriteString(summary)
		sb.WriteString("\n\n")
	}

	if deliverablesBlock := formatTaskCompletionDeliverables(deliverables, sb.String()); deliverablesBlock != "" {
		sb.WriteString(deliverablesBlock)
		sb.WriteString("\n\n")
	}
}

// independentVerificationCompletedForCommit reports whether the latest attempt
// already succeeded as an independent read-only verifier bound to d.CommitSHA.
func (s *Server) independentVerificationCompletedForCommit(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || s.taskSvc == nil || d.CommitSHA == "" {
		return false
	}
	latest := d.LatestAttempt
	if latest.Status != task.AttemptStatusSucceeded || latest.CancelRequested || latest.CanceledAt != nil || latest.ExitCode == nil || *latest.ExitCode != 0 || latest.FinishedAt == nil {
		return false
	}
	latestProof, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &d.Task, latest.ID)
	if err != nil || latestProof == nil {
		return false
	}
	return latestProof.SourceCommit == d.CommitSHA
}
