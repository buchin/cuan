package terminal

import "testing"

// Two dedicated task terminals in the same project used to share one session:
// production showed "Terminal · cuan" and "Terminal · CommandCode (@cc)" both
// resolving to project-term-proj_4978…, so opening one task's panel attached to
// the other task's shell and their logs interleaved.
func TestProjectSessionKeyScopesToTheOwnerTask(t *testing.T) {
	project := "proj_4978b0b914eaaf0d588df037977fb652"

	projectWide := ProjectSessionKey(project)
	if projectWide != "project-term-"+project {
		t.Fatalf("project-wide key changed: %q", projectWide)
	}

	cuan := ProjectSessionKey(project, "task_508f5175ea78")
	cc := ProjectSessionKey(project, "task_04a1725eb39c")
	if cuan == cc {
		t.Fatalf("two task terminals still share one session: %q", cuan)
	}
	if cuan == projectWide || cc == projectWide {
		t.Fatal("a task terminal must not fall back to the project-wide session")
	}
	if OwnerTaskFromSessionKey(cuan) != "task_508f5175ea78" {
		t.Fatalf("owner round-trip failed: %q", OwnerTaskFromSessionKey(cuan))
	}
	if OwnerTaskFromSessionKey(projectWide) != "" {
		t.Fatal("a project-wide key has no owner task")
	}
}

// An idempotent key keeps reconnects attached to the same PTY.
func TestProjectSessionKeyIsStableForTheSameOwner(t *testing.T) {
	project := "proj_1"
	first := ProjectSessionKey(project, "task_a")
	for i := 0; i < 5; i++ {
		if again := ProjectSessionKey(project, "task_a"); again != first {
			t.Fatalf("key is not stable: %q vs %q", again, first)
		}
	}
	// A key that is already canonical is left alone.
	if got := ProjectSessionKey(first, "task_a"); got == first {
		t.Fatal("expected a scoped key, got the input unchanged")
	}
}

// Long task ids must still produce a socket-safe name.
func TestProjectSessionKeyStaysSocketSafe(t *testing.T) {
	long := "msg_0bcfb90f-7808-4ef4-a4c7-bca54be4785a-and-more-id-padding-to-overflow"
	key := ProjectSessionKey("proj_4978b0b914eaaf0d588df037977fb652", long)
	if len(key) > 96 {
		t.Fatalf("session key too long for a socket path: %d", len(key))
	}
	if OwnerTaskFromSessionKey(key) == "" {
		t.Fatal("a long owner must still round-trip")
	}
	for _, r := range key {
		if !(r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			t.Fatalf("session key carries an unsafe character %q in %q", r, key)
		}
	}
}
