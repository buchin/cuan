package runner

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
)

const maxPTYDiagnosticFragment = 16 * 1024

// Quota phrases are at most 27 bytes. Keep a small independent overlap for
// split phrases/ANSI frames instead of rescanning 16 KiB on every spinner redraw.
const maxPTYQuotaOverlap = 256

var ptyCursorUp = regexp.MustCompile("\x1b\\[[0-9]*A")

// Quota wording is classified by agent.IsQuotaRefusal so the PTY collector, the
// non-PTY CLI harness and the Inbox reply path cannot disagree about what a
// usage limit looks like.

// tuiMetricSpinnerPattern matches compact TUI status spinner lines where
// "esc to interrupt" is omitted at narrower widths, leaving "<verb>…  83.2k".
var tuiMetricSpinnerPattern = regexp.MustCompile(`^([a-z][a-z-]{2,32})(?:\.\.\.|…)\s+(?:\d+m\s*)?(?:\d+s|\d+(?:\.\d+)?[km])(?:\s|$)`)

// PTY transport frames are arbitrary bytes, not complete lines. This collector
// only affects persisted diagnostic logs; terminal viewers receive original bytes.
type ptyDiagnosticCollector struct {
	pending        string
	lastSpinner    string
	recentSpinners map[string]time.Time
	quotaWindow    string
	redrawText     string
	redrawRaw      string
	redrawSince    time.Time
	bannerLines    [3]string
	// flushedRedrawText is the most recent redraw-group text handed back by
	// flushRedraw. CleanTerminalStatusLine strips a leading braille glyph, so
	// a flushed sentence can carry no trace of the spinner that animated it;
	// noteProgress uses this marker to keep such flushes from posing as work.
	flushedRedrawText string
	progress          bool
	ineligible        bool
	// promptEcho is the normalized submitted prompt. Harnesses render the
	// prompt back into the transcript before the model produces anything;
	// those echoed lines are the caller's own text, not work output, and
	// crediting them defeated stall benching in production (2026-12-12:
	// every CommandCode PTY attempt "saw work" from the prompt echo, so the
	// hung route was never cooled and relaunched identically).
	promptEcho string
	// now is the hold clock. Content tests that replay a fixed transcript must
	// not depend on how long the host takes to process it: on a loaded machine a
	// long feed outlived the hold window and the same sentence was emitted twice.
	now func() time.Time
}

// normalizeEchoText folds case and whitespace so a prompt line reflowed by
// the harness's fixed-width rendering still matches the submitted prompt.
func normalizeEchoText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func (c *ptyDiagnosticCollector) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// animatedStatus reports whether a cleaned line is only a provider progress
// animation such as "Running command..." rather than new work output. An agent
// waiting on one long command redraws this continuously, so counting it as
// progress would hide a genuine stall.
func animatedStatus(clean string) bool {
	key := strings.ToLower(strings.TrimRight(clean, ". …"))
	if key == "" {
		return false
	}
	for _, status := range []string{"running command", "reading", "reading file", "thinking", "working", "managing tasks"} {
		if strings.HasPrefix(status, key) {
			return true
		}
	}
	return false
}

// Progressed reports whether the last Feed produced work output rather than
// only animation frames. Callers use it to tell a working agent from a stuck one.
func (c *ptyDiagnosticCollector) Progressed() bool { return c.progress }

// Ineligible reports whether the last Feed saw a provider account-standing
// eligibility refusal (e.g. Google refusing an Antigravity account).
func (c *ptyDiagnosticCollector) Ineligible() bool { return c.ineligible }

// containsBrailleSpinner reports whether s carries a braille-block spinner
// glyph (U+2800-U+28FF). These agent CLIs animate strictly with braille
// glyphs, so any cleaned fragment containing one is a redraw animation, never
// work output. This is the same signal keep() uses to detect spinner redraws;
// production showed an AGY attempt redrawing its session title with a braille
// spinner for over an hour, and because the title matched none of the known
// status labels every frame refreshed the idle watchdog and extended the
// execution deadline while no work happened.
func containsBrailleSpinner(s string) bool {
	for _, r := range s {
		if r >= 0x2800 && r <= 0x28ff {
			return true
		}
	}
	return false
}

// isTUIBoxRule reports whether clean is a horizontal/box divider line (e.g. "────...")
// emitted by TUI chrome redraws rather than meaningful command or agent output.
func isTUIBoxRule(clean string) bool {
	if clean == "" {
		return false
	}
	ruleCount := 0
	for _, r := range clean {
		switch r {
		case '─', '═', '━', '│', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '-', '=', '_', '~', '*', ' ':
			if r != ' ' {
				ruleCount++
			}
		default:
			return false
		}
	}
	return ruleCount >= 4
}

