package runner

import (
	"strings"
	"testing"
	"time"
)

// A redraw group is held until a different sentence arrives so only its most
// complete version is persisted. Nothing bounded that wait: production attempt
// att_98fa7b6c animated one sentence for 24 minutes and wrote every log line at
// once when it finished, so the task terminal showed nothing live.
const redrawFrame = "\x1b[1A\x1b[2K⠋ Running command...\r"

func TestPTYCollectorHoldsARedrawGroupBriefly(t *testing.T) {
	c := &ptyDiagnosticCollector{}
	if out, _ := c.Feed([]byte(redrawFrame)); len(out) != 0 {
		t.Fatalf("a fresh redraw group must not be persisted immediately: %v", out)
	}
}

func TestPTYCollectorFlushesARedrawGroupThatNeverChanges(t *testing.T) {
	c := &ptyDiagnosticCollector{}
	c.Feed([]byte(redrawFrame))
	// Simulate the group having animated past the hold window.
	c.redrawSince = time.Now().Add(-maxPTYRedrawHold - time.Second)
	out, _ := c.Feed([]byte(redrawFrame))
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, "Running command") {
		t.Fatalf("a redraw group older than the hold window must be flushed, got %v", out)
	}
	c.redrawSince = time.Time{}
}

func TestPTYCollectorFlushesOnSentenceChange(t *testing.T) {
	c := &ptyDiagnosticCollector{}
	c.Feed([]byte(redrawFrame))
	out, _ := c.Feed([]byte("\x1b[1A\x1b[2K⠙ Reading file src/main.go\r"))
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, "Running command") {
		t.Fatalf("a superseded redraw must be flushed, got %v", out)
	}
}
