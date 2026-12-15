package terminal

import (
	"fmt"
	"github.com/buchin/cuan/internal/taskprocess"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// WorkerScopeConfig controls how detached agent workers are placed inside a
// transient systemd scope. A scope is a cgroup: every process the worker
// spawns (agent CLI, go test, compiler, php, npm, ...) inherits it, including
// children that call setsid(). That makes the whole tree killable at once and
// lets the host cap its memory.
type WorkerScopeConfig struct {
	// Enabled is false when CUAN_WORKER_SCOPE=off or the host cannot provide a
	// transient scope (non-Linux, no systemd-run, no passwordless sudo).
	Enabled bool
	// Slice is the parent systemd slice that aggregates worker limits.
	Slice string
	// MemoryHigh and MemoryMax are optional per-scope cgroup limits. Empty
	// means the slice limit alone applies.
	MemoryHigh string
	MemoryMax  string
	// UseSudo is true when the caller is not root and needs `sudo -n`.
	UseSudo bool
	// UID and GID are the identity the scoped worker must run as. When sudo is
	// used the command would otherwise inherit root, so the scope drops back to
	// the service user explicitly.
	UID int
	GID int
}

// WorkerScopeSpec is the resolved scope for one worker process tree.
type WorkerScopeSpec struct {
	Unit string
}

var (
	workerScopeOnce   sync.Once
	workerScopeCached WorkerScopeConfig
)

// WorkerScopeAvailability reports the current host's worker scope capability.
// The detection is cached because it runs a sudo probe.
func WorkerScopeAvailability() WorkerScopeConfig {
	workerScopeOnce.Do(func() {
		workerScopeCached = detectWorkerScope()
	})
	return workerScopeCached
}

// ResetWorkerScopeDetectionForTests clears the cached capability probe.
func ResetWorkerScopeDetectionForTests() {
	workerScopeOnce = sync.Once{}
	workerScopeCached = WorkerScopeConfig{}
}

func detectWorkerScope() WorkerScopeConfig {
	cfg := WorkerScopeConfig{Slice: workerScopeEnv("CUAN_AGENTS_SLICE", "cuan-agents.slice")}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CUAN_WORKER_SCOPE")), "off") {
		return cfg
	}
	if runtime.GOOS != "linux" {
		return cfg
	}
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return cfg
	}
	cfg.UID = os.Getuid()
	cfg.GID = os.Getgid()
	if cfg.UID != 0 {
		if _, err := exec.LookPath("sudo"); err != nil {
			return cfg
		}
		probe := exec.Command("sudo", "-n", "true")
		probe.Env = os.Environ()
		if err := probe.Run(); err != nil {
			return cfg
		}
		cfg.UseSudo = true
	}
	cfg.MemoryHigh = strings.TrimSpace(os.Getenv("CUAN_WORKER_MEMORY_HIGH"))
	cfg.MemoryMax = strings.TrimSpace(os.Getenv("CUAN_WORKER_MEMORY_MAX"))
	cfg.Enabled = true
	return cfg
}

func workerScopeEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// Worker scope kinds. The unit prefix is what lets a supervisor reap only the
// scopes it owns (task workers) instead of another component's scopes.
const (
	WorkerScopeKindTask    = "task"
	WorkerScopeKindProject = "project"
)

// WorkerScopeUnitPrefix is the unit-name prefix for a given kind.
func WorkerScopeUnitPrefix(kind string) string {
	return "cuan-" + scopeNameSegment(kind) + "-"
}

// NewWorkerScopeUnit builds a valid transient scope unit name for a worker.
// systemd allows [A-Za-z0-9:_.-] in unit names; everything else (ids can carry
// user input) is replaced with '-'.
func NewWorkerScopeUnit(kind, id string) string {
	var b strings.Builder
	b.WriteString("cuan-")
	b.WriteString(scopeNameSegment(kind))
	b.WriteString("-")
	b.WriteString(scopeNameSegment(id))
	if b.Len() > 200 {
		// Unit names are capped at 255 bytes. Keep a stable hash-sized tail.
		sum := fnv32a(id)
		b.Reset()
		b.WriteString("cuan-")
		b.WriteString(scopeNameSegment(kind))
		b.WriteString("-")
		b.WriteString(fmt.Sprintf("%08x", sum))
	}
	b.WriteString(".scope")
	return b.String()
}

func scopeNameSegment(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == ':', r == '_', r == '.', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		out = "worker"
	}
	return out
}

func fnv32a(value string) uint32 {
	var hash uint32 = 2166136261
	for i := 0; i < len(value); i++ {
		hash ^= uint32(value[i])
		hash *= 16777619
	}
	return hash
}