// isStaticTUIChrome reports whether clean is static interactive TUI prompt/footer
// chrome that repeats on every frame without conveying work progress.
func isStaticTUIChrome(clean string) bool {
	if clean == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(clean))
	if lower == "❯" || lower == "»" || lower == "└" {
		return true
	}
	trimmed := strings.TrimSpace(strings.TrimLeft(lower, "❯»>└ "))
	switch trimmed {
	case "ask your question...", "ask your question…",
		"permission bypass on [shift+tab]",
		"esc to dismiss",
		"processing…", "processing...",
		"tip: use /settings to configure your environment.",
		"start your message with ! to run a shell command.":
		return true
	}
	if strings.HasPrefix(trimmed, "? for shortcuts") ||
		strings.HasPrefix(trimmed, "accept-edits mode:") ||
		strings.HasPrefix(lower, "└ tip:") {
		return true
	}
	return strings.HasPrefix(trimmed, "esc to cancel") && strings.Contains(trimmed, " · ")
}

// isStartupChrome reports harness startup notices (update banners, plan
// upsells, taste learning) that print before the model answers. They stay
// in the persisted transcript — a taste-learning 403 is exactly the kind
// of line needed to diagnose a hung route — but they are never work
// output, so noteProgress must not credit them.
func isStartupChrome(clean string) bool {
	lower := strings.ToLower(clean)
	for _, chrome := range []string{
		"[update-notice]",
		"available in provider and above plans",
		"keep going with /extra",
		"taste learning failed",
	} {
		if strings.Contains(lower, chrome) {
			return true
		}
	}
	return false
}

// The harness also redraws the free-model notice between unrelated output.
// Keep the latest line of each part without treating the notice as work.
func freeModelBannerLine(clean string) int {
	line := strings.ToLower(strings.TrimLeft(clean, "◼ "))
	switch {
	case strings.HasPrefix(line, "background tasks now running on the free model"):
		return 0
	case strings.Contains(line, " is free and uses shared capacity"):
		return 1
	case strings.HasPrefix(line, "periods. ") && strings.HasSuffix(line, " requests a day per account"):
		return 2
	default:
		return -1
	}
}

// tuiSpinnerKey recognizes non-braille CLI TUI status animations (such as
// "⌘ Aligning… esc to interrupt • 8m 43s • ↓ 38.1k" and "✻ Thinking… (7 lines)")
// so they are deduplicated instead of flooding logs or faking progress.
func tuiSpinnerKey(clean string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(clean))
	if lower == "" {
		return "", false
	}
	if idx := strings.Index(lower, "esc to interrupt"); idx >= 0 {
		prefix := strings.TrimSpace(lower[:idx])
		prefix = strings.TrimLeft(prefix, "⌘◇☆✧✻✳✶●○•⣷⣯⣟⡿⢿⣻⣽⣾ ")
		prefix = strings.TrimRight(prefix, ". …")
		if prefix == "" {
			prefix = "spinner"
		}
		return "tui:" + prefix, true
	}
	trimmed := strings.TrimLeft(lower, "⌘◇☆✧✻✳✶●○•⣷⣯⣟⡿⢿⣻⣽⣾ ")
	if strings.HasPrefix(trimmed, "thinking…") || strings.HasPrefix(trimmed, "thinking...") {
		return "tui:thinking", true
	}
	if match := tuiMetricSpinnerPattern.FindStringSubmatch(trimmed); len(match) == 2 {
		return "tui:" + match[1], true
	}
	return "", false
}

// noteProgress records work output. keep() may return several diagnostic lines
// concatenated, so each one is classified separately.
func (c *ptyDiagnosticCollector) noteProgress(line string) {
	if c.progress {
		return
	}
	for _, part := range strings.Split(line, "\n") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if c.flushedRedrawText != "" && trimmed == c.flushedRedrawText {
			c.flushedRedrawText = ""
			continue
		}
		if containsBrailleSpinner(part) {
			continue
		}
		cleaned := task.CleanTerminalStatusLine(trimmed)
		if cleaned == "" || containsBrailleSpinner(cleaned) || isTUIBoxRule(cleaned) || isStaticTUIChrome(cleaned) || isStartupChrome(cleaned) || freeModelBannerLine(cleaned) >= 0 || animatedStatus(cleaned) {
			continue
		}
		if _, isSpinner := tuiSpinnerKey(cleaned); isSpinner {
			continue
		}
		// The harness echoing our own prompt back is not the agent working.
		if c.isPromptEchoLine(cleaned) {
			continue
		}
		c.progress = true
		return
	}
}

