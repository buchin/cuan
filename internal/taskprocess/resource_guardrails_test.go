package taskprocess

import (
	"strings"
	"testing"
)

func TestResourceGuardrailsForMemoryMB(t *testing.T) {
	small := ResourceGuardrailsForMemoryMB(1024)
	if small.GoMaxProcs != "1" || small.GoMemLimit != "400MiB" || small.GoGC != "50" {
		t.Fatalf("unexpected small host tier: %+v", small)
	}

	unknown := ResourceGuardrailsForMemoryMB(0)
	if unknown.GoMaxProcs != "1" || unknown.GoMemLimit != "400MiB" || unknown.GoGC != "50" {
		t.Fatalf("unexpected unknown host tier: %+v", unknown)
	}

	medium := ResourceGuardrailsForMemoryMB(4096)
	if medium.GoMaxProcs != "2" || medium.GoMemLimit != "768MiB" || medium.GoGC != "100" {
		t.Fatalf("unexpected medium host tier: %+v", medium)
	}

	large := ResourceGuardrailsForMemoryMB(8192)
	if large.GoMaxProcs != "2" || large.GoMemLimit != "1200MiB" || large.GoGC != "100" {
		t.Fatalf("unexpected large host tier: %+v", large)
	}
}

func TestParseMemTotalMB(t *testing.T) {
	if got := parseMemTotalMB("MemTotal:       8162448 kB\nMemFree: 123 kB\n"); got != 7971 {
		t.Fatalf("got %d MB, want 7971", got)
	}
	if got := parseMemTotalMB("invalid"); got != 0 {
		t.Fatalf("expected 0 for invalid meminfo, got %d", got)
	}
}

func TestEnsureResourceGuardrailEnvPreservesOverrides(t *testing.T) {
	defaults := ResourceGuardrailsForMemoryMB(8192)
	res := ensureResourceGuardrailEnvWithDefaults([]string{"GOMAXPROCS=4", "FOO=bar"}, defaults)
	joined := strings.Join(res, ";")
	if !strings.Contains(joined, "GOMAXPROCS=4") || strings.Contains(joined, "GOMAXPROCS=2") {
		t.Fatalf("expected GOMAXPROCS=4 preserved, got %v", res)
	}
	if !strings.Contains(joined, "GOMEMLIMIT=1200MiB") || !strings.Contains(joined, "GOGC=100") {
		t.Fatalf("expected large-tier defaults injected, got %v", res)
	}
}
