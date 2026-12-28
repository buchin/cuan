package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDependencyReuseLockfileWarmAndInvalidation(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()

	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0700); err != nil {
			t.Fatal(err)
		}
	}

	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	write(filepath.Join(root, "package.json"), `{"name":"fixture","version":"1.0.0"}`)
	initialLock := `{"name":"fixture","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	write(filepath.Join(root, "package-lock.json"), initialLock)
	write(filepath.Join(root, ".gitignore"), "node_modules/\n")

	// Mock npm installer that records how many times it was invoked
	installerCounter := filepath.Join(bin, "installer-calls")
	npmScript := `#!/bin/sh
count=0
if [ -f "` + installerCounter + `" ]; then
  count=$(cat "` + installerCounter + `")
fi
count=$((count + 1))
echo "$count" > "` + installerCounter + `"
mkdir -p node_modules/fixture-pkg
echo 'installed' > node_modules/fixture-pkg/content.txt
`
	write(filepath.Join(bin, "npm"), npmScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	readCalls := func() string {
		data, err := os.ReadFile(installerCounter)
		if err != nil {
			return "0"
		}
		return strings.TrimSpace(string(data))
	}

	// 1. Initial cold run: npm ci should be executed
	if err := prepareInspectionDependencies(context.Background(), root); err != nil {
		t.Fatalf("initial cold prepare failed: %v", err)
	}
	if readCalls() != "1" {
		t.Fatalf("expected 1 installer call, got %s", readCalls())
	}
	fingerprintPath := filepath.Join(root, "node_modules", dependencyLockFingerprintFilename)
	fingerprint, err := os.ReadFile(fingerprintPath)
	if err != nil || string(fingerprint) == "" {
		t.Fatalf("expected fingerprint to be recorded, err: %v", err)
	}

	// 2. Warm run with identical lockfile: npm ci should NOT be executed
	if err := prepareInspectionDependencies(context.Background(), root); err != nil {
		t.Fatalf("warm prepare failed: %v", err)
	}
	if readCalls() != "1" {
		t.Fatalf("expected installer NOT to run on warm reuse, calls: %s", readCalls())
	}

	// 3. Changed lockfile: invalidation triggers fresh npm ci
	changedLock := `{"name":"fixture","version":"1.0.1","lockfileVersion":3,"packages":{"node_modules/example":{"resolved":"https://registry.npmjs.org/example/-/example-1.0.0.tgz"}}}`
	write(filepath.Join(root, "package-lock.json"), changedLock)

	if err := prepareInspectionDependencies(context.Background(), root); err != nil {
		t.Fatalf("invalidation prepare failed: %v", err)
	}
	if readCalls() != "2" {
		t.Fatalf("expected installer to run after lockfile change, calls: %s", readCalls())
	}
	newFingerprint, err := os.ReadFile(fingerprintPath)
	if err != nil || string(newFingerprint) == string(fingerprint) {
		t.Fatalf("expected fingerprint to update after lockfile change")
	}

	// 4. Missing fingerprint: invalidation triggers fresh npm ci
	_ = os.Remove(fingerprintPath)
	if err := prepareInspectionDependencies(context.Background(), root); err != nil {
		t.Fatalf("prepare failed after fingerprint removal: %v", err)
	}
	if readCalls() != "3" {
		t.Fatalf("expected installer to run when fingerprint is missing, calls: %s", readCalls())
	}
}

func TestDependencyReuseBetweenDevAndVerifierSnapshots(t *testing.T) {
	devWorkspace := t.TempDir()
	verifierSnapshot := t.TempDir()
	bin := t.TempDir()

	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0700); err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{devWorkspace, verifierSnapshot} {
		if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}

	lockContent := `{"name":"reuse-fixture","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	write(filepath.Join(devWorkspace, "web", "package.json"), `{"name":"web","version":"1.0.0"}`)
	write(filepath.Join(devWorkspace, "web", "package-lock.json"), lockContent)
	write(filepath.Join(devWorkspace, "web", ".gitignore"), "node_modules/\n")

	write(filepath.Join(verifierSnapshot, "web", "package.json"), `{"name":"web","version":"1.0.0"}`)
	write(filepath.Join(verifierSnapshot, "web", "package-lock.json"), lockContent)
	write(filepath.Join(verifierSnapshot, "web", ".gitignore"), "node_modules/\n")

	installerCounter := filepath.Join(bin, "installer-calls")
	npmScript := `#!/bin/sh
count=0
if [ -f "` + installerCounter + `" ]; then
  count=$(cat "` + installerCounter + `")
fi
count=$((count + 1))
echo "$count" > "` + installerCounter + `"
mkdir -p node_modules/web-pkg
echo 'built' > node_modules/web-pkg/index.js
`
	write(filepath.Join(bin, "npm"), npmScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	readCalls := func() string {
		data, err := os.ReadFile(installerCounter)
		if err != nil {
			return "0"
		}
		return strings.TrimSpace(string(data))
	}

	// Step 1: Dev runs initial preparation
	if err := prepareInspectionDependencies(context.Background(), devWorkspace); err != nil {
		t.Fatalf("dev prepare failed: %v", err)
	}
	if readCalls() != "1" {
		t.Fatalf("expected 1 installer call in dev, got %s", readCalls())
	}

	// Step 2: Seed warm dependencies from dev to verifier snapshot
	seedWarmDependencies(devWorkspace, verifierSnapshot)

	// Verify target now has warm node_modules
	targetPkg := filepath.Join(verifierSnapshot, "web", "node_modules", "web-pkg", "index.js")
	data, err := os.ReadFile(targetPkg)
	if err != nil || strings.TrimSpace(string(data)) != "built" {
		t.Fatalf("expected seeded file in verifier snapshot, err: %v", err)
	}

	// Verify isolation: verifier node_modules must be a real directory, NOT a symlink
	vInfo, err := os.Lstat(filepath.Join(verifierSnapshot, "web", "node_modules"))
	if err != nil || !vInfo.IsDir() || vInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("verifier node_modules must be an independent directory, not a symlink")
	}

	// Verify independent inodes: seeded files must not be hardlinked to dev workspace
	devFile := filepath.Join(devWorkspace, "web", "node_modules", "web-pkg", "index.js")
	devStat, err := os.Stat(devFile)
	if err != nil {
		t.Fatal(err)
	}
	targetStat, err := os.Stat(targetPkg)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(devStat, targetStat) {
		t.Fatalf("expected independent files with distinct inodes, but os.SameFile was true (shared hardlink)")
	}

	// Step 3: Verifier runs prepareInspectionDependencies
	// Installer should NOT run because dependencies were warm-seeded and match the lockfile!
	if err := prepareInspectionDependencies(context.Background(), verifierSnapshot); err != nil {
		t.Fatalf("verifier prepare failed: %v", err)
	}
	if readCalls() != "1" {
		t.Fatalf("expected verifier to reuse warm dependencies without running installer, calls: %s", readCalls())
	}
}

