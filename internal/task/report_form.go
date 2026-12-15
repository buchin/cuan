package task

import (
	"regexp"
	"strings"
)

// ReportForm classifies the structural form of a worker/coordinator message.
// It is a contract, not a keyword list: classification rests on structural
// markers — a Markdown heading at the start of a line, a named DoD section,
// or a verification prefix — mirroring parseTaskReportMessage in
// web/src/components/ui/StatusReportCard.tsx and the grammatical approach of
// internal/server/inbox_claim_grammar.go. The Go and TS sides must accept
// exactly the same corpus; keep the heading sets in sync.
type ReportForm string

const (
	ReportFormNone            ReportForm = "none"
	ReportFormTaskReport      ReportForm = "task_report"
	ReportFormVerification    ReportForm = "verification"
	ReportFormWorkUpdate      ReportForm = "work_update"
)

// CanonicalReportHeading is the heading every fresh producer must emit so the
// body alone (without surrounding envelope text such as "Agent report: ...")
// is recognised as a task report by both this classifier and the web parser:
// they both share the same heading grammar.
const CanonicalReportHeading = "### Status Report"

// structuralHeading matches a Markdown heading (## or ###) at the start of a
// line, as in the TS parser's header rule.
var structuralHeading = regexp.MustCompile(`(?mi)^#{2,3}\s+(.+?)\s*$`)

// reportHeadingWords are the closed heading vocabulary both sides accept.
// Fresh canonical headings (Status Report, Task Report, Laporan Tugas,
// Laporan Status) come first; the remaining words are the bounded historical
// archive fallback for reports workers already published under titles such
// as Rekap, Daftar, Ringkasan, Ikhtisar, or Summary.
var reportHeadingWords = map[string]bool{
	"status report":   true,
	"task report":     true,
	"laporan tugas":   true,
	"laporan status":  true,
	"rekap":           true,
	"daftar":          true,
	"ringkasan":       true,
	"ikhtisar":        true,
	"summary":         true,
	"summary of work": true,
}

// reportHeadingSuffix strips an optional status tail after a base heading:
// a ":" / "-" / em-dash separator plus a status phrase of one to three
// words from the closed status vocabulary (the same set the TS parser
// accepts). The base heading must still match reportHeadingWords exactly,
// so free titles such as "Rekap Anggaran - Final" stay none on both sides.
var reportHeadingSuffix = regexp.MustCompile(`(?i)\s*(?:[:\-\x{2014}])\s*(?:(?:success|selesai|done|passed|berhasil|failed|gagal|blocked|error|tertahan|review|tinjau|tinjauan|running|doing|progress|berjalan|lulus|pass|sukses|terkendala|revisi|revision|perlu|belum|ditinjau|sedang|lanjut|diperlukan|segera)\s+){0,2}(?:success|selesai|done|passed|berhasil|failed|gagal|blocked|error|tertahan|review|tinjau|tinjauan|running|doing|progress|berjalan|lulus|pass|sukses|terkendala|revisi|revision|perlu|belum|ditinjau|sedang|lanjut|diperlukan|segera)\s*$`)
var reportHeadingBareSuffix = regexp.MustCompile(`(?i)\s+(?:(?:success|selesai|done|passed|berhasil|failed|gagal|blocked|error|tertahan|review|tinjau|tinjauan|running|doing|progress|berjalan|lulus|pass|sukses|terkendala|revisi|revision|perlu|belum|ditinjau|sedang|lanjut|diperlukan|segera)\s+){0,2}(?:success|selesai|done|passed|berhasil|failed|gagal|blocked|error|tertahan|review|tinjau|tinjauan|running|doing|progress|berjalan|lulus|pass|sukses|terkendala|revisi|revision|perlu|belum|ditinjau|sedang|lanjut|diperlukan|segera)\s*$`)

func stripReportHeadingSuffix(heading string) string {
	cleaned := reportHeadingSuffix.ReplaceAllString(heading, "")
	if cleaned == heading {
		cleaned = reportHeadingBareSuffix.ReplaceAllString(heading, "")
	}
	return cleaned
}

