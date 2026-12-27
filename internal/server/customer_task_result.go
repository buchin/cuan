package server

import (
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// Acceptance does not imply that a service outage was fixed. Use the evaluated
// result and an actual saved draft, never a domain-specific success template.
func acceptedCustomerTaskResult(d *task.TaskDetailResponse, explanation string, extraDrafts ...string) string {
	body := strings.TrimSpace(explanation)
	if body == "" {
		body = strings.TrimSpace(d.Summary)
	}
	body, embedded := splitCustomerReplyDraft(body)
	if body == "" {
		body = "Hasil pekerjaan sudah ditinjau."
	}
	draft := extractCustomerReplyDraft(d.CompleteNote)
	if draft == "" {
		draft = extractCustomerReplyDraft(d.Summary)
	}
	if draft == "" {
		draft = embedded
	}
	if draft == "" {
		for _, cand := range extraDrafts {
			clean := strings.TrimSpace(internalDraftLink.ReplaceAllString(cand, ""))
			if validCustomerReplyDraft(clean) {
				draft = clean
				break
			}
		}
	}
	if draft != "" {
		body += "\n\n" + formatCustomerReplyDraft(draft)
	}
	return deduplicateWorkLinks(body + "\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")")
}

const customerReplyDraftHeader = "**Customer reply draft:**"

func formatCustomerReplyDraft(draft string) string {
	return customerReplyDraftHeader + "\n> " + strings.ReplaceAll(draft, "\n", "\n> ")
}
