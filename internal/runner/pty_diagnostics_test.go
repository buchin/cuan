package runner

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// frozenClock keeps a replayed transcript inside one redraw group. These
// content tests assert which sentence survives deduplication, not how fast the
// host processes 333 KB: a slow machine used to outlive the live-stream hold
// and emit the same sentence twice.
func frozenClock(c *ptyDiagnosticCollector) *ptyDiagnosticCollector {
	fixed := time.Unix(0, 0)
	c.now = func() time.Time { return fixed }
	return c
}

func TestPTYDiagnosticsReassemblesArbitraryFrames(t *testing.T) {
	input := "\x1b[31mfatal: workspace unavailable\x1b[0m\r\nEvidence: café verified\n"
	for width := 1; width <= len(input); width++ {
		var c ptyDiagnosticCollector
		var lines []string
		for at := 0; at < len(input); at += width {
			end := at + width
			if end > len(input) {
				end = len(input)
			}
			out, _ := c.Feed([]byte(input[at:end]))
			lines = append(lines, out...)
		}
		lines = append(lines, c.Flush()...)
		// Persisted lines are cleaned text. Keeping the colour codes here made the
		// collector's own cleaning dead code: real captures leaked 11 and 35 lines
		// still carrying OSC titles and CSI frames into the task log.
		if len(lines) != 2 || lines[0] != "fatal: workspace unavailable" || lines[1] != "Evidence: café verified" {
			t.Fatalf("width %d fragmented diagnostic: %q", width, lines)
		}
		for _, line := range lines {
			if strings.ContainsRune(line, 0x1b) {
				t.Fatalf("width %d persisted escape bytes: %q", width, line)
			}
		}
	}
}
func TestPTYDiagnosticsBoundsSpinnerNoiseWithoutDroppingErrors(t *testing.T) {
	var c ptyDiagnosticCollector
	var lines []string
	for i := 0; i < 10000; i++ {
		out, _ := c.Feed([]byte("\r⣯  \x1b[90mRunning command...\x1b[0m"))
		lines = append(lines, out...)
	}
	out, _ := c.Feed([]byte("\rERROR: build failed\nERROR: build failed\n"))
	lines = append(lines, out...)
	lines = append(lines, c.Flush()...)
	if len(lines) != 3 || lines[1] != "ERROR: build failed" || lines[2] != "ERROR: build failed" {
		t.Fatalf("spinner evicted factual evidence: %q", lines)
	}
}

// The harness renders the submitted prompt and its own startup notices
// into the transcript before the model answers. Neither is work output:
// crediting them made every hung CommandCode route look productive, so
// stall benching never fired and the same dead route relaunched forever
// (production 2026-12-12).
func TestPTYDiagnosticsPromptEchoAndChromeAreNotProgress(t *testing.T) {
	prompt := "Selesaikan tugas Menu Media dan tangkap screenshot verifikasi UI di desktop dan mobile sebelum selesai."
	c := &ptyDiagnosticCollector{promptEcho: normalizeEchoText(prompt)}
	c.Feed([]byte("Selesaikan tugas Menu Media dan tangkap\r\n"))
	if c.Progressed() {
		t.Fatal("prompt echo fragment credited as work output")
	}
	c.Feed([]byte("screenshot verifikasi UI di desktop dan mobile\r\n"))
	if c.Progressed() {
		t.Fatal("prompt echo credited as work output")
	}
	c.Feed([]byte("◼ [update-notice] update available: v1.96.1 (installing in the background)\n"))
	c.Feed([]byte("Claude Opus 4.7 available in Provider and above plans or extra on demand usage\n"))
	c.Feed([]byte("⚠ taste learning failed: POST /alpha/generate → 403 error: MODEL_NOT_IN_PLAN\n"))
	if c.Progressed() {
		t.Fatal("startup chrome credited as work output")
	}
	c.Feed([]byte("Membuat komponen MediaMenu di web/src/components\n"))
	if !c.Progressed() {
		t.Fatal("real work output not credited")
	}
}

func TestPTYDiagnosticsKeepsFreeModelAnnouncementWithoutRepeatedRedraws(t *testing.T) {
	var c ptyDiagnosticCollector
	frame := "\x1b[3A\rBackground tasks now running on the free model to save costs. Disable in /config\r\n" +
		"esc to dismiss\r\n◼ Flint 1.1 is free and uses shared capacity, so limits may apply during busy\r\n" +
		"periods. 1000 requests a day per account\r\n"
	var lines []string
	for i := 0; i < 50; i++ {
		for start := 0; start < len(frame); start += 13 {
			out, quota := c.Feed([]byte(frame[start:min(start+13, len(frame))]))
			if c.Progressed() || quota != "" {
				t.Fatal("an informational banner counted as work or a quota refusal")
			}
			lines = append(lines, out...)
		}
	}
	if len(lines) != 3 {
		t.Fatalf("expected three persisted notice lines, got %q", lines)
	}
	out, quota := c.Feed([]byte("Insufficient credits for Command Code.\n"))
	if len(out) != 1 || quota == "" {
		t.Fatalf("lost a real provider refusal: lines=%q quota=%q", out, quota)
	}
}

