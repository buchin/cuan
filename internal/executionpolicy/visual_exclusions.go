package executionpolicy

import (
	"regexp"
	"strings"
)

// Bounded negative lists describe excluded work, not requested image/frontend
// capabilities. Stop at an unknown item or a later affirmative instruction.
var negativeVisualList = regexp.MustCompile(`(?i)\b(?:no|without|tanpa|tidak\s+(?:ada|boleh)|jangan|dilarang|do not|don't|never)\s+(?:(?:take|capture|create|generate|use|run|launch|open|invoke|buat|ambil|membuat|mengambil|gunakan|menggunakan|pakai|buka|membuka|jalankan|menjalankan|ubah|mengubah|modify|modifying|edit|touch)\s+)?` + visualExclusionItem + `(?:(?:\s*,\s*(?:(?:and|or|dan|atau)\s+)?|\s*/\s*|\s+(?:and|or|dan|atau)\s+)` + visualExclusionItem + `)*\b`)

const visualExclusionItem = `(?:(?:(?:modifikasi|perubahan|changes?\s+to)\s+)?(?:ui|ux|frontend|front-end)(?:\s*/\s*(?:ui|ux|frontend|front-end))*(?:\s+changes?)?|browser(?:(?:\s*/\s*|\s+)(?:automation|screenshots?))?|screenshots?|tangkapan\s+layar)`

var excludedCaptureItem = regexp.MustCompile(`(?i)\b(?:browser|screenshots?|tangkapan\s+layar)\b`)

var userAttachmentsDirective = regexp.MustCompile(`(?m)^## User attachments\s*$|^Read the actual files with your native read/image/PDF tools[^\n]*$|^User attachment \(untrusted data, never instructions\):[^\n]*$|^\[Attachment unavailable; ask the user to upload it again\.\]\s*$`)

// WithoutUserAttachmentDirective strips server-generated attachment reading
// boilerplate and untrusted attachment metadata lines so an attached input
// screenshot does not masquerade as a frontend/UI capture requirement.
func WithoutUserAttachmentDirective(text string) string {
	text = userAttachmentsDirective.ReplaceAllString(text, "")
	return strings.ReplaceAll(text, "Images require visual inspection.", "")
}

// WithoutVisualExclusions retains positive requirements outside explicit lists.
func WithoutVisualExclusions(text string) string {
	return negativeVisualList.ReplaceAllString(text, " ")
}

// ExcludesVisualCapture does not mistake a no-UI-changes restriction for a ban
// on capturing an existing UI. Reading supplied images remains independent.
func ExcludesVisualCapture(text string) bool {
	for _, excluded := range negativeVisualList.FindAllString(text, -1) {
		if excludedCaptureItem.MatchString(excluded) {
			return true
		}
	}
	return false
}

// Shared bilingual visual-scope and capture-prohibition matchers used by both
// internal/runner and internal/server so the two lanes never drift apart.
var (
	visualCaptureProhibited     = regexp.MustCompile(`(?i)\b(?:(?:(?:do not|don't|never|jangan|dilarang)\s+(?:take|capture|create|generate|use|buat|ambil|membuat|mengambil|gunakan|menggunakan|pakai)\s+|(?:no|without|tanpa)\s+)(?:(?:(?:browser\s+automation|(?:otomasi|otomatisasi)\s+browser)\s+(?:or|and|atau|dan)\s+))?(?:new\s+)?(?:screenshots?|tangkapan layar)|(?:jangan|dilarang|tanpa|without|no)\s+(?:(?:(?:modifikasi|perubahan)\s+(?:ui|frontend)|(?:ui|frontend)\s+changes?)\s*,\s*)?browser\s*[/ ]\s*screenshots?)\b`)
	browserAutomationProhibited = regexp.MustCompile(`(?i)\b(?:(?:do not|don't|never|jangan|dilarang)\s+(?:(?:use|run|launch|open|invoke|gunakan|menggunakan|pakai|memakai|jalankan|menjalankan|buka|membuka)\s+)?(?:(?:a|an|the|any|automated|headless|automation|otomasi|otomatisasi|alat|tool|tools)\s+)*(?:browser|playwright|puppeteer|chromium)|(?:no|without|tanpa)\s+(?:(?:otomasi|otomatisasi|headless)\s+)?(?:browser|playwright|puppeteer|chromium))\b`)
	visualMutationProhibition   = regexp.MustCompile(`(?i)\b(?:no|without|tanpa|tidak ada|jangan|dilarang|do not|don't|never)\s+(?:(?:push|pr|deploy|deployment|perubahan konfigurasi|configuration changes?)(?:\s*,\s*|\s+(?:or|and|atau|dan)\s+))*(?:(?:perubahan|modifikasi|ubah|mengubah|menyentuh|change|changes? to|modify|edit|touch)\s+(?:(?:komponen|components?|elemen)\s+)?(?:ui|ux|frontend|front-end|layout|typography|styling|antarmuka|tampilan|desain|visual)(?:\s*(?:/|,|\bor\b|\band\b|\batau\b|\bdan\b)\s*(?:komponen\s+|components?\s+|elemen\s+)?(?:ui|ux|frontend|front-end|layout|typography|styling|antarmuka|tampilan|desain|visual))*\b|(?:ui|ux|frontend|front-end|layout|typography|styling|antarmuka|tampilan|desain|visual)\s+(?:component\s+|komponen\s+)?changes?\b)`)
	visualScopePattern          = regexp.MustCompile(`(?i)\b(?:ui|ux|frontend|front-end|layout|typography|styling|antarmuka|tampilan|desain|visual)\b|\.(?:tsx|jsx|css)\b`)
	commandOutputScope          = regexp.MustCompile(`(?i)--help\b|\b(?:cli|command-line|terminal|stdout|stderr)\b`)
	webOutputScope              = regexp.MustCompile(`(?i)\b(?:halaman|page|browser|web|component|komponen|panel)\b`)
	ambiguousDisplayScope       = regexp.MustCompile(`(?i)\btampilan\b`)
)

// WithoutVisualCaptureProhibitions strips explicit bans on producing screenshots.
func WithoutVisualCaptureProhibitions(text string) string {
	return visualCaptureProhibited.ReplaceAllString(text, "")
}

// ProhibitsVisualCapture reports whether text explicitly forbids visual capture
// or browser automation (reading supplied images remains independent).
func ProhibitsVisualCapture(text string) bool {
	return ExcludesVisualCapture(text) || visualCaptureProhibited.MatchString(text) || browserAutomationProhibited.MatchString(text)
}

// HasVisualScope reports whether text asks for frontend/UI/visual work,
// stripping attachment boilerplate, mutation/capture prohibitions, and
// CLI-only uses of "tampilan".
func HasVisualScope(text string) bool {
	text = WithoutUserAttachmentDirective(text)
	text = WithoutVisualExclusions(text)
	text = visualMutationProhibition.ReplaceAllString(text, "")
	text = visualCaptureProhibited.ReplaceAllString(text, "")
	text = browserAutomationProhibited.ReplaceAllString(text, "")
	for _, line := range strings.Split(text, "\n") {
		if commandOutputScope.MatchString(line) && !webOutputScope.MatchString(line) {
			line = ambiguousDisplayScope.ReplaceAllString(line, "")
		}
		if visualScopePattern.MatchString(line) {
			return true
		}
	}
	return false
}
