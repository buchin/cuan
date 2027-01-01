package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

type inboxTaskCancelAction struct {
	TaskID          string `json:"task_id"`
	Reason          string `json:"reason,omitempty"`
	AuthorizationID string `json:"authorization_message_id,omitempty"`
}

type inboxTaskReopenAction struct {
	TaskID          string `json:"task_id"`
	Reason          string `json:"reason,omitempty"`
	AuthorizationID string `json:"authorization_message_id,omitempty"`
}

type inboxTaskCloseAction struct {
	TaskID           string   `json:"task_id"`
	Reason           string   `json:"reason,omitempty"`
	NotApplicableIDs []string `json:"not_applicable_ids,omitempty"`
	AuthorizationID  string   `json:"authorization_message_id,omitempty"`
}

type inboxTaskLinkAction struct {
	TaskID string `json:"task_id"`
	RoomID string `json:"room_id,omitempty"`
}

type inboxResourceGrantAction struct {
	ProjectID       string `json:"project_id"`
	ResourceID      string `json:"resource_id"`
	Scope           string `json:"scope,omitempty"`
	TaskID          string `json:"task_id,omitempty"`
	TTLMinutes      int    `json:"ttl_minutes,omitempty"`
	RetryTask       bool   `json:"retry_task,omitempty"`
	AuthorizationID string `json:"authorization_message_id,omitempty"`
}

