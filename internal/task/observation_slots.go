package task

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// MaxObservationSlots is how many read-only observations (verification, live
// inspection) may run at once. Each one compiles and runs the project's own
// checks, which is the most CPU-hungry work in the queue. A fixed cap of four
// assumed a host with headroom; on a two-core box it meant four verifications
// plus the production server competing for the same cores, so nothing finished
// and long attempts were killed and retried instead.
//
// The cap now follows real capacity: keep one core for the web server and the
// database, then let at most two observations share the remainder. A host with
// six or more cores keeps the previous ceiling of four.
//
// CUAN_OBSERVATION_SLOTS overrides it; a value of 0 disables observations
// entirely, which is a deliberate operational choice rather than a default.
func MaxObservationSlots() int {
	if value := strings.TrimSpace(os.Getenv("CUAN_OBSERVATION_SLOTS")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed >= 0 {
			return parsed
		}
	}
	cores := runtime.NumCPU()
	switch {
	case cores <= 2:
		return 1
	case cores <= 5:
		return 2
	default:
		return 4
	}
}

// MaxCodeSlots returns how many writable code tasks a single runner may execute
// concurrently in isolated task/<id> worktrees. Defaults conservatively based
// on host CPU count (<=2 cores: 1, 3-5 cores: 2, >=6 cores: 3) so
// non-developer users get Fural-like parallelism out of the box without
// exhausting a shared VPS. Set CUAN_MAX_CODE_SLOTS (1..8) to override.
// Schema migrations and deployments remain strictly serialized.
func MaxCodeSlots() int {
	if value := strings.TrimSpace(os.Getenv("CUAN_MAX_CODE_SLOTS")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			if parsed < 1 {
				return 1
			}
			if parsed > 8 {
				return 8
			}
			return parsed
		}
	}
	return maxCodeSlotsForCores(runtime.NumCPU())
}

func maxCodeSlotsForCores(cores int) int {
	switch {
	case cores <= 2:
		return 1
	case cores <= 5:
		return 2
	default:
		return 3
	}
}