func TestPTYDiagnosticsFiltersAGYFooterChrome(t *testing.T) {
	var c ptyDiagnosticCollector
	var lines []string
	chrome := []string{
		"Accept-edits mode: file edits auto-approved (shift+tab to cycle)\r\n",
		"└ Tip: Use /settings to configure your environment.\r\n",
		"esc to cancel       accept-edits · Gemini 4 Hydrogen · high · 1 task(s) · /tasks\r\n",
		"esc to cancelaccept-edits · Gemini 4 Hydrogen · high\r\n",
		"Start your message with ! to run a shell command.\r\n",
		"└ Tip: Press Shift+Tab to cycle modes.\r\n",
	}
	for _, frame := range chrome {
		out, _ := c.Feed([]byte(frame))
		lines = append(lines, out...)
	}
	if c.Progressed() {
		t.Fatal("AGY footer chrome credited as work progress")
	}
	out, _ := c.Feed([]byte("Tip: keep real agent note without tree prefix\n"))
	lines = append(lines, out...)
	lines = append(lines, c.Flush()...)
	if !c.Progressed() {
		t.Fatal("real work note should still credit progress")
	}
	if len(lines) != 1 || lines[0] != "Tip: keep real agent note without tree prefix" {
		t.Fatalf("unexpected diagnostic lines: %q", lines)
	}
}

func TestPTYDiagnosticsDetectsQuotaSplitAcrossFrames(t *testing.T) {
	for _, signal := range []string{
		"Individual quota reached",
		"Resource has been exhausted",
		"Quota exceeded",
		"rate_limit_exceeded",
		"RESOURCE_EXHAUSTED",
		"No capacity available",
		"capacity available for model",
		"high traffic right now",
		"UNAVAILABLE (code 503)",
		"reached your 5-hour usage limit",
		"reached your weekly usage limit",
	} {
		for split := 1; split < len(signal); split++ {
			var c ptyDiagnosticCollector
			if _, hit := c.Feed([]byte(signal[:split])); hit != "" {
				t.Fatalf("detected incomplete quota signal %q at split %d", signal, split)
			}
			if _, hit := c.Feed([]byte(signal[split:])); !strings.Contains(hit, signal) {
				t.Fatalf("missed quota split %d for %q", split, signal)
			}
		}
	}
}

func TestPTYDiagnosticsQuotaOverlapAfterSpinnerHistory(t *testing.T) {
	var c ptyDiagnosticCollector
	for i := 0; i < 1000; i++ {
		c.Feed([]byte("\r⣯  \x1b[90mRunning command...\x1b[0m"))
	}
	if len(c.quotaWindow) > maxPTYQuotaOverlap {
		t.Fatal("quota scan retained diagnostic-sized history")
	}
	for _, chunk := range []string{"\r\x1b[31", "mResource has ", "been exhausted\x1b[0m"} {
		_, hit := c.Feed([]byte(chunk))
		if strings.Contains(chunk, "exhausted") && !strings.Contains(hit, "Resource has been exhausted") {
			t.Fatal("split ANSI quota signal was lost after spinner history")
		}
	}
}
func TestPTYDiagnosticsBoundsUnterminatedOutputAndFlushesTail(t *testing.T) {
	var c ptyDiagnosticCollector
	input := strings.Repeat("x", 5*maxPTYDiagnosticFragment) + "final error without newline"
	out, _ := c.Feed([]byte(input))
	if len(c.pending) > maxPTYDiagnosticFragment {
		t.Fatal("unbounded partial log")
	}
	out = append(out, c.Flush()...)
	if strings.Join(out, "") != input {
		t.Fatal("unterminated output lost")
	}
	if len(c.Flush()) != 0 {
		t.Fatal("flush duplicated output")
	}
}

func TestPTYDiagnosticsKeepsUTF8ValidAtBoundedFragmentBoundary(t *testing.T) {
	var c ptyDiagnosticCollector
	input := strings.Repeat("界", 3*maxPTYDiagnosticFragment) + "end"
	lines, _ := c.Feed([]byte(input))
	lines = append(lines, c.Flush()...)
	for _, line := range lines {
		if !utf8.ValidString(line) {
			t.Fatal("valid UTF-8 split into invalid database log records")
		}
	}
	if strings.Join(lines, "") != input {
		t.Fatal("UTF-8 bytes changed")
	}
}

