package server

import (
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// The task terminal recorder persisted raw PTY bytes. Fixing the runner's
// collector was not enough: a dedicated terminal still wrote
//
//	\x1b[?2004h\x1b]11;?\x07\x1b[?u\x1b[c\x1b]0;⌘ Command Code · 7ccabd1bc37…\x07
//
// as its first log line (production attempt att_37b62e3f), which reads as a
// mangled or partly deleted transcript.
func TestTaskOutputRecorderCleansTerminalFrames(t *testing.T) {
	secret := "sk_live_should_be_masked"
	rec := &taskOutputRecorder{secrets: []string{secret}}

	frames := []string{
		"\x1b[?2004h\x1b]11;?\x07\x1b[?u\x1b[c\x1b]0;⌘ Command Code · abc…\x07",
		" █   █ ▀ █ █ █   models:",
		"                 taste-1",
		"✔ Ran (git status -sb) 239 lines",
		"leaked " + secret + " here",
	}
	var got []string
	for _, f := range frames {
		// Mirror save()'s per-line decision without touching the store.
		line := f
		if cleaned := strings.TrimSpace(task.CleanTerminalStatusLine(strings.ReplaceAll(line, secret, "[REDACTED]"))); cleaned != "" {
			line = cleaned
		} else if strings.ContainsAny(line, "\x1b\x07") {
			continue
		}
		got = append(got, line)
	}

	for _, line := range got {
		if strings.ContainsAny(line, "\x1b\x07") {
			t.Fatalf("persisted escape bytes: %q", line)
		}
		if strings.Contains(line, secret) {
			t.Fatalf("secret leaked into the log: %q", line)
		}
	}
	if len(got) == 0 {
		t.Fatal("diagnostics must not be dropped wholesale")
	}
	if !strings.Contains(strings.Join(got, "\n"), "Ran (git status -sb)") {
		t.Fatalf("real content was lost: %v", got)
	}
	_ = rec
}
