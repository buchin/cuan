package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallCodexDistributionVerifiesBeforePublishing(t *testing.T) {
	manager := NewBinaryManager(t.TempDir())
	dist := codexDistribution{target: "test-platform"}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	writer := tar.NewWriter(gz)
	for _, file := range []struct{ path, contents string }{
		{"bin/codex", "#!/bin/sh\necho 'codex-cli " + codexInstallVersion + "'\n"},
		{"bin/codex-code-mode-host", "helper"},
		{"codex-path/rg", "rg"},
	} {
		header := &tar.Header{Name: "package/vendor/" + dist.target + "/" + file.path, Mode: 0755, Size: int64(len(file.contents))}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(file.contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive.Bytes())
	}))
	defer registry.Close()

	target := manager.codexInstallDir()
	if err := installCodexDistribution(context.Background(), registry.URL, dist, target); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("Expected package checksum rejection, got %v", err)
	}
	if status := manager.DetectHarness(HarnessCodex); status.Installed {
		t.Fatal("The unverified binary was published")
	}

	digest := sha512.Sum512(archive.Bytes())
	dist.integrity = base64.StdEncoding.EncodeToString(digest[:])
	if err := installCodexDistribution(context.Background(), registry.URL, dist, target); err != nil {
		t.Fatal(err)
	}
	status := manager.DetectHarness(HarnessCodex)
	if !status.Installed || status.Path != filepath.Join(target, "bin", "codex") || status.Version != "codex-cli "+codexInstallVersion {
		t.Fatalf("The verified installation could not be launched: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(target, "bin", "codex-code-mode-host")); err != nil {
		t.Fatalf("The bundled runtime helper is missing: %v", err)
	}
}

func TestLocateHarnessCodex_FallsBackToInstalledManagedVersion(t *testing.T) {
	binDir := t.TempDir()
	manager := NewBinaryManager(binDir)

	oldDir := filepath.Join(binDir, ".codex-0.177.3", "bin")
	if err := os.MkdirAll(oldDir, 0755); err != nil {
		t.Fatal(err)
	}
	oldBin := filepath.Join(oldDir, "codex")
	if err := os.WriteFile(oldBin, []byte("#!/bin/sh\necho 'codex-cli 0.177.3'\n"), 0755); err != nil {
		t.Fatal(err)
	}

	got, source := manager.locateHarness(HarnessCodex)
	if got != oldBin || source != "user_local_bin" {
		t.Fatalf("expected fallback to installed .codex-0.177.3 (%s), got %q (%q)", oldBin, got, source)
	}

	// Once the pinned version is installed, it must take priority.
	pinnedDir := filepath.Join(manager.codexInstallDir(), "bin")
	if err := os.MkdirAll(pinnedDir, 0755); err != nil {
		t.Fatal(err)
	}
	pinnedBin := filepath.Join(pinnedDir, "codex")
	if err := os.WriteFile(pinnedBin, []byte("#!/bin/sh\necho 'codex-cli "+codexInstallVersion+"'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	got, _ = manager.locateHarness(HarnessCodex)
	if got != pinnedBin {
		t.Fatalf("expected pinned version %s to win over fallback, got %q", pinnedBin, got)
	}
	if !manager.hasPinnedCodexBinary() {
		t.Fatal("expected hasPinnedCodexBinary() == true")
	}
	manager.pruneOldCodexVersions()
	if _, err := os.Stat(oldBin); !os.IsNotExist(err) {
		t.Fatalf("expected old .codex-0.177.3 pruned, got err=%v", err)
	}
	if _, err := os.Stat(pinnedBin); err != nil {
		t.Fatalf("expected pinned .codex-%s retained, got err=%v", codexInstallVersion, err)
	}
}
