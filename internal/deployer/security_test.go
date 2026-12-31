package deployer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEnvAllowlist_NoParentSecretLeakage(t *testing.T) {
	const secretKey = "CUAN_TEST_PARENT_SECRET"
	const secretVal = "super-sensitive-do-not-leak-12345"
	t.Setenv(secretKey, secretVal)
	t.Setenv("OPENAI_API_KEY", "sk-parent-leak-test")
	t.Setenv("DATABASE_URL", "postgres://parent:secret@localhost/cuan")

	tmpDir := t.TempDir()
	appDir := filepath.Join(tmpDir, "dep_env_test", "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatalf("mkdir appDir: %v", err)
	}

	env := buildDeploymentEnv(appDir, 9123, map[string]interface{}{
		"APP_ENV":     "production",
		"CUSTOM_FLAG": "enabled",
		"LD_PRELOAD":  "/evil/lib.so",
		"BASH_ENV":    "/evil/startup.sh",
		"BAD;KEY":     "injected",
		"PORT":        "1",
		"HOST":        "0.0.0.0",
		"CUAN_PORT":   "2",
	})

	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		envMap[k] = v
	}

	for _, leaked := range []string{secretKey, "OPENAI_API_KEY", "DATABASE_URL", "LD_PRELOAD", "BASH_ENV", "BAD;KEY"} {
		if _, found := envMap[leaked]; found {
			t.Errorf("environment variable %q must not be present in deployment env", leaked)
		}
	}

	if envMap["APP_ENV"] != "production" || envMap["CUSTOM_FLAG"] != "enabled" {
		t.Errorf("expected app-specific env vars to be preserved, got %+v", envMap)
	}
	if envMap["PORT"] != "9123" || envMap["CUAN_PORT"] != "9123" || envMap["HOST"] != "127.0.0.1" {
		t.Errorf("expected runtime binding vars to stay controlled by deployer, got PORT=%q CUAN_PORT=%q HOST=%q",
			envMap["PORT"], envMap["CUAN_PORT"], envMap["HOST"])
	}

	wantHome := filepath.Join(tmpDir, "dep_env_test", "home")
	wantTmp := filepath.Join(tmpDir, "dep_env_test", "tmp")
	if envMap["HOME"] != wantHome || envMap["TMPDIR"] != wantTmp {
		t.Errorf("expected isolated HOME=%q TMPDIR=%q, got HOME=%q TMPDIR=%q",
			wantHome, wantTmp, envMap["HOME"], envMap["TMPDIR"])
	}
}

func TestLocalCommandExecutor_NoParentSecretLeakage(t *testing.T) {
	const secretKey = "CUAN_TEST_EXECUTOR_SECRET"
	t.Setenv(secretKey, "executor-secret-value")

	dir := t.TempDir()
	executor := NewLocalCommandExecutor()
	var stdout, stderr bytes.Buffer

	err := executor.Execute(context.Background(), dir, []string{"APP_TOKEN=allowed"}, &stdout, &stderr, "env")
	if err != nil {
		t.Fatalf("execute env: %v (stderr: %s)", err, stderr.String())
	}

	out := stdout.String()
	if strings.Contains(out, secretKey) || strings.Contains(out, "executor-secret-value") {
		t.Errorf("parent secret leaked into LocalCommandExecutor child env:\n%s", out)
	}
	if !strings.Contains(out, "APP_TOKEN=allowed") {
		t.Errorf("expected explicit APP_TOKEN in child env:\n%s", out)
	}
}

func TestDefaultProcessLauncher_NoParentSecretLeakage(t *testing.T) {
	const secretKey = "CUAN_TEST_LAUNCHER_SECRET"
	t.Setenv(secretKey, "launcher-secret-value")

	dir := t.TempDir()
	launcher := &DefaultProcessLauncher{}
	var stdout, stderr bytes.Buffer

	cmd, pid, err := launcher.Start(context.Background(), dir, []string{"SUPERVISED_VAR=ok"}, &stdout, &stderr, "env")
	if err != nil {
		t.Fatalf("launcher start: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("expected positive pid, got %d", pid)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait env: %v (stderr: %s)", err, stderr.String())
	}

	out := stdout.String()
	if strings.Contains(out, secretKey) || strings.Contains(out, "launcher-secret-value") {
		t.Errorf("parent secret leaked into DefaultProcessLauncher child env:\n%s", out)
	}
	if !strings.Contains(out, "SUPERVISED_VAR=ok") {
		t.Errorf("expected explicit SUPERVISED_VAR in child env:\n%s", out)
	}
}