func TestDependencyReuseInvalidationAcrossDevAndVerifier(t *testing.T) {
	devWorkspace := t.TempDir()
	verifierSnapshot := t.TempDir()
	bin := t.TempDir()

	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0700); err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{devWorkspace, verifierSnapshot} {
		if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}

	devLock := `{"name":"dev-lock","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	verifierLock := `{"name":"verifier-lock","version":"2.0.0","lockfileVersion":3,"packages":{}}`

	write(filepath.Join(devWorkspace, "package.json"), `{"name":"root","version":"1.0.0"}`)
	write(filepath.Join(devWorkspace, "package-lock.json"), devLock)
	write(filepath.Join(devWorkspace, ".gitignore"), "node_modules/\n")

	write(filepath.Join(verifierSnapshot, "package.json"), `{"name":"root","version":"2.0.0"}`)
	write(filepath.Join(verifierSnapshot, "package-lock.json"), verifierLock)
	write(filepath.Join(verifierSnapshot, ".gitignore"), "node_modules/\n")

	installerCounter := filepath.Join(bin, "installer-calls")
	npmScript := `#!/bin/sh
count=0
if [ -f "` + installerCounter + `" ]; then
  count=$(cat "` + installerCounter + `")
fi
count=$((count + 1))
echo "$count" > "` + installerCounter + `"
mkdir -p node_modules/installed-pkg
echo "$count" > node_modules/installed-pkg/version.txt
`
	write(filepath.Join(bin, "npm"), npmScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Dev runs preparation
	if err := prepareInspectionDependencies(context.Background(), devWorkspace); err != nil {
		t.Fatalf("dev prepare failed: %v", err)
	}

	// Attempt to seed warm dependencies from dev to verifier with MISMATCHED lockfile
	seedWarmDependencies(devWorkspace, verifierSnapshot)

	// Verifier node_modules must NOT have been seeded because lockfiles differed
	if _, err := os.Stat(filepath.Join(verifierSnapshot, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("expected verifier node_modules NOT to be seeded when lockfile changed")
	}

	// Verifier prepare should execute installer afresh
	if err := prepareInspectionDependencies(context.Background(), verifierSnapshot); err != nil {
		t.Fatalf("verifier prepare failed: %v", err)
	}

	vData, err := os.ReadFile(filepath.Join(verifierSnapshot, "node_modules", "installed-pkg", "version.txt"))
	if err != nil || strings.TrimSpace(string(vData)) != "2" {
		t.Fatalf("expected verifier to run installer call 2, got %s", string(vData))
	}
}

func TestDependencyReuseIsolationRejectsSymlinks(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()

	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0700); err != nil {
			t.Fatal(err)
		}
	}

	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}

	lock := `{"name":"symlink-test","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	write(filepath.Join(root, "package.json"), `{"name":"symlink-test","version":"1.0.0"}`)
	write(filepath.Join(root, "package-lock.json"), lock)
	write(filepath.Join(root, ".gitignore"), "node_modules/\n")

	// Symlink node_modules to external dir
	if err := os.Symlink(other, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}

	err := prepareInspectionDependencies(context.Background(), root)
	if err == nil || !strings.Contains(err.Error(), "must not use shared links") {
		t.Fatalf("expected shared links rejection error, got: %v", err)
	}
}

