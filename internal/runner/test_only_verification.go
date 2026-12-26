package runner

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// extractScopedGoTestNames parses a Go *_test.go file using the standard AST
// parser and returns top-level Test* function names when the file only defines
// self-contained Test* / Benchmark* / Example* / Fuzz* functions. If the file
// cannot be parsed, defines TestMain, init, or shared helpers that could affect
// other test files in the same package, ok is false so verification falls back
// to running the full package.
func extractScopedGoTestNames(path string) (names []string, ok bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, false
	}
	for _, decl := range file.Decls {
		fn, isFn := decl.(*ast.FuncDecl)
		if !isFn {
			// Package-level var/const/type declarations could be shared across files.
			// Allow only import specs.
			if gd, isGen := decl.(*ast.GenDecl); isGen && gd.Tok == token.IMPORT {
				continue
			}
			return nil, false
		}
		if fn.Recv != nil {
			return nil, false
		}
		name := fn.Name.Name
		if name == "TestMain" || name == "init" {
			return nil, false
		}
		if strings.HasPrefix(name, "Test") && len(name) > len("Test") {
			names = append(names, name)
			continue
		}
		if strings.HasPrefix(name, "Benchmark") || strings.HasPrefix(name, "Example") || strings.HasPrefix(name, "Fuzz") {
			continue
		}
		// Helper function that might be called from other test files in the package.
		return nil, false
	}
	if len(names) == 0 {
		return nil, false
	}
	return names, true
}

// verifyGoTestOnlyChanges handles diffs that only add, modify, or delete Go
// *_test.go files. Production code, modules, and build config are untouched,
// so running `go test -count=1` on the affected packages (and only the parsed
// Test* functions when changed files are self-contained) verifies the change
// authentically without waiting on or breaking on unrelated pre-existing tests.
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

	type pkgInfo struct {
		fallbackFull bool
		testNames    map[string]bool
	}
	pkgMap := map[string]*pkgInfo{}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = filepath.Clean(root)
	}
	for name := range paths {
		if !strings.HasSuffix(name, "_test.go") {
			return nil
		}
		dir := filepath.ToSlash(filepath.Clean(filepath.Dir(name)))
		pkg := "."
		if dir != "." {
			pkg = "./" + dir
		}
		pi, exists := pkgMap[pkg]
		if !exists {
			pi = &pkgInfo{testNames: map[string]bool{}}
			pkgMap[pkg] = pi
		}
		fullPath := filepath.Join(root, name)
		info, lstatErr := os.Lstat(fullPath)
		if os.IsNotExist(lstatErr) {
			pi.fallbackFull = true
			continue
		}
		if lstatErr != nil || !info.Mode().IsRegular() {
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
		names, ok := extractScopedGoTestNames(fullPath)
		if !ok {
			pi.fallbackFull = true
			continue
		}
		for _, n := range names {
			pi.testNames[n] = true
		}
	}

	pkgs := make([]string, 0, len(pkgMap))
	for pkg := range pkgMap {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	env := projectVerifierBuildEnvironment(ctx)
	var summaries []string
	for _, pkg := range pkgs {
		pi := pkgMap[pkg]
		var args []string
		if !pi.fallbackFull && len(pi.testNames) > 0 {
			sortedNames := make([]string, 0, len(pi.testNames))
			for n := range pi.testNames {
				sortedNames = append(sortedNames, n)
			}
			sort.Strings(sortedNames)
			args = []string{"test", "-count=1", "-run", "^(" + strings.Join(sortedNames, "|") + ")$", pkg}
		} else {
			args = []string{"test", "-count=1", pkg}
		}
		res := runProjectVerifierCommandEnvironment(ctx, root, env, "go", args...)
		if !res.Passed {
			return &res
		}
		summaries = append(summaries, res.Summary)
	}
	return &verificationResult{
		Passed: true,
		Summary: fmt.Sprintf(
			"Project verification: go test -count=1 (scoped %d file(s), %d package(s)) (exit 0)\n%s",
			len(paths), len(pkgs), strings.Join(summaries, "\n"),
		),
	}
}
