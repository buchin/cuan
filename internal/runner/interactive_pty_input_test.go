package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/terminal"
)

// End-to-end proof for the interactive path: the fixture CLI echoes its prompt and
// then waits for a line on stdin, exactly like a harness waiting for a follow-up.
func TestInteractivePTYAcceptsTypedInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(binDir, "commandcode")
	script := "#!/bin/sh\nprintf 'prompt: %s\\n' \"$*\"\nIFS= read -r line\nprintf 'typed: %s\\n' \"$line\"\n"
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	proc, err := terminal.SpawnPTY(context.Background(), terminal.PTYConfig{
		TaskID:      "zz-byok",
		WorkDir:     t.TempDir(),
		Shell:       cli,
		Args:        []string{"--trust", "--yolo", "--max-turns", "1000", "finish the task"},
		Env:         []string{"HOME=" + home, "TERM=xterm-256color"},
		InitialCols: 100,
		InitialRows: 30,
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer proc.Close()

	read := func(want string, limit time.Duration) string {
		var buf strings.Builder
		deadline := time.Now().Add(limit)
		chunk := make([]byte, 4096)
		for time.Now().Before(deadline) {
			n, rErr := proc.Read(chunk)
			if n > 0 {
				buf.Write(chunk[:n])
				if strings.Contains(buf.String(), want) {
					break
				}
			}
			if rErr != nil {
				break
			}
		}
		return buf.String()
	}

	first := read("prompt:", 10*time.Second)
	if !strings.Contains(first, "finish the task") {
		t.Fatalf("prompt was not passed interactively: %q", first)
	}
	if _, err := proc.Write([]byte("follow up please\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	second := read("typed:", 10*time.Second)
	if !strings.Contains(second, "typed: follow up please") {
		t.Fatalf("typed input never reached the process: %q", second)
	}
	t.Logf("interactive PTY accepted typed input: %q", "follow up please")
}
