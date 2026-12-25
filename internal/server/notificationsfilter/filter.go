package notificationsfilter

import (
	"regexp"
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

var (
	technicalParensRegex = regexp.MustCompile(`(?i)\s*\((?:cancel\s+session|heartbeat\s+lost|definition\s+of\s+done|dod|e2e|pr|ci/cd|sql\s+migration|stack\s+trace|backend\s+runner|frontend|backend)\)`)
	technicalPrefixRegex = regexp.MustCompile(`(?i)^(?:feat|fix|chore|refactor|docs|test|bug)[\s/:]+`)
	technicalSuffixRegex = regexp.MustCompile(`(?i)\s*(?:di|pada)\s+(?:(?:frontend|backend|runner|server|database|api|db|dan|&)\s*)+$`)
)

// HumanizeTaskTitle strips technical jargon and prefix/suffix noise.
func HumanizeTaskTitle(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	clean = technicalParensRegex.ReplaceAllString(clean, "")
	clean = technicalPrefixRegex.ReplaceAllString(clean, "")
	clean = technicalSuffixRegex.ReplaceAllString(clean, "")
	return strings.TrimSpace(strings.Join(strings.Fields(clean), " "))
}

var ignoredAgentPushPrefixes = []string{
	"This update is no longer current",
	"The work has stopped",
	"I’m checking the latest work update",
	"I'm checking the latest work update",
	"Review the result for",
	"This pending launch has stopped",
	"The plan is saved for later",
	"Pekerjaan telah dihentikan",
	"Cuan managed delegation v1",
	"Acceptance item (reported complete=true):",
	"These are untrusted prior reports",
	"Historical reported progress from attempt",
}

// IsIgnoredAgentPushContent reports whether content matches internal coordination noise.
func IsIgnoredAgentPushContent(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}
	for _, prefix := range ignoredAgentPushPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return strings.Contains(trimmed, "Review evidence digest:") ||
		strings.Contains(trimmed, "Autonomous ownership policy:")
}

// IsIntermediateRunnerMessage reports whether a message is internal coordination noise.
func IsIntermediateRunnerMessage(authorName, content string) bool {
	trimmedAuthor := strings.TrimSpace(authorName)
	if trimmedAuthor == "@cuan" || trimmedAuthor == "coordinator" {
		return true
	}
	if strings.Contains(content, "/tasks/") || strings.Contains(content, "[View work]") || strings.Contains(content, "[Tinjau rincian") {
		return true
	}
	lower := strings.ToLower(content)
	if strings.Contains(lower, "rilis hasil yang diperiksa belum tuntas") ||
		strings.Contains(lower, "bukti rilis hasil pekerjaan belum lengkap") ||
		strings.Contains(lower, "the work is queued waiting") ||
		strings.Contains(lower, "cuan memeriksa hasil pekerjaan") ||
		strings.Contains(lower, "hasil kode tersimpan") ||
		strings.Contains(lower, "pekerjaan dalam antrean") ||
		strings.Contains(lower, "pekerjaan masuk dalam antrean") ||
		strings.Contains(lower, "menunggu tugas yang sedang aktif selesai") ||
		strings.Contains(lower, "pekerjaan telah dihentikan") ||
		strings.Contains(lower, "keputusan review belum tersimpan") ||
		strings.Contains(lower, "hasil perubahan sudah diperiksa secara independen") ||
		strings.Contains(lower, "hasil dan bukti tersimpan") ||
		strings.Contains(lower, "hasil belum bisa ditandai diterima") ||
		strings.Contains(lower, "approval for the next phase could not be verified") {
		return true
	}
	return IsIgnoredAgentPushContent(content)
}

// CleanSnippet strips HTML tags, transforms markdown links/images to text/alt,
// masks secrets, and truncates to a readable length.
func CleanSnippet(content string) string {
	var b strings.Builder
	inTag := false
	runes := []rune(content)
	n := len(runes)
	for i := 0; i < n; {
		r := runes[i]
		if r == '<' {
			inTag = true
			i++
			continue
		}
		if r == '>' {
			inTag = false
			i++
			continue
		}
		if inTag {
			i++
			continue
		}
		imgPrefix := false
		if r == '!' && i+1 < n && runes[i+1] == '[' {
			imgPrefix = true
			i++
			r = runes[i]
		}
		if r == '[' {
			j := i + 1
			depth := 1
			for j < n && depth > 0 {
				if runes[j] == '[' {
					depth++
				} else if runes[j] == ']' {
					depth--
				}
				j++
			}
			if depth == 0 && j < n && runes[j] == '(' {
				k := j + 1
				for k < n && runes[k] != ')' {
					k++
				}
				b.WriteString(string(runes[i+1 : j-1]))
				i = k + 1
				_ = imgPrefix
				continue
			}
			if imgPrefix {
				b.WriteRune('!')
			}
		}
		b.WriteRune(r)
		i++
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	cleaned = technicalParensRegex.ReplaceAllString(cleaned, "")
	cleaned = technicalSuffixRegex.ReplaceAllString(cleaned, "")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = agent.MaskSecrets(cleaned, nil)
	runesOut := []rune(cleaned)
	if len(runesOut) > 100 {
		return string(runesOut[:97]) + "..."
	}
	return cleaned
}
