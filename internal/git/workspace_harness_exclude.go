package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// harnessWorkspaceFiles are the paths Cuan's own sandbox provisioning writes
// into a task workspace so an agent CLI can discover the cuan-inspect MCP
// server. They are platform plumbing, never part of the user's deliverable, and
// must not ride along with a task commit. Patterns are anchored at the
// repository root so deeper files with the same name stay committable.
var harnessWorkspaceFiles = []string{
	"/.agents/mcp_config.json",
	"/.gemini/config/mcp_config.json",
}

// excludeHarnessWorkspaceFiles registers Cuan's generated harness files in the
// repository-local exclude file. Unlike .gitignore this never reaches the client
// repository, and unlike a pathspec it also keeps `git status` clean so "clean
// tree" gates stay accurate. Tracked files are unaffected because git only
// applies excludes to paths it would otherwise add as new.
func (c *Client) excludeHarnessWorkspaceFiles(ctx context.Context, workspacePath string) error {
	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return fmt.Errorf("git rev-parse --absolute-git-dir: %w", err)
	}
	gitDir := strings.TrimSpace(string(out))
	if gitDir == "" {
		return fmt.Errorf("git rev-parse --absolute-git-dir returned no path")
	}
	excludePath := filepath.Join(gitDir, "info", "exclude")
	existing, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read git exclude: %w", err)
	}

	present := make(map[string]bool)
	for _, line := range strings.Split(string(existing), "\n") {
		present[strings.TrimSpace(line)] = true
	}
	var additions []string
	for _, pattern := range harnessWorkspaceFiles {
		if !present[pattern] {
			additions = append(additions, pattern)
		}
	}
	if len(additions) == 0 {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return fmt.Errorf("create git info directory: %w", err)
	}
	content := strings.Join(additions, "\n") + "\n"
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		content = "\n" + content
	}
	file, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open git exclude: %w", err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		return fmt.Errorf("write git exclude: %w", err)
	}
	return nil
}
