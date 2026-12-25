package runner

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	lowMemoryGoGuardrailThresholdBytes = 8 * 1024 * 1024 * 1024 // 8 GiB host RAM
	lowMemoryGoGOMEMLIMIT              = "1536MiB"
)

func hostMemTotalBytes(meminfoPath string) uint64 {
	f, err := os.Open(meminfoPath)
	if err != nil {
		return 0
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// applyGoMemoryGuardrails bounds Go compiler/vet/test parallelism on low-memory
// hosts so parallel compile workers do not thrash the worker cgroup.
func applyGoMemoryGuardrails(env map[string]string, memTotalBytes uint64) {
	if memTotalBytes == 0 || memTotalBytes > lowMemoryGoGuardrailThresholdBytes {
		return
	}
	if env["GOMAXPROCS"] == "" {
		env["GOMAXPROCS"] = "1"
	}
	if env["GOMEMLIMIT"] == "" {
		env["GOMEMLIMIT"] = lowMemoryGoGOMEMLIMIT
	}
}

// AI profiles own authentication, not compiler state. Keep Go caches stable
// across an owner's brain failovers without sharing another owner's modules or
// importing the host's Go configuration/credentials. Go verifies/downloads the
// toolchain declared by the repository through its normal toolchain mechanism.
func managedGoBuildEnvironment(root, base, owner string) (map[string]string, error) {
	if base == "" || owner == "" {
		return nil, nil
	}
	hasGo := false
	for _, name := range []string{"go.mod", "go.work"} {
		if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			hasGo = true
		}
	}
	if !hasGo {
		return nil, nil
	}
	directory, err := managedOwnerCacheDirectory(base, owner, []string{".", "go", "go/pkg", "go/pkg/mod", "go/pkg/sumdb", "go-build"})
	if err != nil {
		return nil, err
	}
	env := map[string]string{"GOPATH": filepath.Join(directory, "go"), "GOMODCACHE": filepath.Join(directory, "go", "pkg", "mod"), "GOCACHE": filepath.Join(directory, "go-build"), "GOENV": "off", "GOTOOLCHAIN": "auto", "GOFLAGS": "-trimpath"}
	applyGoMemoryGuardrails(env, hostMemTotalBytes("/proc/meminfo"))
	return env, nil
}

func managedOwnerCacheDirectory(base, owner string, relativePaths []string) (string, error) {
	absolute, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return "", fmt.Errorf("prepare managed build cache: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(owner))
	directory := filepath.Join(canonical, fmt.Sprintf("%x", digest))
	for _, relative := range relativePaths {
		path := filepath.Join(directory, relative)
		if err = os.MkdirAll(path, 0700); err != nil {
			return "", fmt.Errorf("prepare managed build cache: %w", err)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return "", fmt.Errorf("managed build cache must not use shared directory links")
		}
	}
	return directory, nil
}

func managedNPMBuildEnvironment(root, base, owner string) (map[string]string, error) {
	if base == "" || owner == "" {
		return nil, nil
	}
	found := false
	for _, name := range []string{"package.json", "web/package.json"} {
		if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	directory, err := managedOwnerCacheDirectory(base, owner, []string{".", "npm-cache"})
	if err != nil {
		return nil, err
	}
	return map[string]string{"NPM_CONFIG_CACHE": filepath.Join(directory, "npm-cache")}, nil
}
