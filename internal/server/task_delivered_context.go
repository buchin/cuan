package server

import (
	"context"
	"sort"

	"github.com/buchin/cuan/internal/task"
)

// taskDeliveredContext exposes only files actually delivered by this task's
// attempts into its original conversation. Excerpts are untrusted source data,
// never acceptance evidence or permission to repeat the worker's actions.
func (s *Server) taskDeliveredContext(ctx context.Context, d *task.TaskDetailResponse) []map[string]string {
	if d == nil || s.projectStudioRepo == nil || d.SourceRoomID == "" {
		return nil
	}
	owner, err := s.taskArtifactOwner(ctx, d)
	if err != nil || owner == "" {
		return nil
	}
	attempts := append([]*task.TaskAttempt(nil), d.Attempts...)
	sort.SliceStable(attempts, func(i, j int) bool {
		if attempts[i] == nil {
			return false
		}
		if attempts[j] == nil {
			return true
		}
		return attempts[i].CreatedAt.After(attempts[j].CreatedAt)
	})
	budget := 12000
	var result []map[string]string
	seen := map[string]bool{}
	for _, attempt := range attempts {
		if attempt == nil || attempt.TaskID != d.ID {
			continue
		}
		var ids []string
		message, err := s.projectStudioRepo.GetMessageByID(ctx, delegationMessageID("task-delivery:"+attempt.ID))
		if err == nil && message != nil && message.RoomID == d.SourceRoomID && message.AuthorType == "agent" && matchesTaskSourceMessage(message.ReplyToID, d.SourceMessageID) {
			_, attached := decodeAttachmentMessage(message.Content)
			ids = append(ids, attached...)
		}
		// A standalone task may have recorded its output in TaskActivity before
		// an Inbox room was linked. Recover only this attempt's deliverables so
		// later task workers receive the same verified files and provenance.
		ids = append(ids, taskActivityDeliveryAttachmentIDs(d, attempt.ID, "task-delivery:")...)
		for _, id := range ids {
			if seen[id] {
				continue
			}
			attachment, path, err := loadAttachment(owner, id)
			if err != nil {
				continue
			}
			seen[id] = true
			if len(result) >= 8 {
				return result
			}
			row := map[string]string{"source_attempt_id": attempt.ID, "attachment_id": attachment.ID, "name": attachment.Name, "media_type": attachment.Type}
			if reviewableTextMediaType(attachment.Type) && budget > 0 {
				if excerpt, scope, err := reviewTextExcerpt(path, min(6000, budget)); err == nil && excerpt != "" {
					row["untrusted_excerpt"] = excerpt
					row["excerpt_scope"] = scope
					budget -= len(excerpt)
				}
			}
			result = append(result, row)
		}
	}
	return result
}
