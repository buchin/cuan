package runner

import (
	"strings"
	"testing"
)

// Every branch that produces a persisted log line must return cleaned text.
//
// keepStatus handled every ordinary transcript row and returned the raw bytes, so
// the collector's cleaning was computed and then thrown away: real production
// captures leaked 11 and 35 lines still carrying OSC titles and CSI frames, which
// is the "log looks mangled / partly deleted" report.
func TestCollectorPersistsNoEscapeBytes(t *testing.T) {
	// One frame per shape the TUI writes, with real text after them.
	frames := []string{
		"\x1b]0;⌘ Command Code · abc… · deepseek-v4.1-flash-(latest)\x07",
		"\x1b]2;second title\x1b\\",
		"\x1b[?2004h\x1b[?25l\x1b[2A\x1b[13D",
		"\x1b[38;2;219;177;49m▄\x1b[0m",
		"\x1b=",
	}
	rows := []string{
		"✻ Thought for 3 seconds [ctrl+o to expand]",
		"✔ Ran (git status -sb) 239 lines",
		"SHELL  [cd /opt/cuan/data/workspaces/msg_x && ...]",
	}

	for _, frame := range frames {
		c := &ptyDiagnosticCollector{}
		var out []string
		for _, row := range rows {
			lines, _ := c.Feed([]byte(frame + row + "\r\n"))
			out = append(out, lines...)
		}
		out = append(out, c.Flush()...)
		if len(out) == 0 {
			t.Fatalf("frame %q produced no log lines at all", frame)
		}
		for _, line := range out {
			if strings.ContainsRune(line, 0x1b) {
				t.Fatalf("frame %q persisted escape bytes: %q", frame, line)
			}
			if strings.TrimSpace(line) == "" {
				t.Fatalf("frame %q persisted an empty line", frame)
			}
		}
	}

	// The redraw branch has its own buffer; it must be cleaned too.
	c := &ptyDiagnosticCollector{}
	c.redrawText = "Reading file src/main.go"
	c.redrawRaw = "\x1b[2A⠋ Reading file src/main.go"
	if got := c.flushRedraw(); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("flushRedraw persisted escape bytes: %q", got)
	}
}
