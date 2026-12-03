package runner

import (
	"strings"
	"testing"
	"time"
)

// fmt's %v on time.Duration leaked "1h29m59.24453949s" straight into the task
// terminal. A log line the owner reads must stay readable and must not imply
// precision nothing acts on.
func TestDescribeDurationRoundsToSeconds(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{time.Hour + 29*time.Minute + 59*time.Second + 244539490*time.Nanosecond, "1h29m59s"},
		{11*time.Minute + 19*time.Second + 717*time.Millisecond, "11m20s"},
		{24 * time.Hour, "24h0m0s"},
	}
	for _, c := range cases {
		got := describeDuration(c.in)
		if got != c.want {
			t.Fatalf("describeDuration(%v) = %q, want %q", c.in, got, c.want)
		}
		if strings.Contains(got, ".") {
			t.Fatalf("a formatted duration must not carry a fraction: %q", got)
		}
	}
}

func TestDescribeDurationOrEmpty(t *testing.T) {
	if got := describeDurationOrEmpty(0); got != "none" {
		t.Fatalf("an unset deadline must read as none, got %q", got)
	}
}