func (c *ptyDiagnosticCollector) isPromptEchoLine(line string) bool {
	if c.promptEcho == "" {
		return false
	}
	norm := normalizeEchoText(line)
	return len(norm) >= 16 && strings.Contains(c.promptEcho, norm)
}

func extractQuotaLine(probe string, matchStart, matchEnd int) string {
	start := matchStart
	for start > 0 && probe[start-1] != '\n' && matchStart-start < 256 {
		start--
	}
	end := matchEnd
	for end < len(probe) && probe[end] != '\n' && end-matchEnd < 256 {
		end++
	}
	return strings.TrimSpace(probe[start:end])
}

// isPromptEchoQuota reports whether a matched quota refusal phrase appeared
// inside an echoed copy of the submitted prompt rather than a real provider
// refusal. Requiring surrounding non-match prompt words (>8 chars) ensures a
// standalone provider modal line like "Quota limit reached" is still caught
// even when the prompt itself quoted that phrase.
func (c *ptyDiagnosticCollector) isPromptEchoQuota(probe string, matchStart, matchEnd int) bool {
	if c.promptEcho == "" {
		return false
	}
	lineNorm := normalizeEchoText(extractQuotaLine(probe, matchStart, matchEnd))
	phraseNorm := normalizeEchoText(probe[matchStart:matchEnd])
	return len(lineNorm) > len(phraseNorm)+8 && strings.Contains(c.promptEcho, lineNorm)
}

func (c *ptyDiagnosticCollector) detectQuota(probe string) string {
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
	} {
		offset := 0
		for offset < len(probe) {
			rel := strings.Index(probe[offset:], signal)
			if rel < 0 {
				break
			}
			ms := offset + rel
			me := ms + len(signal)
			if !c.isPromptEchoQuota(probe, ms, me) {
				return probe
			}
			offset = me
		}
	}
	// The window keeps a fragment of the previous frame, so the matched
	// substring can include leading ANSI/spinner noise. Keep the whole line
	// around the match (including "Resets in ..." after a period) so reset
	// durations are preserved for cooldown scheduling.
	offset := 0
	for offset < len(probe) {
		qs, qe, found := agent.LocateQuotaRefusal(probe[offset:])
		if !found {
			break
		}
		ms := offset + qs
		me := offset + qe
		if !c.isPromptEchoQuota(probe, ms, me) {
			return extractQuotaLine(probe, ms, me)
		}
		if me <= offset {
			break
		}
		offset = me
	}
	return ""
}

func (c *ptyDiagnosticCollector) Feed(chunk []byte) ([]string, string) {
	c.progress = false
	c.ineligible = false
	c.pending += string(chunk)
	c.quotaWindow += string(chunk)
	probe := task.CleanTerminalDiagnostic(c.quotaWindow)
	if len(c.quotaWindow) > maxPTYQuotaOverlap {
		c.quotaWindow = c.quotaWindow[len(c.quotaWindow)-maxPTYQuotaOverlap:]
	}
	if agent.IsAntigravityEligibilityRefusal(probe) &&
		!strings.Contains(c.promptEcho, "eligibility check failed") &&
		!strings.Contains(c.promptEcho, "not eligible") {
		c.ineligible = true
	}
	quota := c.detectQuota(probe)
	var out []string
	for {
		at := strings.IndexAny(c.pending, "\r\n")
		if at < 0 {
			if len(c.pending) <= maxPTYDiagnosticFragment {
				break
			}
			at = maxPTYDiagnosticFragment
			for at > 0 && !utf8.RuneStart(c.pending[at]) {
				at--
			}
			if at == 0 {
				at = maxPTYDiagnosticFragment
			}
			if line := c.keep(c.pending[:at]); line != "" {
				out = append(out, line)
				// The fragment path is only a transport split of the same
				// diagnostic stream; classify it exactly like newline-
				// terminated output or full-screen TUI repaints (which may
				// contain no newline for long stretches) never refresh the
				// progress watchdog and their attempts are killed as idle
				// while actively working.
				c.noteProgress(line)
			}
			c.pending = c.pending[at:]
			continue
		}
		if line := c.keep(c.pending[:at]); line != "" {
			out = append(out, line)
			c.noteProgress(line)
		}
		c.pending = c.pending[at+1:]
	}
	return out, quota
}
func (c *ptyDiagnosticCollector) Flush() []string {
	line := c.keep(c.pending)
	c.pending = ""
	if redraw := c.flushRedraw(); redraw != "" {
		if line != "" {
			line += "\n"
		}
		line += redraw
	}
	if line == "" {
		return nil
	}
	return []string{line}
}

