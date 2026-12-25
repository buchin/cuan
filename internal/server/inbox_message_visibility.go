package server

import (
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxvisibility"
)

func internalInboxReviewInput(m db.ProjectMessage) bool {
	return inboxvisibility.InternalReviewInput(m)
}

func isSystemLifecycleNotice(m db.ProjectMessage) bool {
	return inboxvisibility.IsSystemLifecycleNotice(m)
}

func hasOnlySystemLifecycleNotices(messages []db.ProjectMessage) bool {
	return inboxvisibility.HasOnlySystemLifecycleNotices(messages)
}

func isTransientSystemUpdateNotice(m db.ProjectMessage) bool {
	return inboxvisibility.IsTransientSystemUpdateNotice(m)
}

func visibleInboxMessages(messages []db.ProjectMessage) []db.ProjectMessage {
	return inboxvisibility.VisibleMessages(messages)
}

func clientPreviewMessage(messages []db.ProjectMessage) *db.ProjectMessage {
	return inboxvisibility.ClientPreviewMessage(messages)
}
