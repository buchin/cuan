package inspector

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// initializeProjectRepository turns an extracted archive directory into a real
// local Git repository with one initial commit. Zip-sourced projects advertise
// a file:// repository, and the rest of the platform resolves project sources
// through Git (task worktrees, execution base refresh, publication). Without a
// commit here, every task for the project fails with "Project repository is
// unavailable" or a misleading GitHub 404 for an owner named "zip".
func initializeProjectRepository(ctx context.Context, dir, archiveName string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("project directory is required")
	}
	gitBinary, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("git is required to prepare the project repository: %w", err)
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, gitBinary, append([]string{"-C", dir}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr != nil {
			return fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
		}
		return nil
	}
	// Re-initializing is safe: init on an existing repository only ensures the
	// branch, while a fresh extraction creates the repository.
	if err := run("init", "-b", "main"); err != nil {
		return err
	}
	if err := run("add", "-A"); err != nil {
		return err
	}
	message := "Initial import"
	if trimmed := strings.TrimSpace(archiveName); trimmed != "" {
		message = "Initial import from " + trimmed
	}
	return run("-c", "user.name=Cuan", "-c", "user.email=cuan@localhost", "commit", "--allow-empty", "-m", message)
}
