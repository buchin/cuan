package terminal

import (
	"reflect"
	"strings"
	"testing"
)

func TestNewWorkerScopeUnitKeepsSystemdSafeCharacters(t *testing.T) {
	unit := NewWorkerScopeUnit("task", "att_85192ffc2b6c5be74f0")
	if unit != "cuan-task-att_85192ffc2b6c5be74f0.scope" {
		t.Fatalf("unexpected unit name: %q", unit)
	}
	if strings.ContainsAny(unit, " /\\") {
		t.Fatalf("unit name contains characters systemd rejects: %q", unit)
	}
}

func TestNewWorkerScopeUnitSanitizesUserInput(t *testing.T) {
	unit := NewWorkerScopeUnit("project", "proj id/with spaces; rm -rf /")
	for _, r := range unit {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == ':':
		default:
			t.Fatalf("unit name kept unsafe character %q in %q", r, unit)
		}
	}
	if !strings.HasSuffix(unit, ".scope") {
		t.Fatalf("unit must end in .scope: %q", unit)
	}
	if len(unit) > 255 {
		t.Fatalf("unit name too long: %d", len(unit))
	}
}

func TestNewWorkerScopeUnitIsStableAndBoundedForLongIDs(t *testing.T) {
	long := strings.Repeat("a", 400)
	first := NewWorkerScopeUnit("task", long)
	second := NewWorkerScopeUnit("task", long)
	if first != second {
		t.Fatalf("unit name must be deterministic: %q != %q", first, second)
	}
	if len(first) > 255 {
		t.Fatalf("unit name too long: %d", len(first))
	}
	if NewWorkerScopeUnit("task", long+"b") == first {
		t.Fatal("different ids must not collapse to the same unit")
	}
}

func TestWorkerScopeCommandUsesSudoAndDropsRootBackToServiceUser(t *testing.T) {
	cfg := WorkerScopeConfig{
		Enabled:    true,
		Slice:      "cuan-agents.slice",
		MemoryHigh: "2500M",
		MemoryMax:  "3000M",
		UseSudo:    true,
		UID:        1000,
		GID:        1000,
	}
	command, argv := workerScopeCommandWithConfig(cfg, WorkerScopeSpec{Unit: "cuan-task-att_1.scope"}, []string{"HOME=/home/cuan", "PATH=/usr/local/bin:/usr/bin", "CUAN_WORKER_SCOPE_UNIT=spoofed"}, "/opt/cuan/bin/cuan-runner", []string{"worker-task", "--claim-file=/tmp/claim.json"})

	if command != "sudo" {
		t.Fatalf("expected sudo, got %q", command)
	}
	expectedPrefix := []string{"-n", "systemd-run", "--scope", "--quiet", "--collect", "--unit=cuan-task-att_1.scope", "--slice=cuan-agents.slice", "--uid=1000", "--gid=1000"}
	if !reflect.DeepEqual(argv[:len(expectedPrefix)], expectedPrefix) {
		t.Fatalf("unexpected scope prefix:\n got: %v\nwant: %v", argv[:len(expectedPrefix)], expectedPrefix)
	}
	if !containsSequence(argv, []string{"-p", "MemoryHigh=2500M"}) {
		t.Fatalf("missing MemoryHigh property: %v", argv)
	}
	if !containsSequence(argv, []string{"-p", "MemoryMax=3000M"}) {
		t.Fatalf("missing MemoryMax property: %v", argv)
	}
	if !containsSequence(argv, []string{"--setenv=HOME=/home/cuan"}) || !containsSequence(argv, []string{"--setenv=PATH=/usr/local/bin:/usr/bin"}) {
		t.Fatalf("worker environment must be forwarded through sudo: %v", argv)
	}
	for _, arg := range argv {
		if arg == "--setenv=CUAN_WORKER_SCOPE_UNIT=spoofed" {
			t.Fatalf("caller must not spoof the scope unit variable: %v", argv)
		}
	}
	tail := argv[len(argv)-5:]
	expectedTail := []string{"--setenv=CUAN_WORKER_SCOPE_UNIT=cuan-task-att_1.scope", "--", "/opt/cuan/bin/cuan-runner", "worker-task", "--claim-file=/tmp/claim.json"}
	if !reflect.DeepEqual(tail, expectedTail) {
		t.Fatalf("unexpected command tail: %v", argv)
	}
}

