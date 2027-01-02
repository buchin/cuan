package db

import (
	"fmt"
	"strings"
)

// PublicationGapUncontained is the saved review finding for a result whose
// commit exists but is not contained in the observed live release. It is part
// of the review contract read back by the server package, so it lives here:
// the storage layer needs the same literal to recognise the hidden agent
// notice that carries it.
const PublicationGapUncontained = "Rilis hasil yang diperiksa belum tuntas."

// Hidden inbox messages are jobs and transient notices, not messages
// addressed to the person reading the inbox. Content search must exclude
// them BEFORE applying any per-room candidate bound; filtering afterwards
// lets a room's newest hidden matches crowd out its older visible match.
// The Go predicates below are the single source for that classification,
// and the SQL condition built from the same prefix lists mirrors them for
// the PostgreSQL search path.
var (
	internalInboxReviewPrefixes = []string{
		"I’m checking the latest work update",
		"I'm checking the latest work update",
		"Review the result for [",
		"This update is no longer current",
		"An older update was superseded and skipped",
		"Ada pembaruan lama yang sudah kelewat",
		"Pembaruan ini sudah tidak relevan dengan kondisi terbaru",
	}
	systemInternalInboxAuthorIDs = []string{
		"cuan_work_review",
		"cuan_post_done",
		"cuan_secret_resume",
		"cuan_auto_continue",
		"cuan_auto_delegation",
	}
	systemInternalInboxPrefixes = []string{
		"MCP form response accepted.",
	}
	agentInternalInboxPrefixes = []string{
		"Hasil perubahan sudah diperiksa secara independen. Cuan sedang menerapkannya melalui jalur rilis proyek.",
		"Udah lolos cek, lagi proses rilis ya.",
		PublicationGapUncontained,
		"Keputusan review belum tersimpan. Status dan hasil pekerjaan belum diubah.",
		"Files from this work session",
	}
	transientSystemNoticePrefixes = []string{
		"Sistem baru saja diperbarui.",
		"Penyimpanan server sempat penuh.",
		"Kapasitas AI sedang disesuaikan.",
		"Pekerjaan sebelumnya sempat terhenti.",
	}
)

const (
	approvalBlockMarker      = "```cuan-approval"
	filesFromThisWorkSession = "\n{\"text\":\"Files from this work session\""
)

// IsInternalInboxReviewInput reports whether a message is a coordinator
// review job, internal handoff anchor, or machine receipt rather than a
// conversational inbox message.
func IsInternalInboxReviewInput(m ProjectMessage) bool {
	content := strings.TrimSpace(m.Content)
	if m.AuthorType == "system" {
		for _, id := range systemInternalInboxAuthorIDs {
			if m.AuthorID == id {
				return true
			}
		}
		if m.AuthorID == "cuan_mcp" {
			for _, prefix := range systemInternalInboxPrefixes {
				if strings.HasPrefix(content, prefix) {
					return true
				}
			}
		}
	}
	for _, prefix := range internalInboxReviewPrefixes {
		if strings.HasPrefix(content, prefix) {
			return true
		}
	}
	if m.AuthorType == "agent" && !strings.Contains(content, approvalBlockMarker) {
		for _, prefix := range agentInternalInboxPrefixes {
			if strings.HasPrefix(content, prefix) {
				return true
			}
		}
		if strings.Contains(content, filesFromThisWorkSession) {
			return true
		}
	}
	return false
}

// IsTransientSystemUpdateNotice reports whether a message is a transient
// system update notice that belongs in UI toasts, not the conversation.
func IsTransientSystemUpdateNotice(m ProjectMessage) bool {
	if m.AuthorType != "system" {
		return false
	}
	content := strings.TrimSpace(m.Content)
	for _, prefix := range transientSystemNoticePrefixes {
		if strings.HasPrefix(content, prefix) {
			return true
		}
	}
	return false
}

// IsHiddenFromInboxSearch reports whether content search must never surface
// the message: internal review inputs and transient system notices alike.
func IsHiddenFromInboxSearch(m ProjectMessage) bool {
	return IsInternalInboxReviewInput(m) || IsTransientSystemUpdateNotice(m)
}

// visibleInboxSearchCondition builds the SQL condition mirroring
// IsHiddenFromInboxSearch from the same prefix lists, so the PostgreSQL
// search excludes hidden messages before ROW_NUMBER ranking instead of
// after it. Placeholders start at $firstParam; the returned args are in
// placeholder order.
func visibleInboxSearchCondition(firstParam int) (string, []interface{}) {
	var args []interface{}
	param := func(value string) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", firstParam+len(args)-1)
	}
	trimmed := "regexp_replace(content, '^\\s+', '')"
	prefixAny := func(prefixes []string) string {
		parts := make([]string, 0, len(prefixes))
		for _, prefix := range prefixes {
			parts = append(parts, fmt.Sprintf("strpos(%s, %s) = 1", trimmed, param(prefix)))
		}
		return "(" + strings.Join(parts, " OR ") + ")"
	}
	agentHidden := fmt.Sprintf(
		"(author_type = 'agent' AND strpos(content, %s) = 0 AND (%s OR strpos(content, %s) > 0))",
		param(approvalBlockMarker), prefixAny(agentInternalInboxPrefixes), param(filesFromThisWorkSession),
	)
	authorParts := make([]string, 0, len(systemInternalInboxAuthorIDs))
	for _, id := range systemInternalInboxAuthorIDs {
		authorParts = append(authorParts, param(id))
	}
	conditions := []string{
		fmt.Sprintf("NOT (author_type = 'system' AND author_id IN (%s))", strings.Join(authorParts, ", ")),
		fmt.Sprintf("NOT (author_type = 'system' AND author_id = %s AND %s)", param("cuan_mcp"), prefixAny(systemInternalInboxPrefixes)),
		"NOT " + prefixAny(internalInboxReviewPrefixes),
		"NOT " + agentHidden,
		fmt.Sprintf("NOT (author_type = 'system' AND %s)", prefixAny(transientSystemNoticePrefixes)),
	}
	return strings.Join(conditions, " AND "), args
}
