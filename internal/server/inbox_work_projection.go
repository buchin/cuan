package server

import (
	"context"
	"regexp"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

type inboxWorkUpdate struct {
	TaskID    string `json:"task_id"`
	AttemptID string `json:"attempt_id,omitempty"`
	Kind      string `json:"kind"` // progress/files live in Detail; result may remain speech.
}

var workLink = regexp.MustCompile(`/tasks/([A-Za-z0-9_-]+)(?:[)\]\s]|$)`)

// fileDeliveryRefsFromRefs maps native file-delivery message IDs to the work
// ref that owns them. Delivery messages carry a fixed envelope text, so their
// identity is the deterministic ID derived from the attempt, never the wording.
func fileDeliveryRefsFromRefs(refs []task.InboxWorkRef) map[string]task.InboxWorkRef {
	files := map[string]task.InboxWorkRef{}
	for _, ref := range refs {
		for _, prefix := range []string{"task-delivery:", "task-visual-delivery:"} {
			files[delegationMessageID(prefix+ref.AttemptID)] = ref
		}
	}
	return files
}

// inboxFileDeliveryRefs loads the native file-delivery identities for a room.
// Formatted-message projection uses the same identities as inboxWorkUpdates:
// a delivery message is background work (its bubble is suppressed client-side
// via work_update), but its DTO must survive backend filtering or the owner
// loses the delivered files entirely.
func (s *Server) inboxFileDeliveryRefs(ctx context.Context, room string) map[string]task.InboxWorkRef {
	if s.taskSvc == nil {
		return map[string]task.InboxWorkRef{}
	}
	reader, ok := s.taskSvc.Store().(task.InboxWorkRefStore)
	if !ok {
		return map[string]task.InboxWorkRef{}
	}
	refs, err := reader.InboxWorkRefs(ctx, room)
	if err != nil {
		return map[string]task.InboxWorkRef{}
	}
	return fileDeliveryRefsFromRefs(refs)
}

// Native identities, not the wording of an arbitrary agent message, distinguish
// background work from conversation. Projection never deletes stored messages.
func (s *Server) inboxWorkUpdates(ctx context.Context, room string, messages []db.ProjectMessage) map[string]*inboxWorkUpdate {
	result := map[string]*inboxWorkUpdate{}
	if s.taskSvc == nil {
		return result
	}
	reader, ok := s.taskSvc.Store().(task.InboxWorkRefStore)
	if !ok {
		return result
	}
	refs, err := reader.InboxWorkRefs(ctx, room)
	if err != nil {
		return result
	}
	latest := map[string]task.InboxWorkRef{}
	for _, ref := range refs {
		if current, ok := latest[ref.TaskID]; !ok || ref.AttemptNumber > current.AttemptNumber {
			latest[ref.TaskID] = ref
		}
	}
	files := fileDeliveryRefsFromRefs(refs)
	// Match application-owned message IDs to durable launches, never keyword-filter
	// ordinary speech. An unresolved failure remains visible; obsolete recovery
	// failures move to Detail only when a current continuation is recorded.
	launchMessages := map[string]string{}
	// Inline launch responses are saved as ordinary Inbox request replies, so
	// retain their durable request identity for the same stale-failure projection.
	// Active launches only suppress canonical busy/concurrent launch boilerplate;
	// ordinary conversational replies written by the coordinator stay visible.
	launchReplies := map[string]string{}
	activeLaunchReplies := map[string]string{}
	if launches, ok := s.taskSvc.Store().(task.InboxLaunchRefStore); ok {
		if refs, err := launches.InboxLaunchRefs(ctx, room); err == nil {
			current := map[string]task.InboxLaunchRef{}
			continuing := map[string]bool{}
			for _, l := range refs {
				old, exists := current[l.TaskID]
				if !exists || l.CreatedAt.After(old.CreatedAt) || l.CreatedAt.Equal(old.CreatedAt) && l.ID > old.ID {
					current[l.TaskID] = l
				}
			}
			for id, l := range current {
				continuing[id] = l.State == "queued" || l.State == "claimed" || l.State == "started" && latest[id].Status == task.TaskStatusDoing
			}
			for _, l := range refs {
				launchMessages[delegationMessageID(l.RequestID+":notice")] = l.TaskID
				obsolete := continuing[l.TaskID] || latest[l.TaskID].Status == task.TaskStatusDone
				internalRecovery := l.SafeError == staleInspectionLaunchReason || l.SafeError == supersededRecoveryLaunchReason || task.IsInspectionPreparationStop(l.State, l.SafeError)
				settled := latest[l.TaskID].Status == task.TaskStatusReview || latest[l.TaskID].Status == task.TaskStatusDone
				attemptSupersedes := latest[l.TaskID].AttemptCreatedAt.After(l.CreatedAt)
				superseded := internalRecovery && obsolete || settled || attemptSupersedes
				currentLaunch := current[l.TaskID].ID == l.ID
				active := currentLaunch && (l.State == "queued" || l.State == "claimed" || l.State == "started")
				if active || l.State == "stopped" && superseded {
					launchMessages[delegationMessageID("launch-outcome:"+l.ID+":"+l.State)] = l.TaskID
					if l.State == "stopped" && superseded {
						if l.RequestID != "" {
							launchReplies[l.RequestID] = l.TaskID
						}
						if l.SourceRequestID != "" {
							launchReplies[l.SourceRequestID] = l.TaskID
						}
					} else {
						if l.RequestID != "" {
							activeLaunchReplies[l.RequestID] = l.TaskID
						}
						if l.SourceRequestID != "" {
							activeLaunchReplies[l.SourceRequestID] = l.TaskID
						}
					}
				}
			}
		}
	}
	byID := map[string]db.ProjectMessage{}
	for _, m := range messages {
		byID[m.ID] = m
		if taskID, ok := launchMessages[m.ID]; ok && m.RoomID == room && (m.AuthorType == "system" || m.AuthorType == "agent") {
			result[m.ID] = &inboxWorkUpdate{TaskID: taskID, Kind: "progress"}
			continue
		}
		if ref, ok := files[m.ID]; ok && m.AuthorType == "agent" && matchesTaskSourceMessage(m.ReplyToID, ref.SourceMessageID) {
			result[m.ID] = &inboxWorkUpdate{TaskID: ref.TaskID, AttemptID: ref.AttemptID, Kind: "files"}
		} else if m.AuthorType == "agent" {
			matches := workLink.FindStringSubmatch(m.Content)
			trimmed := strings.TrimSpace(m.Content)
			if len(matches) == 2 && (trimmed == "[View work](/tasks/"+matches[1]+")" || (strings.HasPrefix(trimmed, "[View work](/projects/") && strings.HasSuffix(trimmed, "/tasks/"+matches[1]+")"))) {
				if ref, ok := latest[matches[1]]; ok {
					result[m.ID] = &inboxWorkUpdate{TaskID: ref.TaskID, Kind: "progress"}
				}
			}
		}
	}
	if repo, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
		requests, err := repo.ListInboxRequests(ctx, room)
		if err != nil {
			return result
		}
		latestResult := map[string]db.InboxRequest{}
		for _, q := range requests {
			if q.RoomID != room {
				continue
			}
			if reply, exists := byID[q.ReplyID]; exists && reply.RoomID == room && reply.AuthorType == "agent" {
				if taskID, ok := launchReplies[q.RequestID]; ok {
					result[q.ReplyID] = &inboxWorkUpdate{TaskID: taskID, Kind: "progress"}
				} else if taskID, ok := activeLaunchReplies[q.RequestID]; ok && isSuppressedLaunchReplyContent(reply.Content) {
					result[q.ReplyID] = &inboxWorkUpdate{TaskID: taskID, Kind: "progress"}
				}
				// A newly created task uses a deterministic task-run request ID,
				// not q.RequestID. Its launch reply still points at the exact task
				// sourced from q.MessageID; a later attempt makes an earlier launch
				// failure boilerplate historical progress, while keeping genuine
				// conversational coordinator replies visible in the chat.
				if isSuppressedLaunchReplyContent(reply.Content) {
					for _, match := range workLink.FindAllStringSubmatch(reply.Content, -1) {
						if len(match) != 2 {
							continue
						}
						ref, ok := latest[match[1]]
						if ok && ref.SourceMessageID == q.MessageID && ref.AttemptCreatedAt.After(q.CreatedAt) {
							result[q.ReplyID] = &inboxWorkUpdate{TaskID: ref.TaskID, Kind: "progress"}
							break
						}
					}
				}
			}
			input, ok := byID[q.MessageID]
			if !ok || input.AuthorType != "system" || input.AuthorID != "cuan_work_review" {
				continue
			}
			match := workLink.FindStringSubmatch(input.Content)
			if len(match) != 2 {
				continue
			}
			ref, ok := latest[match[1]]
			if !ok {
				continue
			}
			reply, exists := byID[q.ReplyID]
			if !exists || reply.AuthorType != "agent" {
				continue
			}
			result[q.ReplyID] = &inboxWorkUpdate{TaskID: ref.TaskID, Kind: "progress"}
			if ref.Status == task.TaskStatusDone {
				if old, ok := latestResult[ref.TaskID]; !ok || q.CreatedAt.After(old.CreatedAt) || q.CreatedAt.Equal(old.CreatedAt) && q.RequestID > old.RequestID {
					latestResult[ref.TaskID] = q
				}
			}
		}
		for _, q := range latestResult {
			result[q.ReplyID].Kind = "result"
		}
	}
	return result
}

