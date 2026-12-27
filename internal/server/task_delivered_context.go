package server

import (
	"context"
	"sort"

	"github.com/buchin/cuan/internal/task"
)

type deliveredAttachmentRef struct {
	attemptID  string
	attachment conversationAttachment
	path       string
}

func (s *Server) taskDeliveredAttachmentRefs(ctx context.Context, d *task.TaskDetailResponse, limit int) []deliveredAttachmentRef {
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
	var refs []deliveredAttachmentRef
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
			if err != nil || attachment.ID != id {
				continue
			}
			seen[id] = true
			refs = append(refs, deliveredAttachmentRef{
				attemptID:  attempt.ID,
				attachment: attachment,
				path:       path,
			})
			if limit > 0 && len(refs) >= limit {
				return refs
			}
		}
	}
	return refs
}

// taskDeliveredContext exposes only files actually delivered by this task's
// attempts into its original conversation. Excerpts are untrusted source data,
// never acceptance evidence or permission to repeat the worker's actions.
func (s *Server) taskDeliveredContext(ctx context.Context, d *task.TaskDetailResponse) []map[string]string {
	refs := s.taskDeliveredAttachmentRefs(ctx, d, 8)
	if len(refs) == 0 {
		return nil
	}
	budget := 12000
	result := make([]map[string]string, 0, len(refs))
	for _, ref := range refs {
		row := map[string]string{
			"source_attempt_id": ref.attemptID,
			"attachment_id":     ref.attachment.ID,
			"name":              ref.attachment.Name,
			"media_type":        ref.attachment.Type,
			"url":               "/attachments/" + ref.attachment.ID,
		}
		if reviewableTextMediaType(ref.attachment.Type) && budget > 0 {
			if excerpt, scope, err := reviewTextExcerpt(ref.path, min(6000, budget)); err == nil && excerpt != "" {
				row["untrusted_excerpt"] = excerpt
				row["excerpt_scope"] = scope
				budget -= len(excerpt)
			}
		}
		result = append(result, row)
	}
	return result
}
