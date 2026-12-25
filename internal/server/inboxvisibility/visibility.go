package inboxvisibility

import (
	"strings"

	"github.com/buchin/cuan/internal/db"
)

// InternalReviewInput reports whether m is an internal coordinator review input.
func InternalReviewInput(m db.ProjectMessage) bool {
	return db.IsInternalInboxReviewInput(m)
}

// IsSystemLifecycleNotice identifies internal system status/lifecycle events.
func IsSystemLifecycleNotice(m db.ProjectMessage) bool {
	if m.AuthorType == "system" {
		if m.AuthorID == "cuan_system_lifecycle" || m.AuthorID == "system_lifecycle" || m.AuthorID == "system_status" {
			return true
		}
		content := strings.TrimSpace(m.Content)
		if strings.HasPrefix(content, "Sistem baru saja diperbarui.") ||
			strings.HasPrefix(content, "Penyimpanan server sempat penuh.") ||
			strings.HasPrefix(content, "Kapasitas AI sedang disesuaikan.") ||
			strings.HasPrefix(content, "Pekerjaan sebelumnya sempat terhenti.") ||
			strings.HasPrefix(content, "Cuan memeriksa hasil pekerjaan") ||
			strings.HasPrefix(content, "Cuan memeriksa laporan yang sudah tersimpan") {
			return true
		}
	}
	return false
}

// HasOnlySystemLifecycleNotices reports whether messages contain only lifecycle or review inputs.
func HasOnlySystemLifecycleNotices(messages []db.ProjectMessage) bool {
	if len(messages) == 0 {
		return false
	}
	for _, m := range messages {
		if !IsSystemLifecycleNotice(m) && !InternalReviewInput(m) {
			return false
		}
	}
	return true
}

// IsTransientSystemUpdateNotice identifies transient toast-only update notices.
func IsTransientSystemUpdateNotice(m db.ProjectMessage) bool {
	return db.IsTransientSystemUpdateNotice(m)
}

// VisibleMessages filters out internal review inputs and transient system notices.
func VisibleMessages(messages []db.ProjectMessage) []db.ProjectMessage {
	result := make([]db.ProjectMessage, 0, len(messages))
	for _, m := range messages {
		if !InternalReviewInput(m) && !IsTransientSystemUpdateNotice(m) {
			result = append(result, m)
		}
	}
	return result
}

// ClientPreviewMessage selects the best message for list previews.
func ClientPreviewMessage(messages []db.ProjectMessage) *db.ProjectMessage {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if InternalReviewInput(m) || IsSystemLifecycleNotice(m) {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if (strings.HasPrefix(content, "[View work](/tasks/") || strings.HasPrefix(content, "[View work](/projects/")) && strings.HasSuffix(content, ")") {
			continue
		}
		return &messages[i]
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if !InternalReviewInput(messages[i]) {
			return &messages[i]
		}
	}
	return nil
}
