package taskprocess

import (
	"os"
	"strconv"
	"strings"
)

// ResourceGuardrails holds default Go/Node memory and CPU bounds injected into
// agent subprocesses so builds stay fast on normal hosts without risking OOM on
// small VPS instances.
type ResourceGuardrails struct {
	GoMaxProcs  string
	GoMemLimit  string
	GoGC        string
	NodeOptions string
}

// ResourceGuardrailsForMemoryMB selects Go/Node build defaults based on total
// host RAM in MiB. Unknown/small hosts (< 2 GiB) keep the conservative 400MiB
// profile; larger hosts get enough headroom to avoid Go compiler GC thrashing
// on big packages such as internal/server.
func ResourceGuardrailsForMemoryMB(totalMB int64) ResourceGuardrails {
	switch {
	case totalMB >= 6*1024:
		return ResourceGuardrails{
			GoMaxProcs:  "2",
			GoMemLimit:  "1200MiB",
			GoGC:        "100",
			NodeOptions: "--max-old-space-size=512",
		}
	case totalMB >= 2*1024:
		return ResourceGuardrails{
			GoMaxProcs:  "2",
			GoMemLimit:  "768MiB",
			GoGC:        "100",
			NodeOptions: "--max-old-space-size=512",
		}
	default:
		// Keep memory guardrails conservative on small/unknown hosts without
		// pinning GOMAXPROCS=1 (which slows cold go vet/test >2.5x).
		return ResourceGuardrails{
			GoMaxProcs:  "",
			GoMemLimit:  "400MiB",
			GoGC:        "50",
			NodeOptions: "--max-old-space-size=512",
		}
	}
}

// readHostTotalMemoryMB reads MemTotal from /proc/meminfo on Linux.
// Returns 0 when unavailable so callers fall back to the conservative tier.
func readHostTotalMemoryMB() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMemTotalMB(string(raw))
}

func parseMemTotalMB(meminfo string) int64 {
	for _, line := range strings.Split(meminfo, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb / 1024
	}
	return 0
}

// DefaultResourceGuardrails returns the adaptive defaults for the current host.
func DefaultResourceGuardrails() ResourceGuardrails {
	return ResourceGuardrailsForMemoryMB(readHostTotalMemoryMB())
}

// EnsureResourceGuardrailEnv appends missing Go/Node resource bounds to env
// while preserving any explicit caller overrides.
func EnsureResourceGuardrailEnv(env []string) []string {
	return ensureResourceGuardrailEnvWithDefaults(env, DefaultResourceGuardrails())
}

func ensureResourceGuardrailEnvWithDefaults(env []string, defaults ResourceGuardrails) []string {
	hasGoMaxProcs := false
	hasNodeOptions := false
	hasGoMemLimit := false
	hasGoGC := false
	for _, e := range env {
		if strings.HasPrefix(e, "GOMAXPROCS=") {
			hasGoMaxProcs = true
		}
		if strings.HasPrefix(e, "NODE_OPTIONS=") {
			hasNodeOptions = true
		}
		if strings.HasPrefix(e, "GOMEMLIMIT=") {
			hasGoMemLimit = true
		}
		if strings.HasPrefix(e, "GOGC=") {
			hasGoGC = true
		}
	}
	res := append([]string(nil), env...)
	if !hasGoMaxProcs && defaults.GoMaxProcs != "" {
		res = append(res, "GOMAXPROCS="+defaults.GoMaxProcs)
	}
	if !hasNodeOptions {
		res = append(res, "NODE_OPTIONS="+defaults.NodeOptions)
	}
	if !hasGoMemLimit {
		res = append(res, "GOMEMLIMIT="+defaults.GoMemLimit)
	}
	if !hasGoGC {
		res = append(res, "GOGC="+defaults.GoGC)
	}
	return res
}
