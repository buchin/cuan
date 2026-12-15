package terminal

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// ReapOrphanedTerminalHarnesses terminates agent harness processes that
// Cuan spawned for a project terminal but whose owning worker or server
// died, leaving them reparented to init with a dead PTY as stdout. Such
// orphans never exit (their TUI keeps redrawing to nobody) and burn CPU
// indefinitely; accumulated over many deploys and session replaces they
// saturate the host. A harness is only reaped when ALL of these hold: its
// parent is init (ppid 1), the executable is a known agent harness, and its
// environment carries Cuan's terminal markers. Live sessions always have a
// worker or server parent and are never matched. Throttled to once a
// minute; called before spawning a detached worker so the host self-heals
// on next use.
var lastHarnessReapUnix atomic.Int64

var orphanHarnessBasenames = map[string]bool{
	"agy": true, "antigravity": true, "claude": true, "codex": true,
	"opencode": true, "grok": true, "commandcode": true, "gemini": true,
}

func ReapOrphanedTerminalHarnesses() int {
	if runtime.GOOS != "linux" || os.Getpid() == 1 {
		// PID 1 is the server itself in some containers; there ppid==1
		// would match live in-process sessions, so never sweep.
		return 0
	}
	now := time.Now().Unix()
	last := lastHarnessReapUnix.Load()
	if last != 0 && now-last < 60 {
		return 0
	}
	if !lastHarnessReapUnix.CompareAndSwap(last, now) {
		return 0
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	reaped := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		if !isOrphanedTerminalHarness(pid) {
			continue
		}
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		if !waitForPIDExit(pid, time.Second) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		reaped++
	}
	if reaped > 0 {
		log.Printf("[ProjectWorker] reaped %d orphaned terminal harness process(es)", reaped)
	}
	return reaped
}

func isOrphanedTerminalHarness(pid int) bool {
	base := "/proc/" + strconv.Itoa(pid)
	stat, err := os.ReadFile(filepath.Join(base, "stat"))
	if err != nil {
		return false
	}
	// comm (field 2) is parenthesized and may contain spaces or parens; ppid
	// is the second field after the closing paren.
	s := string(stat)
	closeIdx := strings.LastIndexByte(s, ')')
	if closeIdx < 0 || closeIdx+2 >= len(s) {
		return false
	}
	fields := strings.Fields(s[closeIdx+2:])
	if len(fields) < 2 {
		return false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid != 1 {
		return false
	}
	cmdline, err := os.ReadFile(filepath.Join(base, "cmdline"))
	if err != nil {
		return false
	}
	exe := strings.TrimRight(string(cmdline), "\x00")
	if i := strings.IndexByte(exe, 0); i >= 0 {
		exe = exe[:i]
	}
	if !orphanHarnessBasenames[filepath.Base(exe)] {
		return false
	}
	env, err := os.ReadFile(filepath.Join(base, "environ"))
	if err != nil {
		return false
	}
	return strings.Contains(string(env), "CUAN_PROJECT_TERMINAL_ID=") ||
		strings.Contains(string(env), "CUAN_AGENT_HARNESS=")
}
