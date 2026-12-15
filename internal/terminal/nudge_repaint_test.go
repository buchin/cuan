package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A full-screen TUI cannot be restored from a replay: its layout lives in cursor
// addressing, so a raw byte slice paints the text without the boxes. The client
// depends on the program repainting, which is what SIGWINCH asks for.
func TestNudgeRepaintDeliversSIGWINCH(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "winched")
	ready := filepath.Join(dir, "ready")
	script := filepath.Join(dir, "tui.sh")
	// Mimic a TUI: paint a frame, then repaint on SIGWINCH.
	body := `#!/bin/sh
trap 'echo repainted >> "` + marker + `"' WINCH
printf 'frame\n'
: > "` + ready + `"
i=0
while [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done
`
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proc, err := SpawnPTY(ctx, PTYConfig{TaskID: "nudge", WorkDir: dir, Shell: script, InitialCols: 80, InitialRows: 24})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer proc.Close()

	// Drain so the child never blocks on its frame.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := proc.Read(buf); err != nil {
				return
			}
		}
	}()

	// Wait until the child has installed its trap, or the signal can be lost.
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := proc.NudgeRepaint(); err != nil {
		t.Fatalf("nudge: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(marker); err == nil && strings.Contains(string(raw), "repainted") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the program never received SIGWINCH; a TUI would stay blank after reload")
}

// A repainting program must be asked for a repaint with a real size change:
// Ink-based CLIs (Command Code) compare the reported size and ignore a SIGWINCH
// that leaves it unchanged, so the reloaded terminal would stay blank.
func TestForceRepaintChangesWidthAndRestoresIt(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "sizes")
	ready := filepath.Join(dir, "ready")
	script := filepath.Join(dir, "tui.sh")
	// Model Command Code: repaint only when the reported size actually changed.
	body := `#!/bin/sh
last=$(stty size 2>/dev/null)
report() { now=$(stty size 2>/dev/null); if [ -n "$now" ] && [ "$now" != "$last" ]; then echo "$now" >> "` + marker + `"; last="$now"; fi; }
trap report WINCH
: > "` + ready + `"
i=0
while [ $i -lt 200 ]; do sleep 0.02; i=$((i+1)); done
`
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proc, err := SpawnPTY(ctx, PTYConfig{TaskID: "repaint", WorkDir: dir, Shell: script, InitialCols: 100, InitialRows: 30})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer proc.Close()

	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := proc.Read(buf); err != nil {
				return
			}
		}
	}()

	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// The size-preserving signal a reload used to send must not look like a
	// resize to the program.
	if err := proc.NudgeRepaint(); err != nil {
		t.Fatalf("nudge: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if raw, err := os.ReadFile(marker); err == nil && len(raw) > 0 {
		t.Fatalf("program saw a resize from a size-preserving SIGWINCH: %q", raw)
	}

	if err := proc.ForceRepaint(); err != nil {
		t.Fatalf("force repaint: %v", err)
	}
	if cols, rows := proc.GetSize(); cols != 100 || rows != 30 {
		t.Fatalf("repaint left the terminal at %dx%d, want 100x30", cols, rows)
	}

	// The program must have observed the narrowed frame and the restored one.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(marker)
		if err == nil {
			lines := strings.Fields(string(raw))
			if len(lines) >= 2 && lines[len(lines)-1] == "100" && lines[len(lines)-2] == "30" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the program never observed the width change; a TUI would not repaint after reload")
}

// A full-screen TUI must be seeded with the whole retained scrollback. Its
// repaint replaces the viewport, so a small seed leaves the reloaded terminal
// with nothing to scroll.
func TestCursorAddressingSessionSeedsFullScrollback(t *testing.T) {
	if !addressesScreen([]byte("\x1b[1;1Hframe")) {
		t.Fatal("absolute cursor positioning must be detected as a redrawing TUI")
	}
	if !addressesScreen([]byte("\x1b[?1049halt")) {
		t.Fatal("alternate-screen switch must be detected as a redrawing TUI")
	}
	// A line-oriented shell must keep the bounded seed.
	for _, plain := range [][]byte{
		[]byte("$ ls\r\nfile.txt\r\n"),
		[]byte("\x1b[32m$\x1b[0m git status\r\n"),
	} {
		if addressesScreen(plain) {
			t.Fatalf("plain shell output was treated as a redrawing TUI: %q", plain)
		}
	}
}

// Command Code redraws by moving the cursor back up and erasing in place, never
// by absolute addressing, so that pattern has to count as a rewritten screen.
func TestInkFrameCountsAsInPlaceRedraw(t *testing.T) {
	if !redrawsInPlace([]byte("\x1b[2K\x1b[1A\x1b[2K\r❯ hello")) {
		t.Fatal("an Ink-style in-place frame must be detected as a rewritten screen")
	}
	if !redrawsInPlace([]byte("\x1b[1;1Hframe")) {
		t.Fatal("absolute cursor positioning must be detected as a rewritten screen")
	}
	for _, plain := range [][]byte{
		[]byte("$ ls\r\nfile.txt\r\n"),
		[]byte("\x1b[32m$\x1b[0m git status\r\n"),
		// Readline redraws its own prompt in place, but never rewinds lines.
		[]byte("\r\x1b[K$ git status"),
	} {
		if redrawsInPlace(plain) {
			t.Fatalf("plain shell output was treated as a rewritten screen: %q", plain)
		}
	}
}
