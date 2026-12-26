package task

import "testing"

func TestMaxCodeSlotsDefaultsAndBounds(t *testing.T) {
	t.Setenv("CUAN_MAX_CODE_SLOTS", "")
	if got := MaxCodeSlots(); got != 1 {
		t.Fatalf("default MaxCodeSlots() = %d, want 1", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "0")
	if got := MaxCodeSlots(); got != 1 {
		t.Fatalf("zero MaxCodeSlots() = %d, want 1", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "3")
	if got := MaxCodeSlots(); got != 3 {
		t.Fatalf("MaxCodeSlots() = %d, want 3", got)
	}
	t.Setenv("CUAN_MAX_CODE_SLOTS", "99")
	if got := MaxCodeSlots(); got != 8 {
		t.Fatalf("clamped MaxCodeSlots() = %d, want 8", got)
	}
}
