package runner

import "time"

// describeDuration renders a duration for a log line the owner reads.
//
// fmt's %v on a time.Duration prints the raw nanosecond count with full
// precision ("1h29m59.24453949s"), which leaked straight into the task terminal.
// The fraction is noise there: nothing acts on it, and it made a normal
// timeout look like a number to decode. Rounding to seconds keeps the value
// honest while staying readable ("1h30m0s", "11m19s").
func describeDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	return d.Round(time.Second).String()
}

// describeDurationOrEmpty avoids printing a zero deadline that was never set.
func describeDurationOrEmpty(d time.Duration) string {
	if d == 0 {
		return "none"
	}
	return describeDuration(d)
}
