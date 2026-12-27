package runner

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/task"
)

type executionStageRecord = task.ExecutionStageRecord

func agentStageRecord(ctx context.Context, started time.Time, finished bool, result *agent.ExecutionResult, runErr error) executionStageRecord {
	deadline, _ := ctx.Deadline()
	record := executionStageRecord{Event: task.ExecutionStageEvent, Stage: task.ExecutionStageAgent, State: task.ExecutionStageStarted, Deadline: deadline}
	if !finished {
		return record
	}
	record.State = task.ExecutionStageFinished
	record.ElapsedMS = max(0, time.Since(started).Milliseconds())
	record.Outcome = "returned"
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(runErr, context.DeadlineExceeded) || result != nil && result.Status == "TIMEOUT":
		record.Outcome = "timeout"
	case errors.Is(ctx.Err(), context.Canceled) || errors.Is(runErr, context.Canceled) || result != nil && result.Status == "CANCELED":
		record.Outcome = "cancelled"
	case runErr != nil:
		record.Outcome = "error"
	case result != nil && result.Status == "INTERRUPTED":
		record.Outcome = "interrupted"
	case result != nil && result.Status == "QUOTA_LIMITED":
		record.Outcome = "capacity"
	case result != nil && (result.Status == "FAILED" || result.ExitCode != 0):
		record.Outcome = "failed"
	}
	return record
}
func (r *Runner) logExecutionStage(ctx context.Context, attempt string, record executionStageRecord) executionStageRecord {
	data, _ := json.Marshal(record)
	// Observation may outlive a cancelled agent; it grants no more execution time
	// and never copies provider text, prompts, shell commands or credentials.
	observation, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	r.streamLogLine(observation, attempt, "system", string(data))
	return record
}

func (r *Runner) logAgentStage(ctx context.Context, attempt string, started time.Time, finished bool, result *agent.ExecutionResult, runErr error) executionStageRecord {
	return r.logExecutionStage(ctx, attempt, agentStageRecord(ctx, started, finished, result, runErr))
}

func (r *Runner) logProjectVerificationStage(ctx context.Context, attempt string, started bool, elapsedMS int64, outcome string) executionStageRecord {
	state := task.ExecutionStageFinished
	if started {
		state = task.ExecutionStageStarted
	}
	return r.logExecutionStage(ctx, attempt, executionStageRecord{
		Event:     task.ExecutionStageEvent,
		Stage:     task.ExecutionStageProjectVerification,
		State:     state,
		Outcome:   outcome,
		ElapsedMS: max(0, elapsedMS),
	})
}
