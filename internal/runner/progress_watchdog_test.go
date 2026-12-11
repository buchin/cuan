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

// A redraw frame whose braille spinner glyph leads the sentence loses that
// glyph to CleanTerminalStatusLine (which strips leading braille), so the
// held redraw group flushed after maxPTYRedrawHold looks like plain text.
// It is still animation: the flush must not count as progress, or an agent
// redrawing such frames refreshes the watchdog every hold window forever.
func TestFlushedLeadingSpinnerRedrawIsNotProgress(t *testing.T) {
	now := time.Unix(1700000000, 0)
	c := ptyDiagnosticCollector{now: func() time.Time { return now }}

	c.Feed([]byte("\r\x1b[1A⠹ Goal-driven loop delegation status\r"))
	if c.Progressed() {
		t.Fatal("held redraw frame reported as progress")
	}

	now = now.Add(maxPTYRedrawHold + time.Second)
	c.Feed([]byte("\r\x1b[1A⠸ Goal-driven loop delegation status\r"))
	if c.Progressed() {
		t.Fatal("flushed leading-spinner redraw reported as progress")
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

// The watchdog CPU branch used to credit any tick increase (>0 per 15s
// sample). A hung agent whose provider helper retries on a timer accumulates
// single ticks forever, so the stall clock never fired: production showed a
// verification attempt silent for 26 minutes. Credit now requires the same
// meaningful delta the project verifier watchdog uses, with uncredited ticks
// carried over so slow-but-real CPU work still earns credit.
func TestChildCPUCreditRequiresMeaningfulDelta(t *testing.T) {
	cases := []struct {
		name       string
		prev, cur  uint64
		count      int
		wantCredit bool
		wantNext   uint64
	}{
		{"single tick retry churn", 100, 101, 1, false, 100},
		{"below threshold", 100, 109, 1, false, 100},
		{"at threshold", 100, 110, 1, true, 110},
		{"above threshold", 100, 250, 1, true, 250},
		{"first window build", 0, 10, 1, true, 10},
		{"tree churned", 100, 50, 1, false, 50},
		{"no descendants", 100, 0, 0, false, 100},
	}
	for _, tc := range cases {
		credit, next := childCPUCredit(tc.prev, tc.cur, tc.count)
		if credit != tc.wantCredit || next != tc.wantNext {
			t.Fatalf("%s: childCPUCredit(%d, %d, %d) = (%v, %d), want (%v, %d)",
				tc.name, tc.prev, tc.cur, tc.count, credit, next, tc.wantCredit, tc.wantNext)
		}
	}

	// Uncredited ticks accumulate across samples until they earn credit.
	_, next := childCPUCredit(100, 105, 1)
	credit, next := childCPUCredit(next, 112, 1)
	if !credit || next != 112 {
		t.Fatalf("accumulated ticks did not earn credit: (%v, %d)", credit, next)
	}
	// After churn re-baselines, the new tree earns credit on its own delta.
	_, next = childCPUCredit(112, 40, 1)
	credit, next = childCPUCredit(next, 51, 1)
	if !credit || next != 51 {
		t.Fatalf("churned tree did not earn credit on its own delta: (%v, %d)", credit, next)
	}
}

// CPU credit alone must not keep a silent attempt alive indefinitely:
// production attempt att_1f233d94261f7bc3b84ddf3faef03318 earned descendant
// CPU credit for 81 minutes after its last output and only the wall-clock
// deadline stopped it. The ceiling bounds silent-but-busy grace to three
// idle budgets; real output resets the bound because the watchdogs track
// output progress separately from credited progress.
func TestCPUSilenceCeilingBoundsCredit(t *testing.T) {
	if got := cpuSilenceCeiling(7 * time.Minute); got != 21*time.Minute {
		t.Fatalf("cpuSilenceCeiling(7m) = %v, want 21m", got)
	}
	if got := cpuSilenceCeiling(2 * time.Minute); got != 6*time.Minute {
		t.Fatalf("cpuSilenceCeiling(2m) = %v, want 6m", got)
	}
	if got := cpuSilenceCeiling(0); got != 0 {
		t.Fatalf("cpuSilenceCeiling(0) = %v, want 0 (disabled)", got)
	}
	if ceiling := cpuSilenceCeiling(task.ProgressIdleTimeout()); ceiling >= task.CalculateTaskTimeout("code", 1, "Build auth", "implement login") {
		t.Fatalf("ceiling %v must stay far below the wall-clock ceiling", ceiling)
	}
}
