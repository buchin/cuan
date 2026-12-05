package task

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// MaxConcurrentCode is the ceiling on writable code executions one runner may
// hold at once, counted across every project. It is a capacity limit, not an
// overlap guard: two tasks from different projects have separate workspaces and
// repositories, so they may run together, while tasks inside one project are
// still serialized by the per-project git deployment clauses in the claim query.
//
// The old scheduler treated the code lane as a single global slot, so one long
// execution in any project starved every queued code task on the host. Sizing
// the slot to the machine restores cross-project progress without promising
// unbounded parallelism: three executions per core is the observed safe point
// before build and test runs start competing for the same cores.
func MaxConcurrentCode() int {
	if value := strings.TrimSpace(os.Getenv("CUAN_MAX_CONCURRENT_CODE")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed >= 1 {
			return parsed
		}
	}
	return 3 * runtime.NumCPU()
}
