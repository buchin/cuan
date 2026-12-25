package server

import (
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxtool"
)

type inboxToolDetailRecorder = inboxtool.Recorder

func newInboxToolDetailRecorder(workspace string) *inboxToolDetailRecorder {
	return inboxtool.NewRecorder(workspace, cleanInboxToolName, isSafeInboxTool)
}

func visibleInboxToolText(kind, text string) string {
	return inboxtool.VisibleToolText(kind, text)
}

func visibleInboxSteps(steps []db.InboxStep) []db.InboxStep {
	return inboxtool.VisibleSteps(steps)
}

func ownerVisibleInboxRequest(request db.InboxRequest) db.InboxRequest {
	return inboxtool.OwnerVisibleRequest(request)
}
