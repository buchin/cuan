package server

import (
	"strings"

	"github.com/buchin/cuan/internal/server/notificationsfilter"
)

func humanizeTaskTitle(raw string) string {
	return notificationsfilter.HumanizeTaskTitle(raw)
}

func isIgnoredAgentPushContent(content string) bool {
	return notificationsfilter.IsIgnoredAgentPushContent(content)
}

func isIntermediateRunnerMessage(authorName, content string) bool {
	return notificationsfilter.IsIntermediateRunnerMessage(authorName, content)
}

func cleanNotificationSnippet(content string) string {
	if strings.HasPrefix(content, attachmentEnvelope) {
		text, _ := decodeAttachmentMessage(content)
		content = text
	}
	return notificationsfilter.CleanSnippet(content)
}
