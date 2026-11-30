package git

import "strings"

// IsLocalRepositoryURL reports whether a repository URL points at an archive
// extracted on disk (file://...) rather than a hosted Git remote. Local
// repositories have no GitHub owner/name, so remote clone, fetch and push
// operations do not apply to them.
func IsLocalRepositoryURL(repoURL string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(repoURL)), "file://")
}