// WorkerScopeCommand returns the executable and arguments that start binArgs
// inside spec. It never starts the process; callers own stdio and lifecycle.
func WorkerScopeCommand(spec WorkerScopeSpec, env []string, bin string, args []string) (string, []string) {
	return workerScopeCommandWithConfig(WorkerScopeAvailability(), spec, env, bin, args)
}

func workerScopeCommandWithConfig(cfg WorkerScopeConfig, spec WorkerScopeSpec, env []string, bin string, args []string) (string, []string) {
	command := "systemd-run"
	argv := make([]string, 0, 20+len(args)+len(env))
	if cfg.UseSudo {
		command = "sudo"
		argv = append(argv, "-n", "systemd-run")
	}
	argv = append(argv,
		"--scope",
		"--quiet",
		"--collect",
		"--unit="+spec.Unit,
		"--slice="+cfg.Slice,
	)
	if cfg.UseSudo {
		argv = append(argv, fmt.Sprintf("--uid=%d", cfg.UID), fmt.Sprintf("--gid=%d", cfg.GID))
	}
	if cfg.MemoryHigh != "" {
		argv = append(argv, "-p", "MemoryHigh="+cfg.MemoryHigh)
	}
	if cfg.MemoryMax != "" {
		argv = append(argv, "-p", "MemoryMax="+cfg.MemoryMax)
	}
	// sudo scrubs the environment and systemd starts scopes with a clean one.
	// Agent CLIs depend on the caller's PATH and HOME (credentials live in the
	// service user's home), so forward the worker environment explicitly.
	// Without this the worker would run with root's HOME and fail to find the
	// signed-in agent account.
	for _, entry := range workerScopeEnvEntries(env) {
		argv = append(argv, "--setenv="+entry)
	}
	// The unit name is consumed by the worker itself. Project workers persist it
	// next to their pid record and use it to kill the whole scope later.
	argv = append(argv, "--setenv=CUAN_WORKER_SCOPE_UNIT="+spec.Unit)
	argv = append(argv, "--", bin)
	argv = append(argv, args...)
	return command, argv
}

// workerScopeForwardedEnv names the environment variables a scoped worker
// needs. The scope is entered through sudo, which scrubs the environment, so
// anything not forwarded is lost. This is an allowlist on purpose: forwarding
// the whole environment would put secrets (DATABASE_URL, CUAN_AUTH_SECRET, ...)
// on systemd-run's argv, where every local user can read them in /proc.
//
// Agent credentials live under HOME, and workers build their own per-attempt
// environment (task variables, git askpass) after they start, so this list only
// needs to cover process basics and build tuning.
var workerScopeForwardedEnv = []string{
	"HOME", "PATH", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ",
	"LANG", "LC_ALL", "LC_CTYPE", "LANGUAGE",
	"SSH_AUTH_SOCK",
	"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
	"GOGC", "GOMAXPROCS", "GOMEMLIMIT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOPROXY", "GOFLAGS", "GOTOOLCHAIN",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"CUAN_WORKSPACES_DIR", "CUAN_WORKSPACE_RETENTION_HOURS", taskprocess.GoBuildGateDirEnv,
	"CUAN_AGENT_MAX_RSS_MB", "CUAN_AGENT_NICE", "CUAN_TERMINAL_MAX_RSS_MB",
	"CUAN_WORKER_MAX_RUNTIME", "CUAN_WORKER_SCOPE", "CUAN_AGENTS_SLICE",
}

// workerScopeEnvEntries keeps allowlisted NAME=VALUE pairs, drops NULs and
// non-assignments, and prevents the caller from spoofing the scope unit
// variable.
func workerScopeEnvEntries(env []string) []string {
	allowed := make(map[string]struct{}, len(workerScopeForwardedEnv))
	for _, name := range workerScopeForwardedEnv {
		allowed[name] = struct{}{}
	}
	entries := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if _, ok := allowed[name]; !ok {
			continue
		}
		if strings.ContainsRune(entry, '\x00') {
			continue
		}
		// systemd-run rejects values with control characters; a rejected value
		// would make the whole scope start fail, so skip it instead.
		if hasControlChars(entry) {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			return true
		}
	}
	return false
}