func TestPTYDiagnosticsCollapsesPartialStatusRedrawsButKeepsSpecificWork(t *testing.T) {
	var c ptyDiagnosticCollector
	var lines []string
	for _, status := range []string{"Running command", "Reading file", "Managing tasks"} {
		for cycle := 0; cycle < 1000; cycle++ {
			for length := 1; length <= len(status); length++ {
				out, _ := c.Feed([]byte("\r⣯  " + status[:length] + "\b\b\r"))
				lines = append(lines, out...)
			}
		}
	}
	for _, factual := range []string{"⣯ Reading failed: permission denied", "⣯ Running command npm test", "Reading", "Reading", "ERROR: failed", "ERROR: failed"} {
		out, _ := c.Feed([]byte(factual + "\n"))
		lines = append(lines, out...)
	}
	if len(lines) != 9 {
		t.Fatalf("partial redraws evicted evidence or factual lines collapsed: %d", len(lines))
	}
	if !strings.Contains(lines[3], "permission denied") || lines[7] != "ERROR: failed" || lines[8] != "ERROR: failed" {
		t.Fatalf("specific evidence lost: %q", lines)
	}
}

func TestPTYDiagnosticsShortRedrawsAcrossTransportFramesPreserveEvidence(t *testing.T) {
	input := "\r⣾ \x1b[94mRunning command\x1b[m\r"
	for i := 0; i < 20; i++ {
		for _, status := range []string{"R", "Ru", "Run", "Runn", "Running command"} {
			input += "\x1b[3A⣷ \x1b[94m" + status + "\x1b[m\r"
		}
	}
	input += "⣯ Running command npm test\nERROR: test failed\nERROR: test failed\n"
	for _, width := range []int{1, 7, 64, len(input)} {
		c := frozenClock(&ptyDiagnosticCollector{})
		var lines []string
		for at := 0; at < len(input); at += width {
			end := min(at+width, len(input))
			out, _ := c.Feed([]byte(input[at:end]))
			lines = append(lines, out...)
		}
		lines = append(lines, c.Flush()...)
		if len(lines) != 4 || !strings.Contains(lines[1], "npm test") || lines[2] != "ERROR: test failed" || lines[3] != lines[2] {
			t.Fatalf("width %d: cosmetic redraws or lost factual evidence: %q", width, lines)
		}
	}
}

func TestPTYDiagnosticsRetainsCompleteAnimatedProgressAndRealOutput(t *testing.T) {
	full := "Analyzing workspace setup reveals repeated dependency installation"
	input := ""
	// 6 cycles (~19 KB) already exceeds maxPTYDiagnosticFragment (16 KiB) while
	// keeping 1-byte chunk replay fast instead of repeating 500k regex scans.
	for cycle := 0; cycle < 6; cycle++ {
		for length := 1; length <= len(full); length++ {
			input += "\x1b[3A⣷ \x1b[94m" + full[:length] + "\x1b[m\r"
		}
	}
	input += "Ran npm test\nERROR: rejected\nERROR: rejected\n"
	for _, width := range []int{1, 73, len(input)} {
		c := frozenClock(&ptyDiagnosticCollector{})
		var output []string
		for at := 0; at < len(input); at += width {
			lines, _ := c.Feed([]byte(input[at:min(at+width, len(input))]))
			output = append(output, lines...)
		}
		output = append(output, c.Flush()...)
		text := strings.Join(output, "\n")
		if strings.Count(text, full) != 1 || strings.Count(text, "Ran npm test") != 1 || strings.Count(text, "ERROR: rejected") != 2 || strings.Count(text, "\n") != 3 {
			t.Fatalf("width %d lost diagnostics or retained animation: %q", width, text)
		}
	}
}

func TestPTYDiagnosticsFlushesDistinctAnimatedStatementsAndQuota(t *testing.T) {
	var c ptyDiagnosticCollector
	first := "\x1b[3A⣷ Checking source commit\r"
	second := "\x1b[3A⣷ Testing dependency reuse\r"
	lines, _ := c.Feed([]byte(first + second))
	lines = append(lines, c.Flush()...)
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "Checking source commit") || !strings.Contains(text, "Testing dependency reuse") {
		t.Fatal("distinct progress statements lost", text)
	}
	if _, quota := c.Feed([]byte("\x1b[3A⣷ Resource has been exhausted\r")); !strings.Contains(quota, "Resource has been exhausted") {
		t.Fatal("buffering delayed quota detection")
	}
	if !strings.Contains(strings.Join(c.Flush(), "\n"), "Resource has been exhausted") {
		t.Fatal("quota diagnostic lost on final flush")
	}
}