func TestWorkerScopeCommandAsRootDoesNotRequestIdentityChange(t *testing.T) {
	cfg := WorkerScopeConfig{
		Enabled: true,
		Slice:   "cuan-agents.slice",
		UID:     0,
		GID:     0,
	}
	command, argv := workerScopeCommandWithConfig(cfg, WorkerScopeSpec{Unit: "cuan-task-att_2.scope"}, nil, "/bin/cuan-runner", nil)
	if command != "systemd-run" {
		t.Fatalf("root must not need sudo, got %q", command)
	}
	for _, arg := range argv {
		if strings.HasPrefix(arg, "--uid=") || strings.HasPrefix(arg, "--gid=") {
			t.Fatalf("root invocation must not switch identity: %v", argv)
		}
	}
	if len(argv) < 2 || argv[len(argv)-2] != "--" || argv[len(argv)-1] != "/bin/cuan-runner" {
		t.Fatalf("unexpected argv: %v", argv)
	}
}

func TestWorkerScopeUnitPath(t *testing.T) {
	if got := workerScopeUnitPath("cuan-task-att_1.scope"); got != "/sys/fs/cgroup/system.slice/cuan-task-att_1.scope" {
		t.Fatalf("unexpected cgroup path: %q", got)
	}
}

func TestWorkerScopeEnvEntriesFiltersInvalidAssignments(t *testing.T) {
	entries := workerScopeEnvEntries([]string{
		"HOME=/home/cuan",
		"PATH=/usr/local/bin:/usr/bin",
		"NO_EQUALS",
		"=empty-name",
		"BAD\nNAME=value",
		"MULTILINE=line1\nline2",
		"TERM=ok\tvalue",
		"DATABASE_URL=postgres://user:secret@db/cuan",
		"CUAN_AUTH_SECRET=super-secret",
		"CUAN_WORKER_SCOPE_UNIT=spoofed",
	})
	want := []string{"HOME=/home/cuan", "PATH=/usr/local/bin:/usr/bin", "TERM=ok\tvalue"}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("unexpected env entries:\n got: %v\nwant: %v", entries, want)
	}
}

func TestWorkerScopeUnitPrefix(t *testing.T) {
	if got := WorkerScopeUnitPrefix(WorkerScopeKindTask); got != "cuan-task-" {
		t.Fatalf("unexpected task prefix: %q", got)
	}
	if got := WorkerScopeUnitPrefix(WorkerScopeKindProject); got != "cuan-project-" {
		t.Fatalf("unexpected project prefix: %q", got)
	}
	if got := WorkerScopeCgroupPath("cuan-agents.slice", "cuan-task-att_1.scope"); got != "/sys/fs/cgroup/cuan.slice/cuan-agents.slice/cuan-task-att_1.scope" {
		t.Fatalf("unexpected cgroup path: %q", got)
	}
	if got := WorkerSliceCgroupPath("cuan-agents.slice"); got != "/sys/fs/cgroup/cuan.slice/cuan-agents.slice" {
		t.Fatalf("unexpected slice path: %q", got)
	}
	if got := WorkerSliceCgroupPath("cuan-agents-foo.slice"); got != "/sys/fs/cgroup/cuan.slice/cuan-agents.slice/cuan-agents-foo.slice" {
		t.Fatalf("unexpected nested slice path: %q", got)
	}
	if got := WorkerSliceCgroupPath(""); got != "/sys/fs/cgroup" {
		t.Fatalf("unexpected root slice path: %q", got)
	}
}

func TestWorkerScopeReapIsDisabledWhenScopeIsUnavailable(t *testing.T) {
	ResetWorkerScopeDetectionForTests()
	t.Setenv("CUAN_WORKER_SCOPE", "off")
	if killed := ReapOrphanWorkerScopes("cuan-agents.slice", "cuan-task-", nil, 0); len(killed) != 0 {
		t.Fatalf("reaper must be a no-op without scope support, killed: %v", killed)
	}
}

func containsSequence(haystack, needle []string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if reflect.DeepEqual(haystack[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

// A worker ran the repository's own tests, the reconciler treated every scope
// outside its empty registry as orphaned, and killed the cgroup the test was
// running in. The server saw the worker vanish and marked the attempt
// interrupted. Work must never reap from inside a scope.
func TestReaperNeverRunsFromInsideAWorkerScope(t *testing.T) {
	t.Setenv("CUAN_WORKER_SCOPE_UNIT", "cuan-task-att_self.scope")
	if got := CurrentWorkerScope(); got != "cuan-task-att_self.scope" {
		t.Fatalf("current worker scope = %q", got)
	}
	if killed := ReapOrphanWorkerScopes("cuan-agents.slice", "cuan-task-", nil, 0); len(killed) != 0 {
		t.Fatalf("reaper ran inside its own worker scope, killed: %v", killed)
	}
}

func TestKillWorkerScopeRefusesItsOwnScope(t *testing.T) {
	t.Setenv("CUAN_WORKER_SCOPE_UNIT", "cuan-task-att_self.scope")
	err := KillWorkerScope("cuan-task-att_self.scope")
	if err == nil {
		t.Fatal("killing the caller's own scope must be refused")
	}
	if !strings.Contains(err.Error(), "this process runs in") {
		t.Fatalf("unexpected refusal: %v", err)
	}
}