// StartWorkerInScope starts binArgs in a transient scope and returns the
// running command together with the scope unit name. The caller is responsible
// for waiting on the command and for killing the scope when it must be stopped.
func StartWorkerInScope(unit, dir, bin string, args []string, env []string, stdout, stderr *os.File) (*exec.Cmd, error) {
	if !WorkerScopeAvailability().Enabled {
		return nil, fmt.Errorf("worker scope is not available on this host")
	}
	// A transient unit whose previous process was SIGKILLed can linger in a
	// failed/loaded state; starting the same unit name then fails with
	// "already loaded" and the worker silently never runs (every later spawn
	// repeats it). Clear any stale state first; best effort, since a fresh
	// name or an inactive unit makes this a no-op.
	resetFailedScopeUnit(unit)
	command, argv := workerScopeCommandWithConfig(WorkerScopeAvailability(), WorkerScopeSpec{Unit: unit}, env, bin, args)
	cmd := exec.Command(command, argv...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// CurrentWorkerScope reports the transient scope unit this process runs in, if
// any. The launcher exports it for its worker; cgroupfs answers the same
// question for a descendant that only inherited the environment indirectly.
func CurrentWorkerScope() string {
	if unit := strings.TrimSpace(os.Getenv("CUAN_WORKER_SCOPE_UNIT")); unit != "" {
		return unit
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		_, path, ok := strings.Cut(line, "::")
		if !ok {
			continue
		}
		unit := filepath.Base(strings.TrimSpace(path))
		if strings.HasPrefix(unit, "cuan-") && strings.HasSuffix(unit, ".scope") {
			return unit
		}
	}
	return ""
}

// resetFailedScopeUnit clears a stale failed/loaded transient unit so its
// name can be started again. Best effort with a bounded wait.
func resetFailedScopeUnit(unit string) {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return
	}
	cfg := WorkerScopeAvailability()
	command := "systemctl"
	args := []string{"reset-failed", unit}
	if cfg.UseSudo {
		command = "sudo"
		args = append([]string{"-n", "systemctl"}, args...)
	}
	cmd := exec.Command(command, args...)
	cmd.Env = os.Environ()
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return
	}
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
	}
}

// KillWorkerScope terminates every process in the transient scope. Because the
// scope is a cgroup, agent children that detached with setsid() (go test,
// compilers, background shells) are killed too, which a process-group signal
// cannot do.
func KillWorkerScope(unit string) error {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return fmt.Errorf("scope unit is empty")
	}
	if self := CurrentWorkerScope(); self != "" && self == unit {
		// A process inside the scope is the work being protected, not its owner.
		// Killing here terminates the attempt mid-run and looks like a lost
		// heartbeat from the server's side.
		return fmt.Errorf("refusing to kill the worker scope this process runs in (%s)", unit)
	}
	cfg := WorkerScopeAvailability()
	command := "systemctl"
	args := []string{"kill", "--signal=SIGKILL", unit}
	if cfg.UseSudo {
		command = "sudo"
		args = append([]string{"-n", "systemctl"}, args...)
	}
	cmd := exec.Command(command, args...)
	cmd.Env = os.Environ()
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			// A scope that already exited is a successful kill from the caller's
			// point of view.
			message := strings.ToLower(err.Error())
			if strings.Contains(message, "not loaded") || strings.Contains(message, "not found") || strings.Contains(message, "no such unit") {
				return nil
			}
			return err
		}
		// Free the unit name so the next spawn for this session can start a
		// scope instead of failing with "already loaded".
		resetFailedScopeUnit(unit)
		return nil
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		return fmt.Errorf("timed out killing worker scope %s", unit)
	}
}

// TerminateWorkerScopeOrGroup prefers the cgroup kill so detached descendants
// die with the worker, then falls back to the POSIX process group.
func TerminateWorkerScopeOrGroup(unit string, pid int) {
	if strings.TrimSpace(unit) != "" {
		_ = KillWorkerScope(unit)
	}
	if pid > 0 {
		TerminateProcessGroup(pid)
	}
}

// WorkerScopeActive reports whether a transient scope unit still exists.
func WorkerScopeActive(unit string) bool {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return false
	}
	cfg := WorkerScopeAvailability()
	command := "systemctl"
	args := []string{"is-active", "--quiet", unit}
	if cfg.UseSudo {
		command = "sudo"
		args = append([]string{"-n", "systemctl"}, args...)
	}
	return exec.Command(command, args...).Run() == nil
}

// workerScopeUnitPath is the cgroup path systemd uses for a transient scope.
// Kept as a helper so tests can assert the mapping without touching cgroupfs.
func workerScopeUnitPath(unit string) string {
	return "/sys/fs/cgroup/system.slice/" + unit
}

// DefaultWorkerScopeGrace protects a scope that was just started by another
// Cuan process on the same host before its registry record is written.
const DefaultWorkerScopeGrace = 2 * time.Minute

