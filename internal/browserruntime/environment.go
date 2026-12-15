// Package browserruntime discovers the browser installed by Cuan's runtime setup.
package browserruntime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
)

// InstalledEnvironment resolves browser paths from the service account before
// a private AI profile changes the child process's home directory.
func InstalledEnvironment() map[string]string {
	cli, err := exec.LookPath("cuan-browser")
	if err != nil {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(cli)
	if err != nil || filepath.Base(resolved) != "cli.js" {
		return nil
	}
	module := filepath.Dir(resolved)
	raw, err := os.ReadFile(filepath.Join(module, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &pkg) != nil || pkg.Name != "playwright-core" {
		return nil
	}
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		var err error
		cache, err = os.UserCacheDir()
		if err != nil {
			return nil
		}
	}
	return map[string]string{
		"PLAYWRIGHT_BROWSERS_PATH": filepath.Join(cache, "ms-playwright"),
		"CUAN_BROWSER_CLI":         cli,
		"CUAN_BROWSER_MODULE":      module,
	}
}