func isSuppressedLaunchReplyContent(content string) bool {
	trimmed := strings.TrimSpace(content)
	return isConcurrentTaskLaunchResponse("", trimmed) ||
		strings.HasPrefix(trimmed, unconfirmedLaunchResponseReason) ||
		strings.HasPrefix(trimmed, "Execution could not be confirmed.")
}

// Native diagnostics are an API-only read projection. They do not become saved
// task activities or inputs to acceptance/authorization evaluation.
func (s *Server) projectInboxLaunchDiagnostics(ctx context.Context, detail *task.TaskDetailResponse) {
	if detail == nil || detail.SourceRoomID == "" {
		return
	}
	reader, ok := s.taskSvc.Store().(task.InboxLaunchRefStore)
	if !ok {
		return
	}
	refs, err := reader.InboxLaunchRefs(ctx, detail.SourceRoomID)
	if err != nil {
		return
	}
	for _, ref := range refs {
		if ref.TaskID != detail.ID {
			continue
		}
		if ref.SafeError != "" && launchFailureSupersededByAttempt(ref, detail) {
			continue
		}
		body := "State: " + ref.State
		if ref.SafeError != "" {
			body += "\n" + ref.SafeError
		}
		detail.Activities = append(detail.Activities, &task.TaskActivity{ID: "launch:" + ref.ID, TaskID: detail.ID, ActivityType: "launch_diagnostic", Author: "system", Message: body, CreatedAt: ref.UpdatedAt})
	}
}

// A stopped launch error remains useful while it is the latest explanation for
// why approved work did not start. Once a newer attempt exists, or the task has
// reached a completed status, that old admission error is historical evidence
// rather than a current blocker and should not be projected as an active error.
func launchFailureSupersededByAttempt(ref task.InboxLaunchRef, detail *task.TaskDetailResponse) bool {
	if detail == nil {
		return false
	}
	if detail.Status == task.TaskStatusDone {
		return true
	}
	return detail.LatestAttempt != nil && detail.LatestAttempt.CreatedAt.After(ref.CreatedAt)
}