func TestPTYDiagnosticsPreservesQuotaResetAcrossPeriod(t *testing.T) {
	var c ptyDiagnosticCollector
	_, quota := c.Feed([]byte("◼ You've reached your weekly usage limit. Resets in 1d 11h (Tue 11:18 AM).\n"))
	if !strings.Contains(quota, "Resets in 1d 11h") {
		t.Fatalf("expected reset window to survive period in quota message, got %q", quota)
	}
}

func TestPTYDiagnosticsIgnoresQuotaPhraseInPromptEchoButCatchesRealModal(t *testing.T) {
	prompt := "Tambahkan unit test isInboxQuotaDiagnostic termasuk pesan Antigravity 'quota limit reached' dan literal rate_limit_exceeded tanpa ubah web/."
	c := &ptyDiagnosticCollector{promptEcho: normalizeEchoText(prompt)}

	// Echoing the prompt must not falsely classify the route as quota-limited.
	echoed := "Tambahkan unit test isInboxQuotaDiagnostic termasuk pesan Antigravity 'quota limit reached'\n"
	if _, quota := c.Feed([]byte(echoed)); quota != "" {
		t.Fatalf("expected prompt echo mentioning quota phrase to be ignored, got %q", quota)
	}
	literalEcho := "dan literal rate_limit_exceeded tanpa ubah web/.\n"
	if _, quota := c.Feed([]byte(literalEcho)); quota != "" {
		t.Fatalf("expected prompt echo mentioning literal signal to be ignored, got %q", quota)
	}

	// Real provider refusal modal mentioning the same phrase must still be caught.
	if _, quota := c.Feed([]byte("Quota limit reached  (Google AI Pro · Trial)\n")); !strings.Contains(quota, "Quota limit reached") {
		t.Fatalf("expected real Antigravity quota modal to be caught, got %q", quota)
	}
	var c2 ptyDiagnosticCollector
	c2.promptEcho = normalizeEchoText(prompt)
	if _, quota := c2.Feed([]byte("Quota limit reached\n")); !strings.Contains(quota, "Quota limit reached") {
		t.Fatalf("expected standalone real quota modal line to be caught, got %q", quota)
	}
	var c3 ptyDiagnosticCollector
	c3.promptEcho = normalizeEchoText(prompt)
	if _, quota := c3.Feed([]byte("termasuk pesan Antigravity 'quota limit reached' dan\nrate_limit_exceeded: try again later\n")); !strings.Contains(quota, "rate_limit_exceeded") {
		t.Fatalf("expected real quota signal after echoed prompt in same chunk to be caught, got %q", quota)
	}
}

func TestPTYDiagnosticsFiltersTUIChromeAndDoesNotFakeProgress(t *testing.T) {
	now := time.Unix(100, 0)
	c := &ptyDiagnosticCollector{now: func() time.Time { return now }}
	var lines []string
	// Simulate 50 rapid TUI screen repaints (~20ms each) during an idle spinner.
	for i := 0; i < 50; i++ {
		now = now.Add(20 * time.Millisecond)
		frame := strings.Join([]string{
			"────────────────────────────────────────────────────────────────────────────────",
			"❯ Ask your question...",
			"────────────────────────────────────────────────────────────────────────────────",
			"» permission bypass on [shift+tab]",
			"? for shortcuts · taste on",
			"└  Processing…",
			"⌘ Aligning…  esc to interrupt • 8m 43s • ↓ 38.1k",
			"◇ Hocuspocusing…  87.5k",
			"Philosophizing…  83.2k",
			"✻Thinking… (28 lines) [ctrl+o to expan]",
		}, "\n") + "\n"
		out, _ := c.Feed([]byte(frame))
		if c.Progressed() {
			t.Fatalf("TUI chrome/spinner redraw falsely signaled real work progress on iteration %d", i)
		}
		lines = append(lines, out...)
	}
	// 50 rapid repaints (~1s) must collapse to at most 4 status lines (Aligning + Hocuspocusing + Philosophizing + Thinking), zero chrome.
	if len(lines) != 4 {
		t.Fatalf("expected 4 collapsed spinner lines without TUI chrome, got %d: %q", len(lines), lines)
	}
	// Real work output must still emit and set Progressed() = true.
	out, _ := c.Feed([]byte("All four criteria verified independently.\n"))
	if !c.Progressed() {
		t.Fatal("real work output did not signal progress")
	}
	lines = append(lines, out...)
	lines = append(lines, c.Flush()...)
	if len(lines) != 5 || lines[4] != "All four criteria verified independently." {
		t.Fatalf("unexpected diagnostic lines: %q", lines)
	}
}
