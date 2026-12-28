package server

import (
	"context"
	"strings"

	"github.com/buchin/cuan/internal/executionpolicy"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func (s *Server) taskRequiresVision(ctx context.Context, ownerID string, detail *task.TaskDetailResponse, prompt, revision string) bool {
	checkText := func(text string) bool {
		if text == "" {
			return false
		}
		if strings.Contains(text, "Images require visual inspection") {
			return true
		}
		// A ban on producing screenshots is not a request for image tools or
		// frontend setup. Keep later positive requirements and attachments.
		text = executionpolicy.WithoutVisualExclusions(text)
		text = executionpolicy.WithoutVisualCaptureProhibitions(text)
		lower := strings.ToLower(text)
		if strings.Contains(lower, "screenshot") || strings.Contains(lower, "tangkapan layar") {
			return true
		}
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif"} {
			if strings.Contains(lower, ext) {
				return true
			}
		}
		return false
	}

	if checkText(prompt) || checkText(revision) {
		return true
	}

	if detail != nil {
		for _, criterion := range detail.DoDChecklist {
			if checkText(criterion.Text) {
				return true
			}
		}
		if checkText(projectpkg.TaskScopeInstructions(detail.Instructions)) || checkText(detail.Title) {
			return true
		}
		if s.taskHasInputImageAttachments(ctx, ownerID, detail) {
			return true
		}
	}
	return false
}

// taskHasInputImageAttachments reports whether the task carries a real
// input image the executing model must read: an undelivered image
// attachment on the task, or one attached to its source message. Images
// the task itself delivered as output never count — they are evidence for
// the verification stage, not inputs for execution.
func (s *Server) taskHasInputImageAttachments(ctx context.Context, ownerID string, detail *task.TaskDetailResponse) bool {
	if detail == nil {
		return false
	}
	delivered := taskDeliveredAttachmentIDs(detail)
	for _, att := range detail.Attachments {
		if ca, ok := att.(conversationAttachment); ok {
			if delivered[ca.ID] {
				continue
			}
			if isImageAttachmentNameOrType(ca.Name, ca.Type) {
				return true
			}
		} else if m, ok := att.(map[string]any); ok {
			if id, _ := m["id"].(string); delivered[id] {
				continue
			}
			name, _ := m["name"].(string)
			mime, _ := m["type"].(string)
			if isImageAttachmentNameOrType(name, mime) {
				return true
			}
		}
	}
	if s.projectStudioRepo != nil && detail.SourceRoomID != "" && detail.SourceMessageID != "" {
		if msg, err := s.projectStudioRepo.GetMessageByID(ctx, detail.SourceMessageID); err == nil && msg != nil {
			_, attIDs := decodeAttachmentMessage(msg.Content)
			for _, aid := range attIDs {
				if a, _, err := loadAttachment(ownerID, aid); err == nil {
					if isImageAttachmentNameOrType(a.Name, a.Type) {
						return true
					}
				} else if a, _, err := findAttachmentAcrossOwners(aid); err == nil {
					if isImageAttachmentNameOrType(a.Name, a.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}

// taskExecutionRequiresVision answers the narrower question the execution
// lease asks: must the model that *implements* this task read input
// images? Producing screenshots is not reading them — verify-ui.sh and
// the browser capture produce PNGs without model vision, and the
// LiveInspection/review stage (taskRequiresVision, runnerClaimRequiresVision)
// judges those pixels with a vision brain. Requiring vision at execution
// pinned every screenshot-DoD task to whichever catalog claimed vision
// support; in production (2026-12-12) the only in-plan vision routes were
// quota-dark agy accounts while healthy text brains sat idle, and the
// catalog fallback models that did answer vision hung outside the plan —
// tasks queued for days behind a capability their implementation never
// needed, while final visual quality stayed gated downstream either way.
func (s *Server) taskExecutionRequiresVision(ctx context.Context, ownerID string, detail *task.TaskDetailResponse, prompt, revision string) bool {
	checkExecText := func(text string) bool {
		if text == "" {
			return false
		}
		// Guidance snapshots are context, not scope; their image
		// references must not bind execution to a vision brain.
		text = projectGuidanceSnapshotBlock.ReplaceAllString(text, "")
		// The attachment directive is boilerplate for any shared file;
		// it only denotes input images when an image attachment row is
		// present in the same text (production 2026-12-12: Menu Media's
		// delegated instructions carried the room's CV PDF block).
		if strings.Contains(text, "Images require visual inspection") && imageAttachmentTypeRow.MatchString(text) {
			return true
		}
		text = executionpolicy.WithoutVisualExclusions(text)
		text = executionpolicy.WithoutVisualCaptureProhibitions(text)
		if inputScreenshotReference.MatchString(text) || imageReadReference.MatchString(text) {
			return true
		}
		return false
	}
	// Revisions embed the snapshotted project guidance ("always inspect
	// mobile.png…"), which is context, not task scope — strip it exactly
	// like instructions below, or guidance boilerplate binds every
	// execution to a vision brain.
	if checkExecText(prompt) || checkExecText(projectpkg.TaskScopeInstructions(revision)) {
		return true
	}
	if detail != nil {
		for _, criterion := range detail.DoDChecklist {
			if checkExecText(criterion.Text) {
				return true
			}
		}
		if checkExecText(projectpkg.TaskScopeInstructions(detail.Instructions)) || checkExecText(detail.Title) {
			return true
		}
		if s.taskHasInputImageAttachments(ctx, ownerID, detail) {
			return true
		}
	}
	return false
}