func TestDependencyReuseIsolationTargetModificationDoesNotAffectSource(t *testing.T) {
	devWorkspace := t.TempDir()
	verifierSnapshot := t.TempDir()

	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{devWorkspace, verifierSnapshot} {
		if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}

	lockContent := `{"name":"isolation-fixture","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	manifestContent := `{"name":"root","version":"1.0.0"}`
	write(filepath.Join(devWorkspace, "package.json"), manifestContent)
	write(filepath.Join(devWorkspace, "package-lock.json"), lockContent)
	write(filepath.Join(devWorkspace, ".gitignore"), "node_modules/\n")

	write(filepath.Join(verifierSnapshot, "package.json"), manifestContent)
	write(filepath.Join(verifierSnapshot, "package-lock.json"), lockContent)
	write(filepath.Join(verifierSnapshot, ".gitignore"), "node_modules/\n")

	// Set up source node_modules in devWorkspace with a fingerprint
	digest := dependencyLockFingerprint([]byte(manifestContent), []byte(lockContent))
	write(filepath.Join(devWorkspace, "node_modules", dependencyLockFingerprintFilename), digest)
	devOriginalContent := "original dev package content"
	write(filepath.Join(devWorkspace, "node_modules", "pkg", "index.js"), devOriginalContent)
	write(filepath.Join(devWorkspace, "node_modules", "pkg", "data.json"), `{"version": 1}`)
	write(filepath.Join(devWorkspace, "node_modules", "pkg", "extra.txt"), "extra file in dev")

	// Seed dependencies from dev to verifier snapshot
	seedWarmDependencies(devWorkspace, verifierSnapshot)

	targetFile := filepath.Join(verifierSnapshot, "node_modules", "pkg", "index.js")
	targetData, err := os.ReadFile(targetFile)
	if err != nil || string(targetData) != devOriginalContent {
		t.Fatalf("expected seeded file in target, got %q (err: %v)", string(targetData), err)
	}

	// Verify that the files do not share the same inode (no hardlink)
	devStat, err := os.Stat(filepath.Join(devWorkspace, "node_modules", "pkg", "index.js"))
	if err != nil {
		t.Fatal(err)
	}
	targetStat, err := os.Stat(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(devStat, targetStat) {
		t.Fatalf("files must not share the same inode (os.SameFile is true)")
	}

	// Now mutate the target workspace as an independent verifier might do:
	// 1. Overwrite index.js
	if err := os.WriteFile(targetFile, []byte("mutated by verifier session"), 0600); err != nil {
		t.Fatal(err)
	}
	// 2. Overwrite data.json
	if err := os.WriteFile(filepath.Join(verifierSnapshot, "node_modules", "pkg", "data.json"), []byte(`{"version": 2, "corrupted": true}`), 0600); err != nil {
		t.Fatal(err)
	}
	// 3. Delete extra.txt in verifier
	if err := os.Remove(filepath.Join(verifierSnapshot, "node_modules", "pkg", "extra.txt")); err != nil {
		t.Fatal(err)
	}
	// 4. Add new file in verifier
	if err := os.WriteFile(filepath.Join(verifierSnapshot, "node_modules", "pkg", "verifier_created.txt"), []byte("verifier only"), 0600); err != nil {
		t.Fatal(err)
	}

	// Verify devWorkspace remains completely pristine and unmodified
	devData, err := os.ReadFile(filepath.Join(devWorkspace, "node_modules", "pkg", "index.js"))
	if err != nil || string(devData) != devOriginalContent {
		t.Fatalf("dev workspace index.js was affected by target mutation! got %q, expected %q", string(devData), devOriginalContent)
	}

	devJson, err := os.ReadFile(filepath.Join(devWorkspace, "node_modules", "pkg", "data.json"))
	if err != nil || string(devJson) != `{"version": 1}` {
		t.Fatalf("dev workspace data.json was affected by target mutation! got %q", string(devJson))
	}

	devExtra, err := os.ReadFile(filepath.Join(devWorkspace, "node_modules", "pkg", "extra.txt"))
	if err != nil || string(devExtra) != "extra file in dev" {
		t.Fatalf("dev workspace extra.txt was affected by target deletion! err: %v", err)
	}

	if _, err := os.Stat(filepath.Join(devWorkspace, "node_modules", "pkg", "verifier_created.txt")); !os.IsNotExist(err) {
		t.Fatalf("verifier-created file leaked into dev workspace!")
	}
}

func TestSeedMustNotMutateDeveloper(t *testing.T) {
	TestDependencyReuseIsolationTargetModificationDoesNotAffectSource(t)
}

func TestWarmMustRetainIgnoredOutputGuard(t *testing.T) {
	dir := t.TempDir()
	// Init git repo WITHOUT .gitignore
	cmd := exec.Command("git", "init", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	lockContent := `{"name":"counterexample","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	manifestContent := `{"name":"counterexample","version":"1.0.0"}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(manifestContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(lockContent), 0600); err != nil {
		t.Fatal(err)
	}

	// Create node_modules with warm fingerprint
	digest := dependencyLockFingerprint([]byte(manifestContent), []byte(lockContent))
	modDir := filepath.Join(dir, "node_modules")
	if err := os.MkdirAll(modDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, dependencyLockFingerprintFilename), []byte(digest), 0600); err != nil {
		t.Fatal(err)
	}

	// node_modules is NOT ignored by git!
	err := prepareInspectionDependencies(context.Background(), dir)
	if err == nil {
		t.Fatalf("FAIL: expected error because node_modules is not ignored by git, but got nil (guard bypassed by warm check)")
	}

	// Also verify seedWarmDependencies will not seed when target does not ignore node_modules
	devDir := t.TempDir()
	if out, err := exec.Command("git", "init", devDir).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := os.WriteFile(filepath.Join(devDir, "package.json"), []byte(manifestContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "package-lock.json"), []byte(lockContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, ".gitignore"), []byte("node_modules/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	devModDir := filepath.Join(devDir, "node_modules")
	if err := os.MkdirAll(devModDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devModDir, dependencyLockFingerprintFilename), []byte(digest), 0600); err != nil {
		t.Fatal(err)
	}

	targetNoIgnore := t.TempDir()
	if out, err := exec.Command("git", "init", targetNoIgnore).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := os.WriteFile(filepath.Join(targetNoIgnore, "package.json"), []byte(manifestContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetNoIgnore, "package-lock.json"), []byte(lockContent), 0600); err != nil {
		t.Fatal(err)
	}
	// targetNoIgnore has NO .gitignore
	seedWarmDependencies(devDir, targetNoIgnore)
	if _, err := os.Stat(filepath.Join(targetNoIgnore, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("expected node_modules NOT to be seeded when target repository does not ignore node_modules in git")
	}
}

func TestWarmMustValidateChangedManifest(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\n"), 0600); err != nil {
		t.Fatal(err)
	}

	lockContent := `{"name":"counterexample","version":"1.0.0","lockfileVersion":3,"packages":{}}`
	// Manifest has a dependency not in lockfile packages
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"counterexample","version":"1.0.0","dependencies":{"foo":"1.0.0"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(lockContent), 0600); err != nil {
		t.Fatal(err)
	}

	// Warm fingerprint saved only from lockContent or older manifest
	digest := dependencyLockFingerprint([]byte(lockContent))
	modDir := filepath.Join(dir, "node_modules")
	if err := os.MkdirAll(modDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, dependencyLockFingerprintFilename), []byte(digest), 0600); err != nil {
		t.Fatal(err)
	}

	// Manifest has "foo":"1.0.0" which is not reflected in fingerprint
	err := prepareInspectionDependencies(context.Background(), dir)
	if err == nil {
		t.Fatalf("FAIL: expected invalidation because package.json dependencies changed relative to lockfile/fingerprint, but got nil")
	}
}

