package terminal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// End-to-end transport check: a real PTY shell must echo what the browser
// writes through the bridge wire protocol (0x00 + data). If this fails, typing
// in the terminal is broken at the transport layer regardless of the TUI.
func TestLiveBridgeStdinRoundTrip(t *testing.T) {
	proc, err := SpawnPTY(context.Background(), PTYConfig{
		TaskID:  "task-stdin-e2e",
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("SpawnPTY: %v", err)
	}
	defer proc.Close()

	sess := NewSession("sess-stdin-e2e", "task-stdin-e2e", proc, ModeInteractive)
	defer sess.Close()

	sub, _, err := sess.Subscribe("s1", ModeInteractive)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Unsubscribe("s1")

	collect := func(d time.Duration) string {
		var b strings.Builder
		deadline := time.After(d)
		for {
			select {
			case chunk := <-sub.SendChan:
				b.Write(chunk)
			case <-deadline:
				return b.String()
			}
		}
	}
	collect(500 * time.Millisecond) // drain the prompt
	if _, err := sess.WriteInput("s1", []byte("echo LIVEZZ\r")); err != nil {
		t.Fatalf("WriteInput: %v", err)
	}
	out := collect(2 * time.Second)
	if !strings.Contains(out, "LIVEZZ") {
		t.Fatalf("interactive shell did not echo stdin; got %q", out)
	}
}
