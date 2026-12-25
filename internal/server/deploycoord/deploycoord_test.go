package deploycoord

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleExecution(t *testing.T) {
	c := New()

	var executed atomic.Int32
	var capturedJob Job
	done := make(chan struct{})

	c.SetExecutor(func(ctx context.Context, job Job) error {
		executed.Add(1)
		capturedJob = job
		close(done)
		return nil
	})

	c.Enqueue(context.Background(), Job{
		ProjectID: "proj_test_1",
		TaskID:    "task_1",
		CommitSHA: "sha_111",
	})

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for deploy leader to execute")
	}

	if executed.Load() != 1 {
		t.Fatalf("expected 1 execution, got %d", executed.Load())
	}
	if capturedJob.CommitSHA != "sha_111" {
		t.Fatalf("expected sha_111, got %s", capturedJob.CommitSHA)
	}

	time.Sleep(50 * time.Millisecond)
	if c.IsBusy("proj_test_1") {
		t.Fatal("expected coordinator to be idle after execution")
	}
}

func TestCoalescing(t *testing.T) {
	c := New()

	job1Started := make(chan struct{})
	job1CanFinish := make(chan struct{})
	var executions []Job
	var mu sync.Mutex

	c.SetExecutor(func(ctx context.Context, job Job) error {
		mu.Lock()
		executions = append(executions, job)
		count := len(executions)
		mu.Unlock()

		if count == 1 {
			close(job1Started)
			<-job1CanFinish
		}
		return nil
	})

	c.Enqueue(context.Background(), Job{ProjectID: "proj_coalesce", TaskID: "task_1", CommitSHA: "sha_1"})
	<-job1Started
	if !c.IsBusy("proj_coalesce") {
		t.Fatal("expected coordinator to be busy while job 1 runs")
	}

	c.Enqueue(context.Background(), Job{ProjectID: "proj_coalesce", TaskID: "task_2", CommitSHA: "sha_2"})
	c.Enqueue(context.Background(), Job{ProjectID: "proj_coalesce", TaskID: "task_3", CommitSHA: "sha_3"})
	c.Enqueue(context.Background(), Job{ProjectID: "proj_coalesce", TaskID: "task_4", CommitSHA: "sha_4"})

	if count := c.PendingCount("proj_coalesce"); count != 3 {
		t.Fatalf("expected 3 coalesced jobs, got %d", count)
	}

	close(job1CanFinish)
	time.Sleep(200 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()

	if len(executions) != 2 {
		t.Fatalf("expected exactly 2 executions (job 1 + coalesced), got %d", len(executions))
	}
	if executions[0].CommitSHA != "sha_1" || executions[1].CommitSHA != "sha_4" || executions[1].TaskID != "task_4" || executions[1].CoalescedCount != 3 {
		t.Fatalf("unexpected coalesced executions: %+v", executions)
	}
}

func TestErrorHandlingDoesNotWedge(t *testing.T) {
	c := New()

	var attempts atomic.Int32
	c.SetExecutor(func(ctx context.Context, job Job) error {
		if attempts.Add(1) == 1 {
			return errors.New("simulated transient build failure")
		}
		return nil
	})

	c.Enqueue(context.Background(), Job{ProjectID: "proj_err", TaskID: "task_err_1"})
	time.Sleep(100 * time.Millisecond)
	c.Enqueue(context.Background(), Job{ProjectID: "proj_err", TaskID: "task_err_2"})
	time.Sleep(100 * time.Millisecond)

	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts despite prior error, got %d", attempts.Load())
	}
}

func TestMultipleProjectsAreIndependent(t *testing.T) {
	c := New()

	var executedProjects sync.Map
	var wg sync.WaitGroup
	wg.Add(2)

	c.SetExecutor(func(ctx context.Context, job Job) error {
		executedProjects.Store(job.ProjectID, true)
		wg.Done()
		return nil
	})

	c.Enqueue(context.Background(), Job{ProjectID: "proj_A", TaskID: "task_A"})
	c.Enqueue(context.Background(), Job{ProjectID: "proj_B", TaskID: "task_B"})
	wg.Wait()

	if _, ok := executedProjects.Load("proj_A"); !ok {
		t.Fatal("proj_A did not execute")
	}
	if _, ok := executedProjects.Load("proj_B"); !ok {
		t.Fatal("proj_B did not execute")
	}
}