// WorkerSliceCgroupPath maps a slice unit name to its cgroupfs directory.
// systemd nests slices by the dashes in their name: cuan-agents.slice lives
// under cuan.slice, not directly under /sys/fs/cgroup.
func WorkerSliceCgroupPath(slice string) string {
	name := strings.TrimSuffix(strings.TrimSpace(slice), ".slice")
	if name == "" {
		return "/sys/fs/cgroup"
	}
	parts := strings.Split(name, "-")
	path := "/sys/fs/cgroup"
	segment := ""
	for i, part := range parts {
		if part == "" {
			continue
		}
		if segment == "" {
			segment = part
		} else {
			segment += "-" + part
		}
		path = filepath.Join(path, segment+".slice")
		_ = i
	}
	return path
}

// WorkerScopeCgroupPath returns the cgroupfs path of a scope inside slice.
func WorkerScopeCgroupPath(slice, unit string) string {
	return filepath.Join(WorkerSliceCgroupPath(slice), unit)
}

// cgroupV2Available reports whether the host uses the unified cgroup hierarchy.
// Orphan detection is only reliable there, so cgroup v1 hosts keep the old
// process-group behaviour.
func cgroupV2Available() bool {
	_, err := os.Stat("/sys/fs/cgroup/cgroup.controllers")
	return err == nil
}

// ListWorkerScopes returns the transient scope units directly under slice whose
// names start with prefix. Reading cgroupfs is enough: systemd creates one
// directory per scope, so no systemctl round-trip (or sudo) is needed.
func ListWorkerScopes(slice, prefix string) []string {
	if runtime.GOOS != "linux" || !cgroupV2Available() {
		return nil
	}
	entries, err := os.ReadDir(WorkerSliceCgroupPath(slice))
	if err != nil {
		return nil
	}
	units := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasSuffix(name, ".scope") {
			continue
		}
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		units = append(units, name)
	}
	return units
}

// WorkerScopeAge reports how long a scope unit has existed. The cgroup
// directory is created with the unit, and its entry set changes rarely, so its
// mtime is a good enough creation timestamp for the orphan grace window.
func WorkerScopeAge(slice, unit string) (time.Duration, bool) {
	fi, err := os.Stat(WorkerScopeCgroupPath(slice, unit))
	if err != nil {
		return 0, false
	}
	return time.Since(fi.ModTime()), true
}

// HostScopeReapingAllowed reports whether this process may kill worker scopes
// that no registry record claims.
//
// Only the host's production supervisor owns the agent slice. Two callers are
// never that owner. A process already inside a worker scope is work, not the
// supervisor: from in there every other live scope looks orphaned, and the
// repo's own test suite once killed the very worker it ran in, which the server
// reported as a lost heartbeat and an interrupted attempt. A test binary is not
// the supervisor either, and that case is not covered by the scope check: a
// `go test` started from a plain shell has an empty current scope, so the
// reconciler listed every live cuan-task-* scope on the host, treated each as an
// orphan (its keep set only holds the test's own records) and killed live
// production workers.
func HostScopeReapingAllowed() bool {
	return scopeReapingAllowed(CurrentWorkerScope(), testing.Testing())
}

// scopeReapingAllowed is the policy itself, split out so it can be asserted
// without depending on which cgroup or binary the test happens to run in.
func scopeReapingAllowed(currentScope string, testBinary bool) bool {
	if strings.TrimSpace(currentScope) != "" {
		return false
	}
	return !testBinary
}

// ReapOrphanWorkerScopes kills scopes under slice that no live worker owns.
//
// A registry record can disappear while its process tree keeps running: the
// supervisor may have marked the attempt interrupted, crashed, or been updated.
// Those trees are exactly what pushed the host into memory thrashing, because
// setsid() descendants (go test, compilers) outlive the worker that spawned
// them. Scopes make them discoverable and killable as a unit.
func ReapOrphanWorkerScopes(slice, prefix string, keep map[string]struct{}, grace time.Duration) []string {
	if !WorkerScopeAvailability().Enabled {
		return nil
	}
	// A process inside a worker scope is work, never the supervisor that owns
	// the registry. From in here every other live scope looks orphaned, and the
	// caller's own scope is one of them: the repo's own test suite ran the
	// reconciler inside a worker and killed that worker's cgroup, which the
	// server then reported as a lost heartbeat and an interrupted attempt.
	if !HostScopeReapingAllowed() {
		return nil
	}
	killed := make([]string, 0)
	for _, unit := range ListWorkerScopes(slice, prefix) {
		if _, ok := keep[unit]; ok {
			continue
		}
		if age, ok := WorkerScopeAge(slice, unit); ok && age < grace {
			continue
		}
		if err := KillWorkerScope(unit); err != nil {
			log.Printf("[WorkerScope] Failed to reap orphan scope %s: %v", unit, err)
			continue
		}
		killed = append(killed, unit)
	}
	return killed
}
