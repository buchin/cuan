package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func initGoTestRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "math.go"), []byte("package pkg\n\nfunc Add(a, b int) int { return a + b }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("git", "init", "-b", "dev")
	run("git", "config", "user.email", "test@example.com")
	run("git", "config", "user.name", "Test")
	run("git", "add", ".")
	run("git", "commit", "-m", "init")
	return root
}

func TestVerifyGoTestOnlyChangesRunsScopedPackageTests(t *testing.T) {
	root := initGoTestRepo(t)
	testSrc := "package pkg\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(root, "pkg", "math_test.go"), []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	res := verifyGoTestOnlyChanges(context.Background(), root, "dev")
	if res == nil {
		t.Fatal("expected scoped Go test-only verification result, got nil")
	}
	if !res.Passed {
		t.Fatalf("expected pass, got error=%q summary=%q", res.Error, res.Summary)
	}
	if !strings.Contains(res.Summary, "Project verification: go test -count=1 (scoped") {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
	if !task.PassingProjectCheckSummary(res.Summary) {
		t.Fatalf("summary must satisfy task.PassingProjectCheckSummary: %q", res.Summary)
	}
}

func TestVerifyGoTestOnlyChangesFallsBackOnProductionEdit(t *testing.T) {
	root := initGoTestRepo(t)
	if err := os.WriteFile(filepath.Join(root, "pkg", "math_test.go"), []byte("package pkg\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "math.go"), []byte("package pkg\n\nfunc Add(a, b int) int { return a + b + 0 }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if res := verifyGoTestOnlyChanges(context.Background(), root, "dev"); res != nil {
		t.Fatalf("expected nil fallback for mixed production+test diff, got %+v", res)
	}
}

func TestVerifyGoTestOnlyChangesSkipsUnrelatedPreExistingFailureInSamePackage(t *testing.T) {
	root := initGoTestRepo(t)
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
		}
	}
	// Pre-existing failing test in another file of the same package.
	existing := "package pkg\n\nimport \"testing\"\n\nfunc TestPreExistingBroken(t *testing.T) { t.Fatal(\"pre-existing\") }\n"
	if err := os.WriteFile(filepath.Join(root, "pkg", "existing_test.go"), []byte(existing), 0644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", "pkg/existing_test.go")
	run("git", "commit", "-m", "add pre-existing broken test")

	// New self-contained test file in the same package.
	newTest := "package pkg\n\nimport \"testing\"\n\nfunc TestAddScoped(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(root, "pkg", "math_test.go"), []byte(newTest), 0644); err != nil {
		t.Fatal(err)
	}

	res := verifyGoTestOnlyChanges(context.Background(), root, "dev")
	if res == nil {
		t.Fatal("expected scoped Go test-only result, got nil")
	}
	if !res.Passed {
		t.Fatalf("expected AST-scoped verification to pass without running unrelated broken test, got error=%q summary=%q", res.Error, res.Summary)
	}
	if !strings.Contains(res.Summary, "TestAddScoped") {
		t.Fatalf("expected summary to include scoped test name, got %q", res.Summary)
	}
}

func TestVerifyGoTestOnlyChangesReportsFailingTest(t *testing.T) {
	root := initGoTestRepo(t)
	testSrc := "package pkg\n\nimport \"testing\"\n\nfunc TestAddFails(t *testing.T) { t.Fatal(\"boom\") }\n"
	if err := os.WriteFile(filepath.Join(root, "pkg", "math_test.go"), []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	res := verifyGoTestOnlyChanges(context.Background(), root, "dev")
	if res == nil {
		t.Fatal("expected scoped Go test-only result, got nil")
	}
	if res.Passed {
		t.Fatalf("expected failure for failing test, got %+v", res)
	}
}
