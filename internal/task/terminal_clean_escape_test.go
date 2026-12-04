package task

import "testing"

// A TUI writes more than CSI sequences. Terminal-title OSC and "?"-prefixed
// queries used to survive cleaning, so a production log line read
// "0;⌘ Command Code · 7ccabd1bc37…" — the title payload of an escape that was
// only half removed. That is the "log looks mangled" report.
func TestCleanTerminalStatusLineRemovesEscapeFamilies(t *testing.T) {
	cases := map[string]string{
		"\x1b[?2004h":                 "",
		"\x1b[?u":                     "",
		"\x1b[c":                      "",
		"\x1b[2A\x1b[13D":             "",
		"\x1b[38;2;1;2;3mtext\x1b[0m": "text",
		// OSC: window title, both terminators.
		"\x1b]0;title\x07":       "",
		"\x1b]11;?\x07":          "",
		"\x1b]0;title\x1b\\":     "",
		"\x1b]2;⌘ Command\x07ok": "ok", // payload gone, real text kept
		// DCS and friends.
		"\x1bPq#0;2;0;0;0#1\x1b\\": "",
		// Two-character escapes.
		"\x1b=":    "",
		"\x1b(Bhi": "hi",
	}
	for in, want := range cases {
		if got := CleanTerminalStatusLine(in); got != want {
			t.Fatalf("CleanTerminalStatusLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// Real text must survive untouched: the cleaner must not eat content.
func TestCleanTerminalStatusLineKeepsRealText(t *testing.T) {
	in := "   ✔ Ran (git status -sb) 239 lines"
	got := CleanTerminalStatusLine(in)
	if got == "" {
		t.Fatalf("lost all content from %q", in)
	}
	if containsEscape(got) {
		t.Fatalf("escape survived: %q", got)
	}
}

func containsEscape(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			return true
		}
	}
	return false
}