func parseInboxResourceGrant(content string) (string, *inboxResourceGrantAction, error) {
	const marker = "```cuan-resource-grant\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid resource grant action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxResourceGrantAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	if strings.TrimSpace(a.ProjectID) == "" || strings.TrimSpace(a.ResourceID) == "" {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

func parseInboxTaskCancel(content string) (string, *inboxTaskCancelAction, error) {
	const marker = "```cuan-task-cancel\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid task cancellation action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxTaskCancelAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	if strings.TrimSpace(a.TaskID) == "" {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

func parseInboxTaskReopen(content string) (string, *inboxTaskReopenAction, error) {
	const marker = "```cuan-task-reopen\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid task reopen action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxTaskReopenAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	if strings.TrimSpace(a.TaskID) == "" {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

func parseInboxTaskClose(content string) (string, *inboxTaskCloseAction, error) {
	const marker = "```cuan-task-close\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid task close action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxTaskCloseAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	if strings.TrimSpace(a.TaskID) == "" {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

func (s *Server) stopActiveTaskExecution(ctx context.Context, taskID string) {
	if s.taskSvc != nil {
		if _, err := s.taskSvc.CancelLaunches(ctx, taskID, time.Now().UTC()); err != nil {
			log.Printf("[inbox-task-actions] cancel launches failed task=%s: %v", taskID, err)
		}
	}
	if s.terminalManager != nil {
		_ = s.terminalManager.CloseSession(taskID)
	}
	if s.taskSvc != nil {
		if err := s.taskSvc.FinishTaskLaunches(ctx, taskID, "cancelled"); err != nil {
			log.Printf("[inbox-task-actions] finish launches failed task=%s: %v", taskID, err)
		}
	}
	s.kickTaskLaunches()
}

func (s *Server) applyInboxTaskClose(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxTaskClose(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.taskSvc == nil {
		return cleanText + "\n\n⚠️ Task close is unavailable: task service is unconfigured."
	}
	if strings.TrimSpace(q.OwnerID) == "" {
		return cleanText + "\n\n⚠️ Only an authenticated Owner conversation can close a task directly."
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, action.TaskID)
	if err != nil || detail == nil {
		return cleanText + fmt.Sprintf("\n\n⚠️ Could not load task %s: %v", action.TaskID, err)
	}
	author := q.OwnerID
	if detail.Status == task.TaskStatusDoing || detail.Status == task.TaskStatusQueued {
		s.stopActiveTaskExecution(ctx, action.TaskID)
		if _, err := s.taskSvc.CancelTask(ctx, action.TaskID, author); err != nil {
			log.Printf("[inbox-task-actions] cancel task failed task=%s: %v", action.TaskID, err)
		}
	}
	note := strings.TrimSpace(action.Reason)
	if note == "" {
		note = "Closed upon Owner confirmation in chat."
	}
	checklist := make([]task.DoDItem, len(detail.DoDChecklist))
	copy(checklist, detail.DoDChecklist)
	checklistChanged := false
	deferSet := make(map[string]bool, len(action.NotApplicableIDs))
	for _, id := range action.NotApplicableIDs {
		if trimmed := strings.ToLower(strings.TrimSpace(id)); trimmed != "" {
			deferSet[trimmed] = true
		}
	}
	for i := range checklist {
		if checklist[i].Completed || checklist[i].NotApplicable {
			continue
		}
		// Mark items explicitly named in not_applicable_ids, and also any
		// remaining unverified items since an authenticated Owner explicitly
		// requested task_close with a reason.
		if len(deferSet) == 0 || deferSet[strings.ToLower(strings.TrimSpace(checklist[i].ID))] || deferSet[strings.ToLower(strings.TrimSpace(checklist[i].Text))] || strings.TrimSpace(action.Reason) != "" {
			checklist[i].NotApplicable = true
			checklist[i].Completed = false
			if strings.TrimSpace(checklist[i].Evidence) == "" {
				checklist[i].Evidence = note
			}
			checklistChanged = true
		}
	}
	if checklistChanged || detail.Status != task.TaskStatusReview {
		reviewStatus := task.TaskStatusReview
		prepReq := task.UpdateTaskRequest{
			Status:       &reviewStatus,
			CompleteNote: &note,
		}
		if checklistChanged {
			prepReq.DoDChecklist = &checklist
		}
		if _, prepErr := s.taskSvc.UpdateTask(ctx, action.TaskID, author, prepReq); prepErr != nil {
			return cleanText + fmt.Sprintf("\n\n⚠️ Could not prepare task %s for close: %v", action.TaskID, prepErr)
		}
	}
	doneStatus := task.TaskStatusDone
	if _, updateErr := s.taskSvc.UpdateTask(ctx, action.TaskID, author, task.UpdateTaskRequest{
		Status:       &doneStatus,
		CompleteNote: &note,
	}); updateErr != nil {
		return cleanText + fmt.Sprintf("\n\n⚠️ Could not close task %s: %v", action.TaskID, updateErr)
	}
	if s.projectStudioRepo != nil {
		if err := s.projectStudioRepo.UpdateTaskStatus(ctx, action.TaskID, task.TaskStatusDone); err != nil {
			log.Printf("[inbox-task-action] task=%s sync studio status=done failed: %v", action.TaskID, err)
		}
	}
	if detail.SourceRoomID != "" {
		s.publishInbox(detail.SourceRoomID)
	}
	if q.RoomID != "" && q.RoomID != detail.SourceRoomID {
		s.publishInbox(q.RoomID)
	}
	return cleanText + fmt.Sprintf("\n\n*Task [%s] (%s) has been closed as Done.*", detail.ID, detail.Title)
}

func (s *Server) applyInboxResourceGrant(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxResourceGrant(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.projectSvc == nil {
		return cleanText + "\n\n⚠️ Resource grant is unavailable: project service is unconfigured."
	}
	if strings.TrimSpace(q.OwnerID) == "" {
		return cleanText + "\n\n⚠️ Only an authenticated Owner conversation can grant resource access."
	}
	projectID := strings.TrimSpace(action.ProjectID)
	resourceID := strings.TrimSpace(action.ResourceID)
	scope := strings.TrimSpace(action.Scope)
	if scope == "" {
		if strings.TrimSpace(action.TaskID) != "" {
			scope = "task"
		} else {
			scope = "project"
		}
	}
	ttl := time.Duration(0)
	if action.TTLMinutes > 0 {
		ttl = time.Duration(action.TTLMinutes) * time.Minute
	}
	_, grant, err := s.projectSvc.GrantResourceAccess(ctx, projectID, resourceID, scope, strings.TrimSpace(action.TaskID), q.OwnerID, ttl)
	if err != nil {
		return cleanText + fmt.Sprintf("\n\n⚠️ Could not grant access to %s: %v", resourceID, err)
	}
	parts := strings.SplitN(resourceID, ":", 2)
	category, resourceName := parts[0], ""
	if len(parts) > 1 {
		resourceName = parts[1]
	}
	recordResourceAudit(ResourceAuditEvent{
		TaskID:        grant.TaskID,
		ProjectID:     projectID,
		ActorID:       q.OwnerID,
		ResourceID:    resourceID,
		Category:      category,
		ResourceName:  resourceName,
		Operation:     "grant",
		Decision:      "allow",
		ReasonCode:    "owner_chat_approved",
		PolicyVersion: grant.PolicyVersion,
	})
	if action.RetryTask && strings.TrimSpace(action.TaskID) != "" && s.taskSvc != nil {
		taskID := strings.TrimSpace(action.TaskID)
		if detail, getErr := s.taskSvc.GetTaskDetail(ctx, taskID); getErr == nil && detail != nil && detail.Status == task.TaskStatusBlocked {
			if _, retryErr := s.taskSvc.RetryTask(ctx, taskID, q.OwnerID, "", "", "Resumed after Owner granted "+resourceID+" in chat."); retryErr != nil {
				return cleanText + fmt.Sprintf("\n\n⚠️ Access granted to %s, but could not resume task %s: %v", resourceID, taskID, retryErr)
			}
			s.kickTaskLaunches()
		}
	}
	if cleanText == "" {
		return fmt.Sprintf("Akses `%s` sudah diizinkan (%s).", resourceID, scope)
	}
	return cleanText
}

func (s *Server) applyInboxTaskCancel(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxTaskCancel(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.taskSvc == nil {
		return cleanText + "\n\n⚠️ Task cancellation is unavailable: task service is unconfigured."
	}
	author := q.OwnerID
	if author == "" {
		author = "scrum_master"
	}

	s.stopActiveTaskExecution(ctx, action.TaskID)
	_, cancelErr := s.taskSvc.CancelTask(ctx, action.TaskID, author)
	if cancelErr != nil {
		// Nothing is running, so there is no attempt to cancel (e.g. a blocked or
		// backlog task without attempts). Move the task directly to cancelled.
		cancelled := task.TaskStatusCancelled
		note := action.Reason
		if note == "" {
			note = "Cancelled upon user request in chat"
		}
		_, updateErr := s.taskSvc.UpdateTask(ctx, action.TaskID, author, task.UpdateTaskRequest{
			Status:       &cancelled,
			CompleteNote: &note,
		})
		if updateErr != nil && !errors.Is(cancelErr, task.ErrInvalidTaskInput) && !errors.Is(cancelErr, task.ErrAttemptNotFound) {
			return cleanText + fmt.Sprintf("\n\n⚠️ Could not cancel task %s: %v", action.TaskID, cancelErr)
		}
	} else if action.Reason != "" {
		note := action.Reason
		if _, err := s.taskSvc.UpdateTask(ctx, action.TaskID, author, task.UpdateTaskRequest{
			CompleteNote: &note,
		}); err != nil {
			log.Printf("[inbox-task-action] task=%s update cancel reason failed: %v", action.TaskID, err)
		}
	}

	if detail, err := s.taskSvc.GetTaskDetail(ctx, action.TaskID); err == nil && detail != nil {
		if s.projectStudioRepo != nil && detail.Status == task.TaskStatusCancelled {
			if err := s.projectStudioRepo.UpdateTaskStatus(ctx, action.TaskID, task.TaskStatusCancelled); err != nil {
				log.Printf("[inbox-task-action] task=%s sync studio status=cancelled failed: %v", action.TaskID, err)
			}
		}
		s.closeOpenTaskPullRequestAsync(ctx, author, detail)
		if detail.SourceRoomID != "" {
			s.publishInbox(detail.SourceRoomID)
		}
		if q.RoomID != "" && q.RoomID != detail.SourceRoomID {
			s.publishInbox(q.RoomID)
		}
		return cleanText + fmt.Sprintf("\n\n*Task [%s] (%s) has been cancelled.*", detail.ID, detail.Title)
	}
	return cleanText + fmt.Sprintf("\n\n*Task [%s] has been cancelled.*", action.TaskID)
}

func (s *Server) applyInboxTaskReopen(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxTaskReopen(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.taskSvc == nil {
		return cleanText + "\n\n⚠️ Task reopen is unavailable: task service is unconfigured."
	}
	author := q.OwnerID
	if author == "" {
		author = "scrum_master"
	}

	backlogStatus := task.TaskStatusBacklog
	note := action.Reason
	if note == "" {
		note = "Reopened upon user request in chat"
	}
	_, updateErr := s.taskSvc.UpdateTask(ctx, action.TaskID, author, task.UpdateTaskRequest{
		Status:       &backlogStatus,
		CompleteNote: &note,
	})
	if updateErr != nil {
		return cleanText + fmt.Sprintf("\n\n⚠️ Could not reopen task %s: %v", action.TaskID, updateErr)
	}

	if detail, err := s.taskSvc.GetTaskDetail(ctx, action.TaskID); err == nil && detail != nil {
		if detail.SourceRoomID != "" {
			s.publishInbox(detail.SourceRoomID)
		}
		if q.RoomID != "" && q.RoomID != detail.SourceRoomID {
			s.publishInbox(q.RoomID)
		}
		return cleanText + fmt.Sprintf("\n\n*Task [%s] (%s) has been reopened and moved to Backlog.*", detail.ID, detail.Title)
	}
	return cleanText + fmt.Sprintf("\n\n*Task [%s] has been reopened and moved to Backlog.*", action.TaskID)
}

func parseInboxTaskLink(content string) (string, *inboxTaskLinkAction, error) {
	const marker = "```cuan-task-link\n"
	normalized := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	start := strings.Index(normalized, marker)
	if start < 0 {
		return content, nil, nil
	}
	bad := errors.New("Invalid task link action.")
	if strings.Count(normalized, marker) != 1 || !strings.HasSuffix(normalized, "```") {
		return "", nil, bad
	}
	raw := normalized[start+len(marker) : len(normalized)-3]
	var a inboxTaskLinkAction
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32000 || decoder.Decode(&a) != nil {
		return "", nil, bad
	}
	if decoder.Decode(new(any)) != io.EOF {
		return "", nil, bad
	}
	if strings.TrimSpace(a.TaskID) == "" {
		return "", nil, bad
	}
	return strings.TrimSpace(normalized[:start]), &a, nil
}

func (s *Server) applyInboxTaskLink(ctx context.Context, q db.InboxRequest, content string) string {
	cleanText, action, err := parseInboxTaskLink(content)
	if err != nil {
		return err.Error()
	}
	if action == nil {
		return content
	}
	if s.taskSvc == nil {
		return cleanText + "\n\n⚠️ Task service is unavailable."
	}
	taskID := strings.TrimSpace(action.TaskID)
	roomID := strings.TrimSpace(action.RoomID)
	if roomID == "" {
		roomID = q.RoomID
	}
	if roomID == "" {
		return cleanText + "\n\n⚠️ Room ID tidak tersedia untuk menautkan task."
	}
	updated, err := s.taskSvc.UpdateTask(ctx, taskID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &roomID})
	if err != nil {
		return cleanText + fmt.Sprintf("\n\n⚠️ Gagal menautkan task `%s` ke percakapan ini: %v", taskID, err)
	}
	s.publishInbox(roomID)
	linkTask := task.Task{ID: taskID, SourceRoomID: roomID}
	if updated != nil {
		linkTask = *updated
	}
	return cleanText + fmt.Sprintf("\n\n✓ Task `%s` telah ditautkan ke percakapan ini.\n\n[View work](%s)", taskID, taskRoomWebPath(linkTask, roomID))
}
