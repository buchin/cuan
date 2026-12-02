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

// A full-screen TUI must be seeded with the whole retained scrollback. Its
// repaint replaces the viewport, so a small seed leaves the reloaded terminal
// with nothing to scroll.
func TestCursorAddressingSessionSeedsFullScrollback(t *testing.T) {
	if !screenAddressed([]byte("\x1b[1;1Hframe")) {
		t.Fatal("absolute cursor positioning must be detected as a redrawing TUI")
	}
	if !screenAddressed([]byte("\x1b[?1049halt")) {
		t.Fatal("alternate-screen switch must be detected as a redrawing TUI")
	}
	// A line-oriented shell must keep the bounded seed.
	for _, plain := range [][]byte{
		[]byte("$ ls\r\nfile.txt\r\n"),
		[]byte("\x1b[32m$\x1b[0m git status\r\n"),
	} {
		if screenAddressed(plain) {
			t.Fatalf("plain shell output was treated as a redrawing TUI: %q", plain)
		}
	}
}
