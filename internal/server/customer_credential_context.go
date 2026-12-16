package server

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
)

const customerCredentialRedacted = "[REDACTED]"

type customerCredentialProjectionKey struct{}

func withCustomerCredentialProjection(r *http.Request) *http.Request {
	_, _, agentTurn := auth.InboxTurnSessionBinding(auth.ExtractToken(r))
	if agentTurn || r.URL.Query().Get("redact_customer_credentials") == "1" {
		return r.WithContext(context.WithValue(r.Context(), customerCredentialProjectionKey{}, true))
	}
	return r
}

// Project visitor messages for automated consumers. The Inbox retains the
// original supporting evidence for authorized support staff.
func redactCustomerCredentialContext(messages []db.ProjectMessage) []db.ProjectMessage {
	projected := slices.Clone(messages)
	var pendingAuthor string
	for i := range projected {
		message := &projected[i]
		if message.AuthorType != "user" || message.AuthorID == "operator_user" {
			pendingAuthor = ""
			continue
		}
		body, attachments := decodeAttachmentMessage(message.Content)
		safe := agent.MaskSecrets(body, nil)
		if pendingAuthor != "" && message.AuthorID == pendingAuthor && isStandaloneCredentialValue(body) {
			safe = customerCredentialRedacted
		}
		pendingAuthor = ""
		lastLine := strings.TrimSpace(body)
		if newline := strings.LastIndexByte(lastLine, '\n'); newline >= 0 {
			lastLine = strings.TrimSpace(lastLine[newline+1:])
		}
		if credentialLabelWithoutValue(lastLine) {
			pendingAuthor = message.AuthorID
		}
		if safe != body {
			message.Content = encodeAttachmentMessage(safe, attachments)
		}
	}
	return projected
}

func credentialLabelWithoutValue(text string) bool {
	label := strings.ToLower(strings.TrimSpace(text))
	if !strings.HasSuffix(label, ":") && !strings.HasSuffix(label, "=") {
		return false
	}
	switch strings.Trim(strings.TrimSpace(label[:len(label)-1]), "*") {
	case "password", "kata sandi", "ssh password", "root password", "api key", "api_key", "token":
		return true
	}
	return false
}

func isStandaloneCredentialValue(text string) bool {
	fields := strings.Fields(text)
	return len(fields) == 1 && !credentialLabelWithoutValue(fields[0])
}
