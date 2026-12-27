package server

import (
	"context"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

// taskAgentInputAttachment is the safe, task-scoped view of an Inbox source
// file. It exposes neither the server's storage path nor the owner's general
// attachment endpoint.
type taskAgentInputAttachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

func (s *Server) taskAgentSourceAttachments(ctx context.Context, detail *task.TaskDetailResponse) []taskAgentInputAttachment {
	if s == nil || detail == nil || detail.SourceRoomID == "" || detail.SourceMessageID == "" || s.projectStudioRepo == nil {
		return nil
	}
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return nil
	}
	owner, err := s.taskArtifactOwner(ctx, detail)
	if err != nil || owner == "" {
		return nil
	}
	requests, err := store.ListInboxRequests(ctx, detail.SourceRoomID)
	if err != nil {
		return nil
	}
	var sourceRequest *db.InboxRequest
	for i := range requests {
		request := &requests[i]
		if request.OwnerID == owner && request.MessageID == detail.SourceMessageID && request.State != "canceled" && request.State != "cancelled" && request.State != "cancelling" {
			sourceRequest = request
			break
		}
	}
	if sourceRequest == nil {
		return nil
	}

	ids := s.inboxAttachmentIDs(ctx, *sourceRequest)
	out := make([]taskAgentInputAttachment, 0, len(ids))
	for _, id := range ids {
		attachment, _, err := loadInboxAttachment(owner, id)
		if err != nil || attachment.ID != id {
			continue
		}
		out = append(out, taskAgentInputAttachment{
			ID: id, Name: attachment.Name, Type: attachment.Type, Size: attachment.Size,
			URL: "/attachments/" + id,
		})
	}
	return out
}

func (s *Server) taskAgentAuthorizedAttachment(ctx context.Context, latest *task.TaskDetailResponse, id string) (conversationAttachment, string, bool) {
	if id == "" || latest == nil {
		return conversationAttachment{}, "", false
	}
	for _, attachment := range s.taskAgentSourceAttachments(ctx, latest) {
		if attachment.ID != id {
			continue
		}
		owner, err := s.taskArtifactOwner(ctx, latest)
		if err != nil {
			return conversationAttachment{}, "", false
		}
		loaded, path, err := loadInboxAttachment(owner, id)
		if err != nil || loaded.ID != id {
			return conversationAttachment{}, "", false
		}
		return loaded, path, true
	}
	// Deliverables published by earlier attempts of this exact task are
	// already listed in delivered_artifacts; serve them strictly read-only so
	// verifiers never fall back to stale temp directories on disk.
	for _, ref := range s.taskDeliveredAttachmentRefs(ctx, latest, 0) {
		if ref.attachment.ID == id {
			return ref.attachment, ref.path, true
		}
	}
	return conversationAttachment{}, "", false
}

func (s *Server) handleTaskAgentSourceAttachment(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "attachmentID"))
	attachment, path, found := s.taskAgentAuthorizedAttachment(r.Context(), latest, id)
	if !found {
		respondJSONError(w, http.StatusNotFound, "Task source attachment not found")
		return
	}
	contentType := strings.TrimSpace(attachment.Type)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(attachment.Name)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeFile(w, r, path)
}