func (c *ptyDiagnosticCollector) flushRedraw() string {
	// redrawText is the cleaned sentence; redrawRaw is only kept to re-feed the
	// spinner detector. Returning the raw bytes persisted escape sequences into
	// the log: a production line read
	// "\x1b]0;⌘ Command Code · …⌇" and looked like a mangled transcript.
	text := c.redrawText
	c.redrawText, c.redrawRaw = "", ""
	c.redrawSince = time.Time{}
	if text != "" {
		c.flushedRedrawText = text
	}
	return text
}

// A redraw group is held until a different sentence appears, so only its most
// complete version is persisted. Nothing bounded that wait: an AGY attempt that
// animated one sentence for its whole run emitted nothing until exit — production
// attempt att_98fa7b6c worked for 24 minutes and wrote all 14 lines at once when
// it finished. Flush the held group once it has been superseded for this long, so
// a long turn still produces readable, timely log lines.
const maxPTYRedrawHold = 20 * time.Second

func (c *ptyDiagnosticCollector) keep(raw string) string {
	clean := task.CleanTerminalStatusLine(raw)
	if clean == "" || isTUIBoxRule(clean) || isStaticTUIChrome(clean) {
		return ""
	}
	if part := freeModelBannerLine(clean); part >= 0 {
		if c.bannerLines[part] == clean {
			return ""
		}
		c.bannerLines[part] = clean
	}
	if key, isTUISpinner := tuiSpinnerKey(clean); isTUISpinner {
		previous := c.flushRedraw()
		now := c.clock()
		if c.recentSpinners == nil {
			c.recentSpinners = make(map[string]time.Time)
		}
		if lastAt, ok := c.recentSpinners[key]; ok && now.Sub(lastAt) < maxPTYRedrawHold {
			return previous
		}
		c.recentSpinners[key] = now
		if previous != "" {
			return previous + "\n" + clean
		}
		return clean
	}
	spinner := strings.IndexFunc(raw, func(r rune) bool { return r >= 0x2800 && r <= 0x28ff }) >= 0
	// AGY animates arbitrary progress sentences with cursor-up redraws, not
	// just fixed "Reading" labels. Retain the most complete version of a
	// prefix-related redraw group. Ordinary output, repeated facts and changes
	// of sentence flush it unchanged. Viewers still receive all original bytes.
	if spinner && ptyCursorUp.MatchString(raw) {
		if c.redrawText == "" || strings.HasPrefix(clean, c.redrawText) || strings.HasPrefix(c.redrawText, clean) {
			if len(clean) >= len(c.redrawText) {
				c.redrawText, c.redrawRaw = clean, raw
			}
			if c.redrawSince.IsZero() {
				c.redrawSince = c.clock()
			}
			if c.clock().Sub(c.redrawSince) < maxPTYRedrawHold {
				return ""
			}
			// The group has been animating long enough to stay useful on its own.
			return c.flushRedraw()
		}
		previous := c.flushRedraw()
		c.redrawText, c.redrawRaw = clean, raw
		return previous
	}
	previous := c.flushRedraw()
	line := c.keepStatus(raw, clean, spinner)
	if previous != "" && line != "" {
		return previous + "\n" + line
	}
	return previous + line
}

func (c *ptyDiagnosticCollector) keepStatus(raw, clean string, spinner bool) string {
	key := strings.ToLower(strings.TrimRight(clean, ". …"))
	if spinner && key != "" {
		// Real AGY redraws include one-, two- and three-letter prefixes.
		// Prefer the current state for ambiguous prefixes such as "R";
		// otherwise they reset deduplication on every animation cycle.
		if c.lastSpinner != "" && strings.HasPrefix(c.lastSpinner, key) {
			key = c.lastSpinner
		}
		for _, status := range []string{"running command", "reading", "reading file", "thinking", "working", "managing tasks"} {
			if strings.HasPrefix(status, key) {
				key = status
				// Reading and Reading file share one redraw state.
				if strings.HasPrefix(key, "reading") {
					key = "reading"
				}
				break
			}
		}
	}
	// Collapse only recognized animated status redraws. Identical factual lines,
	// commands and errors remain separate diagnostic records.
	if spinner && (key == "running command" || key == "reading" || key == "thinking" || key == "working" || key == "managing tasks") {
		if c.lastSpinner == key {
			return ""
		}
		c.lastSpinner = key
	} else {
		c.lastSpinner = ""
	}
	// The cleaned line, never the raw bytes: this branch handled every ordinary
	// transcript row, so returning raw leaked escapes into every log line.
	return clean
}