func TestPrepareInspectionDependenciesReusesSharedWarmNodeModulesAcrossWorkspaces(t *testing.T) {
	bin := t.TempDir()
	callsFile := filepath.Join(bin, "calls.txt")
	fakeNPM := filepath.Join(bin, "npm")
	script := "#!/bin/sh\necho x >> " + callsFile + "\nmkdir -p node_modules/example\necho 'ok' > node_modules/example/index.js\n"
	if err := os.WriteFile(fakeNPM, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	cacheBase := t.TempDir()
	managedCache := filepath.Join(cacheBase, "npm-cache")

	initWorkspace := func() string {
		ws := t.TempDir()
		if out, err := exec.Command("git", "init", ws).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("node_modules/\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name":"fixture","version":"1.0.0"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "package-lock.json"), []byte(`{"name":"fixture","version":"1.0.0","lockfileVersion":3,"packages":{"node_modules/example":{"resolved":"https://registry.npmjs.org/example/-/example-1.0.0.tgz"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		return ws
	}

	ws1 := initWorkspace()
	if err := prepareInspectionDependencies(context.Background(), ws1, managedCache); err != nil {
		t.Fatalf("first workspace prepare failed: %v", err)
	}

	ws2 := initWorkspace()
	if err := prepareInspectionDependencies(context.Background(), ws2, managedCache); err != nil {
		t.Fatalf("second workspace prepare failed: %v", err)
	}

	data, err := os.ReadFile(callsFile)
	if err != nil {
		t.Fatal(err)
	}
	if calls := len(strings.Fields(string(data))); calls != 1 {
		t.Fatalf("expected second fresh workspace to reuse shared warm node_modules without running npm ci, got %d npm calls", calls)
	}
	if _, err := os.Stat(filepath.Join(ws2, "node_modules", "example", "index.js")); err != nil {
		t.Fatalf("expected seeded dependency file in second workspace: %v", err)
	}
}

func TestPruneWarmNodeModuleSnapshotsBoundsDiskUsage(t *testing.T) {
	warmBase := t.TempDir()
	now := time.Now()
	for idx, name := range []string{"fp-oldest", "fp-middle", "fp-newest"} {
		dir := filepath.Join(warmBase, name, "node_modules")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(time.Duration(idx) * time.Minute)
		if err := os.Chtimes(filepath.Join(warmBase, name), ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	pruneWarmNodeModuleSnapshots(warmBase, "fp-newest", 2)

	if _, err := os.Stat(filepath.Join(warmBase, "fp-oldest")); !os.IsNotExist(err) {
		t.Fatalf("expected oldest warm snapshot to be pruned, stat err=%v", err)
	}
	for _, kept := range []string{"fp-middle", "fp-newest"} {
		if _, err := os.Stat(filepath.Join(warmBase, kept)); err != nil {
			t.Fatalf("expected %s to be retained: %v", kept, err)
		}
	}
}

func TestSeedWarmViteBuildCopiesIgnoredManifest(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	if out, err := exec.Command("git", "init", target).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := os.WriteFile(filepath.Join(target, ".gitignore"), []byte("/public/build/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "public", "build", "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "public", "build", "manifest.json"), []byte(`{"resources/css/app.css":{"file":"assets/app.css"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "public", "build", "assets", "app.css"), []byte("body{}"), 0644); err != nil {
		t.Fatal(err)
	}
	seedWarmViteBuild(source, target)
	got, err := os.ReadFile(filepath.Join(target, "public", "build", "manifest.json"))
	if err != nil || !strings.Contains(string(got), "assets/app.css") {
		t.Fatalf("expected manifest.json copied into target, got=%q err=%v", string(got), err)
	}
	// Non-gitignored target must stay untouched.
	unignored := t.TempDir()
	if out, err := exec.Command("git", "init", unignored).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	seedWarmViteBuild(source, unignored)
	if _, err := os.Stat(filepath.Join(unignored, "public", "build", "manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("expected unignored target to be skipped, err=%v", err)
	}
}
