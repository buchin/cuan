package taskprocess

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const GoBuildGateDirEnv = "CUAN_GO_BUILD_GATE_DIR"

// WithGoBuildGate uses the native host's shared Go slot when configured. Use
// the supervisor's own configuration and preserve the child's toolchain PATH.
func WithGoBuildGate(env []string) []string {
	dir := os.Getenv(GoBuildGateDirEnv)
	if !filepath.IsAbs(dir) {
		return env
	}
	for i := len(env) - 1; i >= 0; i-- {
		if path, ok := strings.CutPrefix(env[i], "PATH="); ok {
			if path == dir || strings.HasPrefix(path, dir+string(os.PathListSeparator)) {
				return env
			}
			return append(env, "PATH="+dir+string(os.PathListSeparator)+path)
		}
	}
	return append(env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TryGoBuildGate keeps discretionary maintenance out of an active build.
func TryGoBuildGate() (*os.File, error) {
	dir := os.Getenv(GoBuildGateDirEnv)
	if !filepath.IsAbs(dir) {
		return nil, nil
	}
	path := filepath.Join(dir, "build.lock")
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
