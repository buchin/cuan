package runner

import (
	"fmt"
	"os"
	"path/filepath"
)

// operationalWorkingDir resolves the directory an ops or read-only attempt runs
// in. It must be a real directory the worker can enter: the provider CLI is
// started with this path as its working directory, and exec refuses to start
// when that directory is missing ("chdir ...: no such file or directory").
//
// A project without a repository (the OSS "default" project, or a project whose
// workspace was never provisioned) has an empty or not-yet-created local path.
// Falling back to a bare relative path left the attempt with a directory that
// does not exist, so the work failed before the agent could run. The directory
// is created here instead of being assumed.
//
// $HOME is deliberately not used. Ops work executes arbitrary host commands, and
// the service account's home holds provider credentials, CLI profiles and shell
// startup files. Handing that to a task would let unrelated work read or rewrite
// the runner's own login state. Operational work gets a dedicated workspace.
func operationalWorkingDir(projectsDir string, claim ClaimTaskResponse, projectID string) (string, error) {
	candidate := claim.WorkingDir
	if candidate == "" && projectID != "" {
		base := projectsDir
		if base == "" {
			base = filepath.Join("data", "projects")
		}
		candidate = filepath.Join(base, projectID)
	}
	if candidate == "" {
		base := projectsDir
		if base == "" {
			base = filepath.Join("data", "projects")
		}
		candidate = filepath.Join(base, ".ops-workspace")
	}

	clean := filepath.Clean(candidate)
	if info, err := os.Lstat(clean); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("operational workspace %q is not a usable directory", clean)
		}
		return clean, nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("operational workspace %q could not be inspected: %w", clean, err)
	}
	if err := os.MkdirAll(clean, 0700); err != nil {
		return "", fmt.Errorf("operational workspace %q could not be created: %w", clean, err)
	}
	return clean, nil
}
