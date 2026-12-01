package project

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/git"
)

// isLocalRepositoryURL reports whether a project is backed by an archive
// extracted on disk (file://...) rather than a hosted Git remote. Local
// repositories have no GitHub owner/name, so remote clone, fetch and push
// operations do not apply to them.
func isLocalRepositoryURL(repoURL string) bool {
	return git.IsLocalRepositoryURL(repoURL)
}

var errLocalRepositoryMissing = errors.New("This project was created from an uploaded archive, but its files are missing. Re-upload the project archive to continue")

// verifyLocalRepository ensures an extracted archive still exists as a Git
// repository. The rest of the platform resolves project sources through Git,
// so a missing .git directory means task work cannot be prepared safely.
func verifyLocalRepository(localPath string) error {
	if strings.TrimSpace(localPath) == "" {
		return errLocalRepositoryMissing
	}
	info, err := os.Stat(filepath.Join(localPath, ".git"))
	if err != nil || !info.IsDir() {
		return errLocalRepositoryMissing
	}
	return nil
}
