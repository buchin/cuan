package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// verifyGoTestOnlyChanges handles diffs that only add, modify, or delete Go
// *_test.go files. Production code, modules, and build config are untouched,
// so running `go test -count=1` on the affected packages verifies the change
// authentically without blocking on unrelated pre-existing failures elsewhere.
func verifyGoTestOnlyChanges(ctx context.Context, root, branch string) *verificationResult {
	if root == "" || branch == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return nil
	}
	base := resolveWorkspaceComparisonCommit(ctx, root, branch)
	if base == "" {
		return nil
	}
	paths := map[string]bool{}
	for _, args := range [][]string{
		{"diff", "--no-renames", "--name-only", "-z", base, "--"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		output, err := cmd.Output()
		if err != nil || len(output) > 65536 {
			return nil
		}
		for _, name := range strings.Split(string(output), "\x00") {
			if name != "" {
				paths[name] = true
			}
		}
	}
	if len(paths) == 0 || len(paths) > 100 {
		return nil
	}

	pkgSet := map[string]bool{}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = filepath.Clean(root)
	}
	for name := range paths {
		if !strings.HasSuffix(name, "_test.go") {
			return nil
		}
		fullPath := filepath.Join(root, name)
		info, lstatErr := os.Lstat(fullPath)
		if lstatErr == nil {
			if !info.Mode().IsRegular() {
				return nil
			}
			resolved, evalErr := filepath.EvalSymlinks(fullPath)
			if evalErr != nil {
				return nil
			}
			rel, relErr := filepath.Rel(realRoot, resolved)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil
			}
		} else if !os.IsNotExist(lstatErr) {
			return nil
		}
		dir := filepath.ToSlash(filepath.Clean(filepath.Dir(name)))
		if dir == "." {
			pkgSet["."] = true
		} else {
			pkgSet["./"+dir] = true
		}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for pkg := range pkgSet {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	args := append([]string{"test", "-count=1"}, pkgs...)
	env := projectVerifierBuildEnvironment(ctx)
	res := runProjectVerifierCommandEnvironment(ctx, root, env, "go", args...)
	if res.Passed {
		res.Summary = fmt.Sprintf(
			"Go test-only diff verified (%d file(s), %d package(s)): %s",
			len(paths), len(pkgs), res.Summary,
		)
	}
	return &res
}
