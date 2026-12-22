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

func (s *Server) handleTaskAgentSourceAttachment(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "attachmentID"))
	if id == "" {
		respondJSONError(w, http.StatusNotFound, "Task source attachment not found")
		return
	}
	allowed := false
	for _, attachment := range s.taskAgentSourceAttachments(r.Context(), latest) {
		if attachment.ID == id {
			allowed = true
			break
		}
	}
	if !allowed {
		respondJSONError(w, http.StatusNotFound, "Task source attachment not found")
		return
	}
	owner, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusNotFound, "Task source attachment not found")
		return
	}
	attachment, path, err := loadInboxAttachment(owner, id)
	if err != nil || attachment.ID != id {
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
