package runner

import (
	"strings"
	"testing"
)

func TestNativeReleaseDiagnosticRedactsBeforeTailBound(t *testing.T) {
	output := strings.Repeat("build output\n", 1000) + "error password=x\nshort=x\nsecret=top-secret-value\npostgres://user:database-password@db/project\nlast useful failure"
	got := nativeReleaseDiagnostic(output, []string{"SSH_PASSWORD=x", "API_TOKEN=top-secret-value", "DATABASE_URL=postgres://user:database-password@db/project"})
	for _, value := range []string{"short=x", "top-secret-value", "database-password"} {
		if strings.Contains(got, value) {
			t.Fatal("credential leaked")
		}
	}
	if len(got) > 6100 || !strings.Contains(got, "earlier output omitted") || !strings.Contains(got, "last useful failure") {
		t.Fatal("lost bounded failure tail")
	}
}

func TestNativeReleaseDiagnosticPreservesFailingLinesAcrossTruncation(t *testing.T) {
	var b strings.Builder
	b.WriteString("=== Failing lines ===\n")
	b.WriteString("not ok 42 - terminal switcher handles secret-token-123\n")
	b.WriteString("  error: expected chevron-down\n")
	b.WriteString("\n\n=== Output tail ===\n")
	for i := 0; i < 400; i++ {
		b.WriteString("ok 772 - passing subtest line padding with secret-token-123\n")
	}

	got := nativeReleaseDiagnostic(b.String(), []string{"API_TOKEN=secret-token-123"})
	if len(got) > 6000 {
		t.Fatalf("expected diagnostic <= 6000 bytes, got %d", len(got))
	}
	if !strings.Contains(got, "not ok 42 - terminal switcher handles [REDACTED]") {
		t.Fatalf("expected failing line to be preserved after truncation, got:\n%s", got)
	}
	if !strings.Contains(got, "error: expected chevron-down") {
		t.Fatalf("expected failure context line to be preserved")
	}
	if strings.Contains(got, "secret-token-123") {
		t.Fatalf("expected secret to be redacted")
	}
}
