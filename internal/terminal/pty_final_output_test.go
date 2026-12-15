package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A harness that prints its answer and exits immediately must keep that answer.
// The master descriptor is the only place the kernel holds bytes the child wrote
// before exiting, so closing it the instant cmd.Wait reaps the child discards a
// whole transcript while the attempt still reports success.
func TestSpawnPTYKeepsOutputOfFastExitingChild(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "answer.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'FINAL_ANSWER_%s\\n' \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	proc, err := SpawnPTY(context.Background(), PTYConfig{
		TaskID:      "test-final-output",
		WorkDir:     dir,
		Shell:       script,
		Args:        []string{"kept"},
		Env:         []string{"HOME=" + dir, "TERM=xterm-256color"},
		InitialCols: 80,
		InitialRows: 24,
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer proc.Close()

	// Let the child finish and be reaped before reading anything: that is the
	// shape of a quick harness turn, and exactly where the descriptor used to be
	// closed underneath the reader.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !proc.IsClosed() {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)

	var out strings.Builder
	buf := make([]byte, 4096)
	for {
		n, readErr := proc.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if readErr != nil {
			break
		}
	}
	if !strings.Contains(out.String(), "FINAL_ANSWER_kept") {
		t.Fatalf("final transcript was lost: %q", out.String())
	}
}
