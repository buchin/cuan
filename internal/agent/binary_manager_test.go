package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBinaryManager_DetectionAndInstall(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "cuan-binary-mgr-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mgr := NewBinaryManager(tempDir)

	// 1. Initially missing
	status := mgr.DetectHarness(HarnessClaude)
	if status.Installed {
		t.Errorf("expected claude to not be installed initially in %s", tempDir)
	}
	if status.Source != "missing" && status.Source != "system_path" {
		t.Errorf("unexpected initial source: %s", status.Source)
	}

	// 2. Real CLI present (the stand-in bootstrap script is not a real agent)
	if err := os.WriteFile(filepath.Join(tempDir, "claude"), []byte("#!/bin/sh\necho 'claude-code 1.0.0 (fixture)'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	installedStat := mgr.DetectHarness(HarnessClaude)
	if !installedStat.Installed {
		t.Fatalf("real claude fixture was not detected")
	}
	if !installedStat.Installed {
		t.Errorf("expected installed to be true after bootstrap")
	}
	if installedStat.Source != "user_local_bin" {
		t.Errorf("expected source user_local_bin, got %s", installedStat.Source)
	}

	// Check file on disk
	binPath := filepath.Join(tempDir, "claude")
	fi, err := os.Stat(binPath)
	if err != nil {
		t.Fatalf("stat failed on installed binary: %v", err)
	}
	if fi.Mode()&0111 == 0 {
		t.Errorf("expected executable permissions on %s, got mode %v", binPath, fi.Mode())
	}

	// 3. Re-detect harness
	recheck := mgr.DetectHarness(HarnessClaude)
	if !recheck.Installed || recheck.Source != "user_local_bin" {
		t.Errorf("expected re-detected binary to be installed from user_local_bin, got %+v", recheck)
	}
	if !strings.Contains(recheck.Version, "claude-code") {
		t.Errorf("unexpected version string: %s", recheck.Version)
	}

	// 4. Real CLIs for the remaining harnesses (stand-ins are not agents)
	for _, h := range []string{HarnessCodex, HarnessGrok, HarnessOpenCode, HarnessAGY, HarnessCommandCode} {
		if err := os.WriteFile(filepath.Join(tempDir, h), []byte("#!/bin/sh\necho '"+h+" 1.0.0 (fixture)'\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if stat := mgr.DetectHarness(h); !stat.Installed {
			t.Errorf("expected %s to be installed", h)
		}
	}

	all := mgr.DetectAllHarnesses()
	if len(all) != 6 {
		t.Errorf("expected 6 harnesses detected, got %d", len(all))
	}
}

func TestBinaryManager_HeadlessRunAndTimeout(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "cuan-binary-run-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mgr := NewBinaryManager(tempDir)
	ctx := context.Background()

	// Real CLI fixture (not the stand-in bootstrap script): echoes its prompt
	// like the real harness does in headless mode.
	if err := os.WriteFile(filepath.Join(tempDir, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'claude-code 1.0.0 (fixture)'; exit 0; fi\necho \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if st := mgr.DetectHarness(HarnessClaude); !st.Installed {
		t.Fatalf("install failed: real fixture not detected")
	}

	// Normal execution
	res, err := mgr.RunHeadless(ctx, HeadlessRunRequest{
		Harness: HarnessClaude,
		Prompt:  "Hello from Agent test",
		Secrets: []string{"SUPER_SECRET_1234"},
	})
	if err != nil {
		t.Fatalf("RunHeadless failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("expected exit code 0, got %d", res.ExitCode)
	}
	if !strings.Contains(res.Output, "Hello from Agent test") {
		t.Errorf("expected output to contain prompt, got %q", res.Output)
	}

	// Test hanging process with timeout safety
	hangingScript := `#!/usr/bin/env sh
if [ "$1" = "--version" ]; then
  echo "hanging-cli 1.0.0"
  exit 0
fi
sleep 10
exit 0
`
	hangingPath := filepath.Join(tempDir, "codex")
	if err := os.WriteFile(hangingPath, []byte(hangingScript), 0755); err != nil {
		t.Fatalf("write hanging script failed: %v", err)
	}

	timeoutCtx := context.Background()
	shortTimeout := 150 * time.Millisecond
	_, err = mgr.RunHeadless(timeoutCtx, HeadlessRunRequest{
		Harness: HarnessCodex,
		Prompt:  "This will time out",
		Timeout: shortTimeout,
	})
	if err != ErrExecutionTimeout {
		t.Errorf("expected ErrExecutionTimeout, got %v", err)
	}
}

func TestBinaryManager_ExecuteWithFallback(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "cuan-binary-fallback-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mgr := NewBinaryManager(tempDir)
	ctx := context.Background()

	// Mock BYOK Client
	byok := NewUniversalBYOKProvider(ProviderDeepSeek)
	byok.SetOfflineMock(true)

	// Harness 'claude' is not installed in tempDir and we ensure missing
	res, err := mgr.ExecuteWithFallback(ctx, HeadlessRunRequest{
		Harness: "uninstalled-harness",
		Prompt:  "What is the capital of Indonesia?",
	}, byok, "mock_key")

	if err != nil {
		t.Fatalf("ExecuteWithFallback failed: %v", err)
	}
	if !res.FallbackUsed {
		t.Errorf("expected FallbackUsed to be true")
	}
	if !strings.Contains(res.Output, "Mock Response") {
		t.Errorf("expected BYOK fallback response, got %q", res.Output)
	}
}

// A compiled harness binary must be recognised from its header alone. Reading
// the whole file made every catalog render cost ~160 ms per binary and stalled
// the settings page.
func TestIsRealAgentCLI_DoesNotReadWholeBinary(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agy")
	// Mach-O style header (NUL bytes) followed by a large body.
	body := make([]byte, 8*1024*1024)
	copy(body, []byte{0xcf, 0xfa, 0xed, 0xfe, 0, 0, 0, 0})
	if err := os.WriteFile(binary, body, 0755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; i < 20; i++ {
		if !IsRealAgentCLI(binary) {
			t.Fatalf("compiled binary was rejected as a stand-in")
		}
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("20 header checks on an 8MB binary took %s; the file is being read whole", elapsed)
	}

	// The Cuan stand-in script must still be refused.
	standIn := filepath.Join(dir, "opencode")
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\n# OpenCode (user-space headless)\necho hi\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if IsRealAgentCLI(standIn) {
		t.Fatal("stand-in bootstrap script was accepted as a real agent CLI")
	}
}

func TestBinaryManager_CommandCodeIsSupported(t *testing.T) {
	dir := t.TempDir()
	mgr := NewBinaryManager(dir)
	if err := os.WriteFile(filepath.Join(dir, HarnessCommandCode), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '1.93.6'; exit 0; fi\necho \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	status := mgr.DetectHarness(HarnessCommandCode)
	if !status.Installed || status.Source != "user_local_bin" {
		t.Fatalf("commandcode was not detected as an installed harness: %+v", status)
	}
	if status.Version != "1.93.6" {
		t.Fatalf("expected probed version 1.93.6, got %q", status.Version)
	}

	all := mgr.DetectAllHarnesses()
	found := false
	for _, s := range all {
		if s.Name == HarnessCommandCode {
			found = true
		}
	}
	if !found {
		t.Fatal("DetectAllHarnesses did not report commandcode")
	}
}

// CommandCode ships as an npm package; when the host has no npm the installer
// must say so plainly instead of reporting "unsupported harness" or faking a
// binary. A server without mp/npm cannot run the CommandCode brain.
func TestInstallCommandCodeWithoutNpmFailsClearly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no npm, no commandcode
	mgr := NewBinaryManager()
	_, err := mgr.InstallBinary(context.Background(), HarnessCommandCode)
	if err == nil {
		t.Fatal("expected a clear failure when npm is unavailable")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "npm") {
		t.Fatalf("failure must name the missing npm runtime, got %q", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "unsupported") {
		t.Fatalf("commandcode must not be reported as an unsupported harness: %q", err)
	}
}

// The catalog renders per request, so repeated detection must not fork a probe
// each time and concurrent detection must not stampede the same binary.
func TestBinaryManager_VersionProbeIsCachedAndSingleFlight(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "probe-count")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo x >> " + marker + "\n  echo '9.9.9'\n  exit 0\nfi\n"
	if err := os.WriteFile(filepath.Join(dir, HarnessClaude), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	mgr := NewBinaryManager(dir)

	for i := 0; i < 5; i++ {
		if st := mgr.DetectHarness(HarnessClaude); st.Version != "9.9.9" {
			t.Fatalf("unexpected version %q", st.Version)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); mgr.DetectHarness(HarnessClaude) }()
	}
	wg.Wait()

	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("probe never ran: %v", err)
	}
	if runs := strings.Count(string(raw), "x"); runs != 1 {
		t.Fatalf("expected exactly one --version probe, ran %d times", runs)
	}
}

// When a caller or test isolates HOME and PATH, DetectHarness must not leak
// host-installed binaries from hardcoded directories like /home/ubuntu/.local/bin.
func TestDetectHarness_RespectsIsolatedPATH(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	mgr := DefaultBinaryManager()
	for _, h := range []string{HarnessClaude, HarnessCodex, HarnessGrok, HarnessOpenCode, HarnessAGY, HarnessCommandCode} {
		st := mgr.DetectHarness(h)
		if st.Installed {
			t.Fatalf("isolated DetectHarness(%q) leaked host binary %q", h, st.Path)
		}
	}
}
