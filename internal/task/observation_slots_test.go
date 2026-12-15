package task

import (
	"runtime"
	"testing"
)

func TestMaxObservationSlotsFollowsCoreCount(t *testing.T) {
	t.Setenv("CUAN_OBSERVATION_SLOTS", "")
	cores := runtime.NumCPU()
	got := MaxObservationSlots()
	if got < 1 {
		t.Fatalf("a host with %d cores must still run one observation, got %d", cores, got)
	}
	if got > 4 {
		t.Fatalf("the ceiling of four is lost: %d", got)
	}
	// The host that motivated this limit has two cores, and four concurrent
	// verifications there starved both the queue and the production server.
	if cores <= 2 && got != 1 {
		t.Fatalf("%d cores must admit exactly one observation, got %d", cores, got)
	}
}

func TestMaxObservationSlotsHonoursOverride(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{value: "0", want: 0},
		{value: "3", want: 3},
		{value: " 2 ", want: 2},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("CUAN_OBSERVATION_SLOTS", tc.value)
			if got := MaxObservationSlots(); got != tc.want {
				t.Fatalf("override %q gave %d, want %d", tc.value, got, tc.want)
			}
		})
	}
}

func TestMaxObservationSlotsIgnoresInvalidOverride(t *testing.T) {
	for _, value := range []string{"not-a-number", "-1", ""} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("CUAN_OBSERVATION_SLOTS", value)
			if got := MaxObservationSlots(); got < 1 || got > 4 {
				t.Fatalf("invalid override %q fell through to %d", value, got)
			}
		})
	}
}
