package task

import (
	"regexp"
	"strings"
)

var (
	// A TUI writes more than CSI. It sets the window title with OSC and asks the
	// terminal questions with "?"-prefixed CSI. The old pattern put that OSC
	// branch after a single-character alternative, so it consumed only the ESC and
	// left the payload behind — a production log line read
	// `0;⌘ Command Code · 7ccabd1bc37…` instead of the title disappearing.
	//
	//	CSI:            ESC [ params intermediate final   (\x1b[?2004h, \x1b[c, \x1b[38;2;1;2;3m)
	//	OSC:            ESC ] payload BEL | ST           (\x1b]0;title\x07)
	//	DCS/PM/APC/SOS: ESC P|^|_|X payload ST
	//	Charset:        ESC ( B
	//	Two-character:  ESC =, ESC >, ESC M
	//	Lone ESC:       anything left over
	ansiEscapeRegex    = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[P^_X][^\x1b]*\x1b\\|[()#%][0-9A-Za-z]|[@-Z\\\-_.=<>]|\x1b)`)
	spinnerBulletRegex = regexp.MustCompile(`^[\s\x00-\x1f\r\x08\x7f\x{2800}-\x{28ff}\x{2022}\x{25cb}\x{25cf}\x{25aa}\x{25ab}\x{25e6}\*\-\+\>\$\:\;\.\|·⋮…]+`)
	noiseParenRegex    = regexp.MustCompile(`(?i)\(ctrl\+[a-z]\s+to\s+expand\)`)
)

// CleanTerminalStatusLine strips ANSI escape codes, terminal spinners (braille patterns),
// bullet markers, control characters, and keyboard hints from a terminal line.
func CleanTerminalStatusLine(line string) string {
	return cleanTerminalText(line, false)
}

// CleanTerminalDiagnostic preserves line boundaries in a multi-frame PTY
// diagnostic so provider messages do not join onto the preceding text.
func CleanTerminalDiagnostic(text string) string {
	return cleanTerminalText(text, true)
}

func cleanTerminalText(line string, preserveLines bool) string {
	if line == "" {
		return ""
	}
	// 1. Remove ANSI escape sequences
	cleaned := ansiEscapeRegex.ReplaceAllString(line, "")
	// 2. Remove noise parentheticals like (ctrl+o to expand)
	cleaned = noiseParenRegex.ReplaceAllString(cleaned, "")
	// 3. Remove carriage returns, backspaces, and non-printable control chars
	cleaned = strings.Map(func(r rune) rune {
		if preserveLines && (r == '\n' || r == '\r') {
			return '\n'
		}
		if r == '\r' || r == '\b' || (r < 32 && r != '\t') || r == 127 {
			return -1
		}
		return r
	}, cleaned)
	// 4. Strip spinner / braille and bullet / prompt symbols from start
	cleaned = spinnerBulletRegex.ReplaceAllString(cleaned, "")
	// 5. Trim whitespace
	cleaned = strings.TrimSpace(cleaned)
	return cleaned
}