// dodSectionHeading matches the DoD evaluation headings the review producer
// emits; a message opening with one is a task report even without the
// canonical Status Report heading.
var dodSectionHeading = regexp.MustCompile(`(?i)^(?:#{2,3}\s*)?(evaluasi\s+(definition\s+of\s+done|dod|kriteria\s+selesai)|definition\s+of\s+done\s*\(dod\)\s*evaluation|dod\s+evaluation|acceptance\s+criteria\s+evaluation)(\s*\([^)]*\))?\s*:?\s*$`)

// verificationPrefix matches the opening line that introduces a verification
// report, accepting an optional trailing colon, as in the TS parser.
var verificationPrefix = regexp.MustCompile(`(?i)^(?:based on the work session's verification report|berdasarkan laporan verifikasi sesi kerja|based on the verification report|berdasarkan laporan verifikasi|verification report|laporan verifikasi)\s*:?\s*$`)

// workUpdatePrefix matches the opening line that introduces a work update;
// a trailing ": <content>" on the same line is part of the update body.
var workUpdatePrefix = regexp.MustCompile(`(?i)^(memeriksa pembaruan pekerjaan terbaru|pembaruan pekerjaan|work update)\s*[\.:]?\s*`)

// agentReportEnvelope matches the single opening line the agent_report
// producer puts before the canonical heading ("Agent report: <state>",
// see reportAgent). The producer may insert the worker's progress text
// (bounded by runes, not lines) between the envelope and the canonical
// heading, so a recognised report heading after any amount of non-heading
// progress lines still classifies as a task report — both here and in
// parseTaskReportMessage, which shares this envelope grammar. Any other
// opening line does not skip: a greeting or a non-report heading before a
// report heading stays none, exactly as the TS parser sees it.
var agentReportEnvelope = regexp.MustCompile(`(?i)^agent\s+report\s*:\s*(progress|review|blocked|done)\s*$`)

// ReportFormOf classifies text by its leading structural form. Only the
// opening lines are inspected: a keyword in mid-sentence, a page or section
// named "report", a bare list ("daftar tim:"), or an ordinary chat message
// without a heading is none. User intent ("buatkan laporan penjualan") stays
// a semantic coordinator/reviewer decision, never this classifier's job.
func ReportFormOf(text string) ReportForm {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ReportFormNone
	}
	lines := strings.Split(trimmed, "\n")

	// Verification and work-update prefixes are single opening lines.
	if verificationPrefix.MatchString(strings.TrimSpace(lines[0])) {
		return ReportFormVerification
	}
	if workUpdatePrefix.MatchString(strings.TrimSpace(lines[0])) {
		return ReportFormWorkUpdate
	}

	// Scan the opening lines for a structural heading. The agent_report
	// producer envelope ("Agent report: <state>") may precede the canonical
	// heading in the body, so that one recognised opening line is skipped;
	// any other non-heading first line ends classification as none — the
	// same leading-form rule the TS parser applies. A non-report heading
	// additionally ends it as none wherever it appears first. After the
	// envelope there is no line bound on the worker's progress text before
	// the heading — the producer bounds progress by runes, not lines, and
	// the TS parser's envelope branch is likewise unbounded — so both
	// sides accept the same long-progress form.
	enveloped := agentReportEnvelope.MatchString(strings.TrimSpace(lines[0]))
	for i, line := range lines {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" {
			continue
		}
		if i == firstContentLine(lines) && !enveloped {
			// Not the producer envelope: this line must itself be the
			// structural heading (or the DoD heading) below, otherwise the
			// message leads with plain prose and stays none.
			if dodSectionHeading.MatchString(trimmedLine) {
				return ReportFormTaskReport
			}
			if structuralHeading.FindStringSubmatch(trimmedLine) == nil {
				return ReportFormNone
			}
		}
		if dodSectionHeading.MatchString(trimmedLine) {
			return ReportFormTaskReport
		}
		if m := structuralHeading.FindStringSubmatch(trimmedLine); m != nil {
			heading := strings.ToLower(strings.TrimSpace(m[1]))
			heading = strings.ToLower(strings.TrimSpace(stripReportHeadingSuffix(heading)))
			if reportHeadingWords[heading] {
				return ReportFormTaskReport
			}
			return ReportFormNone
		}
	}
	return ReportFormNone
}

// firstContentLine returns the index of the first non-blank line, or -1.
func firstContentLine(lines []string) int {
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			return i
		}
	}
	return -1
}
