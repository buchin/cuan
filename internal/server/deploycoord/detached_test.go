package deploycoord

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/terminal"
)

func TestRunDetachedWorker_SuccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	workDir := t.TempDir()

	// Success case
	okJob := DetachedJobRecord{
		ID:         "ok-job",
		Job:        Job{ProjectID: "proj_ok", LocalPath: workDir, DeployScript: "echo deploy-ok"},
		StartedAt:  time.Now().UTC(),
		JobPath:    filepath.Join(dir, "ok.job.json"),
		LogPath:    filepath.Join(dir, "ok.log"),
		ResultPath: filepath.Join(dir, "ok.result.json"),
	}
	if err := writeJSONAtomic(okJob.JobPath, okJob); err != nil {
		t.Fatal(err)
	}
	if err := RunDetachedWorker(okJob.JobPath); err != nil {
		t.Fatalf("expected detached worker success, got: %v", err)
	}
	var okRes DetachedJobResult
	if err := readJSONFile(okJob.ResultPath, &okRes); err != nil {
		t.Fatalf("expected result.json to be written: %v", err)
	}
	if okRes.ExitCode != 0 || okRes.Error != "" {
		t.Fatalf("unexpected success result: %+v", okRes)
	}

	// Failure case
	failJob := DetachedJobRecord{
		ID:         "fail-job",
		Job:        Job{ProjectID: "proj_fail", LocalPath: workDir, DeployScript: "echo boom && exit 7"},
		StartedAt:  time.Now().UTC(),
		JobPath:    filepath.Join(dir, "fail.job.json"),
		LogPath:    filepath.Join(dir, "fail.log"),
		ResultPath: filepath.Join(dir, "fail.result.json"),
	}
	if err := writeJSONAtomic(failJob.JobPath, failJob); err != nil {
		t.Fatal(err)
	}
	if err := RunDetachedWorker(failJob.JobPath); err == nil {
		t.Fatal("expected detached worker error for failing script")
	}
	var failRes DetachedJobResult
	if err := readJSONFile(failJob.ResultPath, &failRes); err != nil {
		t.Fatalf("expected failure result.json to be written: %v", err)
	}
	if failRes.ExitCode == 0 || !strings.Contains(failRes.Error, "boom") {
		t.Fatalf("unexpected failure result: %+v", failRes)
	}
}

func TestCoordinatorRecover_ReplaysFinishedDetachedJob(t *testing.T) {
	dir := t.TempDir()
	rec := &DetachedJobRecord{
		ID:         "recover-ok",
		Job:        Job{ProjectID: "proj_rec", TaskID: "task_1", CommitSHA: strings.Repeat("a", 40)},
		PID:        99999999,
		StartedAt:  time.Now().UTC(),
		JobPath:    filepath.Join(dir, "recover-ok.job.json"),
		LogPath:    filepath.Join(dir, "recover-ok.log"),
		ResultPath: filepath.Join(dir, "recover-ok.result.json"),
	}
	if err := writeJSONAtomic(rec.JobPath, rec); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(rec.ResultPath, DetachedJobResult{ExitCode: 0, FinishedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var got Job
	done := make(chan struct{}, 1)

	c := New()
	c.SetStateDir(dir)
	c.SetOnDeploySuccess(func(_ context.Context, job Job) {
		mu.Lock()
		got = job
		mu.Unlock()
		done <- struct{}{}
	})
	c.Recover(context.Background())

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for recovered deploy success callback")
	}
	mu.Lock()
	defer mu.Unlock()
	if got.ProjectID != "proj_rec" || got.TaskID != "task_1" {
		t.Fatalf("unexpected recovered job: %+v", got)
	}
	remaining, err := ListDetachedJobs(dir)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected detached job files cleaned up after recovery, got %d err=%v", len(remaining), err)
	}
}

func TestBuildDetachedWorkerCommandWithConfig(t *testing.T) {
	// Disabled falls back to direct binary execution.
	cmd, args, unit := buildDetachedWorkerCommandWithConfig(terminal.WorkerScopeConfig{Enabled: false}, "job-1", "/usr/local/bin/cuan-server", "/tmp/job.json")
	if cmd != "/usr/local/bin/cuan-server" || unit != "" || len(args) != 3 || args[0] != "deploy-worker" {
		t.Fatalf("unexpected fallback command: cmd=%q args=%v unit=%q", cmd, args, unit)
	}

	// Enabled with sudo wraps inside systemd-run transient scope.
	cfg := terminal.WorkerScopeConfig{Enabled: true, Slice: "cuan-agents.slice", UseSudo: true, UID: 1000, GID: 1000}
	cmd, args, unit = buildDetachedWorkerCommandWithConfig(cfg, "job-2", "/usr/local/bin/cuan-server", "/tmp/job.json")
	if cmd != "sudo" || !strings.HasPrefix(unit, "cuan-deploy-") || !strings.HasSuffix(unit, ".scope") {
		t.Fatalf("unexpected scoped command: cmd=%q unit=%q args=%v", cmd, unit, args)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"-n systemd-run", "--scope", "--collect", "--slice=cuan-agents.slice", "--uid=1000", "--gid=1000", "-- /usr/local/bin/cuan-server deploy-worker --job /tmp/job.json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in args %q", want, joined)
		}
	}
}

func TestWaitDetachedGraceWindowCatchesLateResult(t *testing.T) {
	dir := t.TempDir()
	rec := &DetachedJobRecord{
		ID:         "job-late",
		PID:        0, // wrapper already exited
		JobPath:    filepath.Join(dir, "job.json"),
		ResultPath: filepath.Join(dir, "result.json"),
		LogPath:    filepath.Join(dir, "job.log"),
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = writeJSONAtomic(rec.ResultPath, DetachedJobResult{ExitCode: 0, FinishedAt: time.Now().UTC()})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := WaitDetached(ctx, rec)
	if err != nil {
		t.Fatalf("WaitDetached failed: %v", err)
	}
	if res.ExitCode != 0 || res.Error != "" {
		t.Fatalf("expected late result.json to be picked up cleanly, got: %+v", res)
	}
}
