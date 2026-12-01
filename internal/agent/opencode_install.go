package agent

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// OpenCode informational channels. Each channel publishes the exact CLI
// version and the npm packages that carry it, so Cuan never has to guess which
// release is newest.
// Declared as variables so tests can point them at a fixture registry.
var (
	opencodeLatestChannelURL = "https://opencode.ai/update/api/latest/cli/npm"
	opencodeNPMRegistryURL   = "https://registry.npmjs.org/%s/%s"
)

// openCodeTargets maps the current host to the published CLI package suffix.
// OpenCode publishes Cuan-relevant CLI archives per OS and arch; musl targets
// are selected by the installer at runtime, so Cuan only claims the glibc ones.
var openCodeTargets = map[string]string{
	"linux/amd64":  "linux-x64",
	"linux/arm64":  "linux-arm64",
	"darwin/amd64": "darwin-x64",
	"darwin/arm64": "darwin-arm64",
}

type openCodeChannel struct {
	Version  string `json:"version"`
	Metadata struct {
		Package string `json:"package"`
	} `json:"metadata"`
}

type openCodePackage struct {
	Dist struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

// OpenCodeLatestVersion reports the CLI version OpenCode currently ships on its
// stable channel. Cuan installs this instead of a hardcoded or stale release.
func OpenCodeLatestVersion(ctx context.Context, client *http.Client) (string, error) {
	ch, err := fetchOpenCodeChannel(ctx, client)
	if err != nil {
		return "", err
	}
	return ch.Version, nil
}

func fetchOpenCodeChannel(ctx context.Context, client *http.Client) (openCodeChannel, error) {
	var ch openCodeChannel
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opencodeLatestChannelURL, nil)
	if err != nil {
		return ch, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return ch, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ch, fmt.Errorf("OpenCode release channel returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ch); err != nil {
		return ch, fmt.Errorf("decode OpenCode release channel: %w", err)
	}
	if ch.Version == "" || ch.Metadata.Package == "" {
		return ch, fmt.Errorf("OpenCode release channel is incomplete")
	}
	return ch, nil
}

// fetchOpenCodePackage resolves the signed npm tarball for a released version.
func fetchOpenCodePackage(ctx context.Context, client *http.Client, scope, version string) (openCodePackage, error) {
	var pkg openCodePackage
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	url := fmt.Sprintf(opencodeNPMRegistryURL, strings.ReplaceAll(scope, "/", "%2F"), version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return pkg, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return pkg, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return pkg, fmt.Errorf("OpenCode package %s@%s is not published (HTTP %d)", scope, version, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&pkg); err != nil {
		return pkg, fmt.Errorf("decode OpenCode package metadata: %w", err)
	}
	if pkg.Dist.Tarball == "" || pkg.Dist.Integrity == "" {
		return pkg, fmt.Errorf("OpenCode package %s@%s has no verified artifact", scope, version)
	}
	return pkg, nil
}

// verifyOpenCodeIntegrity checks the downloaded archive against the registry's
// published sha512 integrity, so a tampered or truncated download is rejected.
func verifyOpenCodeIntegrity(path, integrity string) error {
	const prefix = "sha512-"
	if !strings.HasPrefix(integrity, prefix) {
		return fmt.Errorf("unsupported OpenCode integrity format")
	}
	want, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(integrity, prefix))
	if err != nil {
		return fmt.Errorf("decode OpenCode integrity: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha512.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if got := hash.Sum(nil); hex.EncodeToString(got) != hex.EncodeToString(want) {
		return fmt.Errorf("OpenCode archive failed integrity verification")
	}
	return nil
}

// OpenCodeInstallScript is the official installer for the OpenCode 1 channel,
// kept for reference: opencode.ai/install deliberately refuses OpenCode 2.
const OpenCodeInstallScript = "https://opencode.ai/install"

// InstallOpenCodeBinary installs the newest OpenCode CLI for use as a Cuan
// brain harness: the latest version, the host's own artifact, verified against
// the registry's published integrity before it replaces the current binary.
func InstallOpenCodeBinary(ctx context.Context, timeout time.Duration) (HarnessBinaryStatus, error) {
	home := ConfigHome()
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	target, ok := openCodeTargets[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return HarnessBinaryStatus{}, fmt.Errorf("OpenCode CLI is not published for %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	client := &http.Client{Timeout: 2 * time.Minute}
	channel, err := fetchOpenCodeChannel(ctx, client)
	if err != nil {
		return HarnessBinaryStatus{}, err
	}
	scope := channel.Metadata.Package + "-" + target
	pkg, err := fetchOpenCodePackage(ctx, client, scope, channel.Version)
	if err != nil {
		return HarnessBinaryStatus{}, err
	}

	workDir, err := os.MkdirTemp("", "cuan-opencode-*")
	if err != nil {
		return HarnessBinaryStatus{}, err
	}
	defer os.RemoveAll(workDir)

	archive := filepath.Join(workDir, "opencode.tgz")
	if err := downloadFile(ctx, client, pkg.Dist.Tarball, archive); err != nil {
		return HarnessBinaryStatus{}, err
	}
	if err := verifyOpenCodeIntegrity(archive, pkg.Dist.Integrity); err != nil {
		return HarnessBinaryStatus{}, err
	}

	extractDir := filepath.Join(workDir, "x")
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return HarnessBinaryStatus{}, err
	}
	if out, err := exec.CommandContext(ctx, "tar", "-xzf", archive, "-C", extractDir).CombinedOutput(); err != nil {
		return HarnessBinaryStatus{}, fmt.Errorf("extract OpenCode archive: %w: %s", err, tailOutput(out, 300))
	}
	binary, err := findOpenCodeBinary(extractDir)
	if err != nil {
		return HarnessBinaryStatus{}, err
	}

	binDir := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return HarnessBinaryStatus{}, err
	}
	destination := filepath.Join(binDir, HarnessOpenCode)
	if err := installOpenCodeBinaryFile(binary, destination); err != nil {
		return HarnessBinaryStatus{}, err
	}

	status := DefaultBinaryManager().DetectHarness(HarnessOpenCode)
	if !status.Installed {
		return status, fmt.Errorf("OpenCode %s installed but no executable was found in %s", channel.Version, binDir)
	}
	return status, nil
}

// installOpenCodeBinaryFile replaces the CLI atomically so a running terminal
// never sees a half-written binary.
func installOpenCodeBinaryFile(source, destination string) error {
	staged := destination + ".new"
	if err := copyExecutable(source, staged); err != nil {
		return err
	}
	if err := os.Rename(staged, destination); err != nil {
		_ = os.Remove(staged)
		return err
	}
	return nil
}

func copyExecutable(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func findOpenCodeBinary(root string) (string, error) {
	var found string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if info.Mode()&0111 != 0 && filepath.Base(path) == HarnessOpenCode {
			found = path
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("OpenCode archive did not contain an executable named %s", HarnessOpenCode)
	}
	return found, nil
}

func downloadFile(ctx context.Context, client *http.Client, url, destination string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download OpenCode archive: HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(destination)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func tailOutput(out []byte, limit int) string {
	text := strings.TrimSpace(string(out))
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}
