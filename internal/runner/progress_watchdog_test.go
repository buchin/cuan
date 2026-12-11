package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// An agent waiting on one long command keeps redrawing "Running command...".
// Counting that animation as progress would hide a real stall, which is exactly
// the failure production showed: attempts kept printing a spinner while making
// no progress and were killed by the wall clock.
func TestSpinnerAnimationIsNotProgress(t *testing.T) {
	var c ptyDiagnosticCollector
	for _, frame := range []string{
		"\r⣯  \x1b[90mRunning command...\x1b[0m",
		"\r⣷  \x1b[90mRunning command...\x1b[0m",
		"\r\x1b[3A⣿  \x1b[90mRunning command...\x1b[0m",
		"\r⢿  \x1b[90mThinking...\x1b[0m",
		"\r⡿  \x1b[90mReading file\x1b[0m",
	} {
		c.Feed([]byte(frame))
		if c.Progressed() {
			t.Fatalf("animation frame reported as progress: %q", frame)
		}
	}
}

// An AGY attempt redraws an arbitrary progress sentence (here its session
// title) with a rotating braille spinner instead of a known status label.
// Production attempt att_f1efb56098e548d477fde4b5ed3f444b emitted only such
// frames for over an hour: each one refreshed the idle watchdog and extended
// the execution deadline through heartbeat activity, parking the lane while
// no work happened. Braille-bearing fragments are animation, never progress,
// on both the newline path and the bounded fragment path.
func TestAGYTitleRedrawFramesAreNotProgress(t *testing.T) {
	var c ptyDiagnosticCollector
	for _, frame := range []string{
		"\r⠋ Goal-driven loop delega⠙⬝⬝⬝⬝⬝⬝⬝⬝ ⠏ Goariveega⠏⬝⬝⬝⬝⬝",
		"\r\x1b[1A⠙ Gn loop delega⠙■■⬝⬝⬝⬝⬝⬝⬝⬝⠹⬝⬝⬝⬝⬝⬝⬝⬝ ⠹ Gl-drdlega⠹⬝⬝",
		"\r\x1b[38;2;255;255;255m⠹ Goal-dvloo⬝⬝⬝⬝⬝⬝⬝⬝⠸⠸⬝⬝⬝⬝⬝⬝⬝⬝",
	} {
		c.Feed([]byte(frame))
		if c.Progressed() {
			t.Fatalf("AGY title redraw frame reported as progress: %q", frame)
		}
	}

	// The same repaint stream without newlines falls into the fragment path
	// once it outgrows the pending cap; fragments must classify identically.
	var fragmented ptyDiagnosticCollector
	blob := strings.Repeat("\x1b[1A⠙ Goal-driven loop delega⠙⬝⬝⬝⬝⬝⬝⬝⬝ ⠹ Goal-dvloo⬝⬝⬝ ", 300)
	if len(blob) <= maxPTYDiagnosticFragment {
		t.Fatalf("fixture blob %d bytes must exceed fragment cap %d", len(blob), maxPTYDiagnosticFragment)
	}
	fragmented.Feed([]byte(blob))
	if fragmented.Progressed() {
		t.Fatal("fragment-path AGY redraw reported as progress")
	}
}

// Real work output must refresh the watchdog, otherwise a productive agent
// would be stopped as if it were stuck.
func TestRealOutputCountsAsProgress(t *testing.T) {
	var c ptyDiagnosticCollector
	c.Feed([]byte("PASS  web/src/features/inbox/ApprovalCard.test.tsx\n"))
	if !c.Progressed() {
		t.Fatal("real output did not count as progress")
	}

	c.Feed([]byte("\r⣯  \x1b[90mRunning command...\x1b[0m"))
	if c.Progressed() {
		t.Fatal("progress must reset between reads")
	}

	c.Feed([]byte("Edited 2 files (ApprovalCard.tsx, .gitignore)\n"))
	if !c.Progressed() {
		t.Fatal("edit activity did not count as progress")
	}
}

// Full-screen TUI harnesses repaint with cursor addressing and may emit no
// newline for long stretches; the collector then falls into the bounded
// fragment path. Real work arriving that way must still refresh the watchdog,
// otherwise a productive attempt is killed after one idle timeout even though
// its log is full of activity.
func TestFragmentOutputCountsAsProgress(t *testing.T) {
	var c ptyDiagnosticCollector
	blob := strings.Repeat("PASS  web/src/features/inbox/AttachmentGallery.test.tsx ", 400)
	if len(blob) <= maxPTYDiagnosticFragment {
		t.Fatalf("fixture blob %d bytes must exceed fragment cap %d", len(blob), maxPTYDiagnosticFragment)
	}
	c.Feed([]byte(blob))
	if !c.Progressed() {
		t.Fatal("fragment-path work output did not count as progress")
	}
}

// The idle budget must be long enough to outlast a single slow command but far
// shorter than the wall-clock ceiling, which is now only a safety bound.
func TestProgressIdleTimeoutIsShorterThanCeiling(t *testing.T) {
	idle := task.ProgressIdleTimeout()
	if idle <= 0 {
		t.Fatal("idle timeout must be positive")
	}
	ceiling := task.CalculateTaskTimeout("code", 1, "Build auth", "implement login")
	if idle >= ceiling {
		t.Fatalf("idle timeout %v must be shorter than the ceiling %v", idle, ceiling)
	}
	if idle > 20*time.Minute {
		t.Fatalf("idle timeout %v is too long to free a stuck lane promptly", idle)
	}
}
