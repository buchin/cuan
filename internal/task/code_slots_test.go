package task

import (
	"runtime"
	"testing"
)

func TestMaxConcurrentCodeFollowsHostCapacity(t *testing.T) {
	t.Setenv("CUAN_MAX_CONCURRENT_CODE", "")
	cores := runtime.NumCPU()
	if got := MaxConcurrentCode(); got != 3*cores {
		t.Fatalf("default ceiling must be three per core (%d), got %d", 3*cores, got)
	}
}

func TestMaxConcurrentCodeHonoursOverride(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{value: "1", want: 1},
		{value: "6", want: 6},
		{value: " 4 ", want: 4},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("CUAN_MAX_CONCURRENT_CODE", tc.value)
			if got := MaxConcurrentCode(); got != tc.want {
				t.Fatalf("override %q gave %d, want %d", tc.value, got, tc.want)
			}
		})
	}
}

func TestMaxConcurrentCodeRejectsInvalidOverride(t *testing.T) {
	cores := runtime.NumCPU()
	for _, value := range []string{"0", "-2", "many"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("CUAN_MAX_CONCURRENT_CODE", value)
			if got := MaxConcurrentCode(); got != 3*cores {
				t.Fatalf("invalid override %q must fall back to the host default %d, got %d", value, 3*cores, got)
			}
		})
	}
}
