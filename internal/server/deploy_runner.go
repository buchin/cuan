package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
)

type deployBuildOutputWriter struct {
	mu           sync.Mutex
	buf          bytes.Buffer
	lastActivity atomic.Int64
}

func (w *deployBuildOutputWriter) Write(p []byte) (int, error) {
	w.lastActivity.Store(time.Now().UnixNano())
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *deployBuildOutputWriter) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf.Bytes()...)
}

// runDeployBuildCommand streams stdout/stderr and terminates only if the build
// produces no output for idleTimeout (or when ctx hits the hard ceiling).
// An optional progress callback is invoked every ~3s when new output arrives.
func runDeployBuildCommand(ctx context.Context, name string, args []string, dir string, env []string, idleTimeout time.Duration, onProgress ...func([]byte)) ([]byte, error) {
	cmdCtx, cmdCancel := context.WithCancel(ctx)
	defer cmdCancel()

	cmd := exec.CommandContext(cmdCtx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	out := &deployBuildOutputWriter{}
	out.lastActivity.Store(time.Now().UnixNano())
	cmd.Stdout = out
	cmd.Stderr = out

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var progressFn func([]byte)
	if len(onProgress) > 0 {
		progressFn = onProgress[0]
	}

	var stalled atomic.Bool
	done := make(chan struct{})
	if idleTimeout > 0 || progressFn != nil {
		poll := 3 * time.Second
		if idleTimeout > 0 {
			poll = min(idleTimeout/4, 3*time.Second)
			if poll <= 0 {
				poll = 20 * time.Millisecond
			}
		}
		go func() {
			ticker := time.NewTicker(poll)
			defer ticker.Stop()
			lastFlushedLen := 0
			for {
				select {
				case <-done:
					return
				case <-cmdCtx.Done():
					return
				case <-ticker.C:
					if progressFn != nil {
						snapshot := out.Bytes()
						if len(snapshot) != lastFlushedLen {
							lastFlushedLen = len(snapshot)
							progressFn(snapshot)
						}
					}
					if idleTimeout > 0 && time.Since(time.Unix(0, out.lastActivity.Load())) >= idleTimeout {
						stalled.Store(true)
						cmdCancel()
						return
					}
				}
			}
		}()
	}

	err := cmd.Wait()
	close(done)
	if stalled.Load() {
		return out.Bytes(), fmt.Errorf("build stalled: no output for %s", idleTimeout.Round(time.Second))
	}
	return out.Bytes(), err
}

const deployBuildIdleTimeout = 20 * time.Minute

// reconcileOrphanedDeploymentsOnStartup marks any in-progress "building"
// deployments left behind by a previous process restart as failed so they do
// not permanently wedge the project's deployment lane or UI status.
func (s *Server) reconcileOrphanedDeploymentsOnStartup(ctx context.Context) {
	if s.projectDeploymentRepo == nil || s.projectSvc == nil {
		return
	}
	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, proj := range projects {
		if proj == nil {
			continue
		}
		dep, err := s.projectDeploymentRepo.GetActiveBuilding(ctx, proj.ID)
		if err != nil || dep == nil || dep.Status != cuanDB.DeploymentStatusBuilding {
			continue
		}
		if _, active := s.deployCancels.Load(dep.ID); active {
			continue
		}
		dep.Status = cuanDB.DeploymentStatusFailed
		dep.CompletedAt = &now
		if !dep.StartedAt.IsZero() {
			dep.DurationSeconds = max(0, int(now.Sub(dep.StartedAt).Seconds()))
		}
		dep.ErrorMessage = "Deployment interrupted by server restart"
		for i := range dep.Steps {
			if dep.Steps[i].Status == cuanDB.StepStatusBuilding {
				dep.Steps[i].Status = cuanDB.StepStatusFailed
				dep.Steps[i].Summary = "Interrupted by server restart"
				dep.Steps[i].CompletedAt = &now
			}
		}
		if err := s.projectDeploymentRepo.Update(ctx, dep); err == nil {
			log.Printf("[DeployStartup] Reconciled orphaned building deployment %s (%s) for project %s", dep.ID, dep.ShortSHA, proj.ID)
		}
	}
}