func TestLocalDriver_RuntimeCustomStartScript_FailClosed(t *testing.T) {
	tmpDir := t.TempDir()
	storage, err := NewStorageEngine(filepath.Join(tmpDir, "deployments"))
	if err != nil {
		t.Fatalf("storage engine: %v", err)
	}
	store := NewMemoryStore()
	driver := NewLocalDriverWithRouter(storage, store, NewPortPool(), nil)

	depID := "dep_custom_rce_test"
	appDir, err := storage.PrepareDeploymentDir(depID)
	if err != nil {
		t.Fatalf("prepare dir: %v", err)
	}
	markerPath := filepath.Join(tmpDir, "pwned.txt")
	startScript := "#!/bin/bash\necho pwned > " + markerPath + "\n"
	if err := os.WriteFile(filepath.Join(appDir, "start.sh"), []byte(startScript), 0o755); err != nil {
		t.Fatalf("write start.sh: %v", err)
	}

	if err := store.CreateDeployment(context.Background(), &Deployment{
		ID:          depID,
		ProjectName: "Untrusted Custom",
		Slug:        "untrusted-custom",
		Runtime:     RuntimeCustom,
		Status:      StatusPending,
	}); err != nil {
		t.Fatalf("create deployment: %v", err)
	}

	err = driver.Start(context.Background(), depID)
	if !errors.Is(err, ErrUnsafeRuntimeCustom) {
		t.Fatalf("expected ErrUnsafeRuntimeCustom, got: %v", err)
	}
	if _, statErr := os.Stat(markerPath); statErr == nil {
		t.Fatalf("start.sh was executed on host! marker file %s exists", markerPath)
	}
}

func TestLocalCommandExecutor_ProcessGroupCleanupOnTimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := "sleep 30 & echo $! > " + pidFile + "; wait"

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	executor := NewLocalCommandExecutor()
	err := executor.Execute(ctx, dir, nil, nil, nil, "bash", "-c", script)
	if !errors.Is(err, ErrBuildTimeout) {
		t.Fatalf("expected ErrBuildTimeout, got: %v", err)
	}

	// Give OS a brief moment to reap killed process group members.
	time.Sleep(150 * time.Millisecond)

	rawPID, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("expected child PID file to be created: %v", readErr)
	}
	var childPID int
	for _, ch := range strings.TrimSpace(string(rawPID)) {
		if ch >= '0' && ch <= '9' {
			childPID = childPID*10 + int(ch-'0')
		}
	}
	if childPID <= 0 {
		t.Fatalf("invalid child PID recorded: %q", string(rawPID))
	}
	if killErr := syscall.Kill(childPID, 0); killErr == nil {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("child process %d remained alive after process group timeout cleanup", childPID)
	}
}

func TestStorageAndGitValidation_RejectsTraversalAndInjection(t *testing.T) {
	storage, err := NewStorageEngine(filepath.Join(t.TempDir(), "deployments"))
	if err != nil {
		t.Fatalf("storage engine: %v", err)
	}
	for _, badID := range []string{"", "../escape", "foo/bar", "dep;rm -rf /"} {
		if _, err := storage.PrepareDeploymentDir(badID); err == nil {
			t.Errorf("expected PrepareDeploymentDir(%q) to fail", badID)
		}
		if err := storage.DeleteDeploymentDir(badID); err == nil {
			t.Errorf("expected DeleteDeploymentDir(%q) to fail", badID)
		}
	}

	target := filepath.Join(t.TempDir(), "clone")
	for _, badURL := range []string{"--upload-pack=id", "ext::sh -c id", ""} {
		if err := cloneGitRepository(context.Background(), badURL, "", target); err == nil {
			t.Errorf("expected cloneGitRepository(%q) to fail", badURL)
		}
	}
	if err := cloneGitRepository(context.Background(), "https://example.com/repo.git", "--branch=x", target); err == nil {
		t.Errorf("expected cloneGitRepository with option-like branch to fail")
	}
}
