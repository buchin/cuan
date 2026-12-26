package task

import (
	"runtime"
	"testing"
)

func TestMaxCodeSlotsDefaultsAndBounds(t *testing.T) {
	t.Setenv("CUAN_MAX_CODE_SLOTS", "")
	wantDefault := maxCodeSlotsForCores(runtime.NumCPU())
	if got := MaxCodeSlots(); got != wantDefault {
		t.Fatalf("default MaxCodeSlots() = %d, want %d", got, wantDefault)
	}
	if got := maxCodeSlotsForCores(1); got != 1 {
		t.Fatalf("1 core = %d, want 1", got)
	}
	if got := maxCodeSlotsForCores(2); got != 1 {
		t.Fatalf("2 cores = %d, want 1", got)
	}
	if got := maxCodeSlotsForCores(4); got != 2 {
		t.Fatalf("4 cores = %d, want 2", got)
	}
	if got := maxCodeSlotsForCores(8); got != 3 {
		t.Fatalf("8 cores = %d, want 3", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "0")
	if got := MaxCodeSlots(); got != 1 {
		t.Fatalf("zero MaxCodeSlots() = %d, want 1", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "4")
	if got := MaxCodeSlots(); got != 4 {
		t.Fatalf("MaxCodeSlots() = %d, want 4", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "99")
	if got := MaxCodeSlots(); got != 8 {
		t.Fatalf("clamped MaxCodeSlots() = %d, want 8", got)
	}
}
