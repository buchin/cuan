package agent

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const codexInstallVersion = "0.180.0"

type codexDistribution struct {
	platform  string
	target    string
	integrity string
}

// Pin OpenAI's official platform packages and their npm dist.integrity
// digests together. The native layout includes the helpers Codex launches.
var codexDistributions = map[string]codexDistribution{
	"linux/amd64":  {"linux-x64", "x86_64-unknown-linux-musl", "J4NDVus5omTCK+onN+a8KFUcXmP2ddc3FB/FPikrGQfIU5eJyMZ/5gu5bvp49+9pbbvx2YwO6VDMqmT+arcyQg=="},
	"linux/arm64":  {"linux-arm64", "aarch64-unknown-linux-musl", "8biBqj5XLrjfB1PKB5/WlZjKUGhQ8koRBVi5CIRwg97ZXlcd039vizJ3gOfr/3z/0sUaI+9Rx8GVEtS+fsQ5sA=="},
	"darwin/amd64": {"darwin-x64", "x86_64-apple-darwin", "ActayWiZ1sOVQCZkZEMFzRB5eEYi8Baiesav+QLZSkwjH8ZTPMRVVM/9mRkHRXv0LYdsjYrEr8okKSPNiqmHCA=="},
	"darwin/arm64": {"darwin-arm64", "aarch64-apple-darwin", "19IG8fNGmwNPqdkP9EusfDJKCP1iexr+WqpgUMSBD5fSstK25p4G+g4w43G1Mlu286PI+nFEDWyA1bjVSTxAJA=="},
}

var codexInstallMu sync.Mutex

func (m *BinaryManager) codexInstallDir() string {
	return filepath.Join(m.BinDir(), ".codex-"+codexInstallVersion)
}

func (m *BinaryManager) hasPinnedCodexBinary() bool {
	managedBin := filepath.Join(m.codexInstallDir(), "bin", HarnessCodex)
	fi, err := os.Stat(managedBin)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0100 != 0
}

func (m *BinaryManager) pruneOldCodexVersions() {
	entries, err := os.ReadDir(m.BinDir())
	if err != nil {
		return
	}
	keep := filepath.Base(m.codexInstallDir())
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ".codex-") || entry.Name() == keep || strings.HasPrefix(entry.Name(), ".codex-install-") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(m.BinDir(), entry.Name()))
	}
}

// EnsurePinnedCodexIfInstalled upgrades an existing managed Codex installation
// to the pinned codexInstallVersion in place and prunes older .codex-* folders.
func (m *BinaryManager) EnsurePinnedCodexIfInstalled(ctx context.Context) error {
	if m.hasPinnedCodexBinary() {
		m.pruneOldCodexVersions()
		return nil
	}
	if m.locateAnyManagedCodex() == "" {
		return nil
	}
	_, err := m.ensureCodexBinary(ctx)
	return err
}

func (m *BinaryManager) ensureCodexBinary(ctx context.Context) (HarnessBinaryStatus, error) {
	if m.hasPinnedCodexBinary() {
		m.pruneOldCodexVersions()
		return m.DetectHarness(HarnessCodex), nil
	}
	codexInstallMu.Lock()
	defer codexInstallMu.Unlock()
	if m.hasPinnedCodexBinary() {
		m.pruneOldCodexVersions()
		return m.DetectHarness(HarnessCodex), nil
	}
	dist, ok := codexDistributions[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return HarnessBinaryStatus{}, errors.New("automatic Codex installation is unavailable on this platform")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	url := "https://registry.npmjs.org/@openai/codex/-/codex-" + codexInstallVersion + "-" + dist.platform + ".tgz"
	if err := installCodexDistribution(ctx, url, dist, m.codexInstallDir()); err != nil {
		return HarnessBinaryStatus{}, err
	}
	m.pruneOldCodexVersions()
	return m.DetectHarness(HarnessCodex), nil
}

func installCodexDistribution(ctx context.Context, url string, dist codexDistribution, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".codex-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive, err := os.Create(filepath.Join(stage, "codex.tgz"))
	if err != nil {
		return err
	}
	defer archive.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenAI's Codex package download returned HTTP %d", res.StatusCode)
	}
	const maxArchive = 200 << 20
	digest := sha512.New()
	size, err := io.Copy(io.MultiWriter(archive, digest), io.LimitReader(res.Body, maxArchive+1))
	if err != nil {
		return err
	}
	if size > maxArchive || base64.StdEncoding.EncodeToString(digest.Sum(nil)) != dist.integrity {
		return errors.New("Codex package failed integrity verification")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	root := filepath.Join(stage, "runtime")
	if err := extractCodexDistribution(ctx, archive, dist.target, root); err != nil {
		return err
	}
	binary := filepath.Join(root, "bin", "codex")
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := codexPrivateCommand(probeCtx, binary, stage, stage, "--version")
	out := &codexProbeLog{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil || strings.TrimSpace(out.String()) != "codex-cli "+codexInstallVersion {
		return errors.New("the installed Codex CLI failed its version check")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(root, destination); err != nil {
		// Another Cuan process may have installed the same version first.
		if info, statErr := os.Stat(filepath.Join(destination, "bin", "codex")); statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
			return err
		}
	}
	return nil
}

func extractCodexDistribution(ctx context.Context, archive io.Reader, target, root string) error {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(io.LimitReader(gz, 600<<20))
	prefix := "package/vendor/" + target + "/"
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, included := strings.CutPrefix(header.Name, prefix)
		if !included || header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg || !filepath.IsLocal(rel) || path.Clean(rel) != rel || rel == "." {
			return fmt.Errorf("invalid Codex package entry %q", header.Name)
		}
		dest := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|os.FileMode(header.Mode)&0100)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(file, reader)
		if err := errors.Join(copyErr, file.Close()); err != nil {
			return err
		}
	}
}
