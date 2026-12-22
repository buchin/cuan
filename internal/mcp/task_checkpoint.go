package mcp

import "context"

// TaskCheckpoint records enough opaque provider state to resume an MCP Task
// without repeating the original tools/call.
type TaskCheckpoint struct {
	RequestState   string
	InputResponses map[string]interface{}
	Response       *ToolCallResponse
}

// TaskCheckpointFunc persists a provider task handle before polling and
// updates the checkpoint when the same provider task returns a result.
type TaskCheckpointFunc func(context.Context, TaskCheckpoint) error

type taskCheckpointContextKey struct{}

// WithTaskCheckpoint attaches durable task-state persistence to one remote MCP
// call. Calls without a checkpoint remain ordinary synchronous tool calls.
func WithTaskCheckpoint(ctx context.Context, checkpoint TaskCheckpointFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if checkpoint == nil {
		return ctx
	}
	return context.WithValue(ctx, taskCheckpointContextKey{}, checkpoint)
}

func checkpointTask(ctx context.Context, state string, response *ToolCallResponse) error {
	return checkpointTaskWithInput(ctx, state, nil, response)
}

func checkpointTaskWithInput(ctx context.Context, state string, inputResponses map[string]interface{}, response *ToolCallResponse) error {
	checkpoint, _ := ctx.Value(taskCheckpointContextKey{}).(TaskCheckpointFunc)
	if checkpoint == nil {
		return nil
	}
	return checkpoint(ctx, TaskCheckpoint{RequestState: state, InputResponses: inputResponses, Response: response})
}

func taskRequestStateOr(response *ToolCallResponse, fallback string) string {
	if response != nil && response.RequestState != "" {
		return response.RequestState
	}
	return fallback
}

// TaskCancellationCheckFunc reports whether the Owner explicitly cancelled the
// execution that owns an external MCP task. Process shutdown and request
// timeout do not imply consent to cancel provider work.
type TaskCancellationCheckFunc func(context.Context) bool

type taskCancellationCheckContextKey struct{}

// WithTaskCancellationCheck sets the cancellation policy for remote MCP tasks.
// Without a check, cancellation retains the client's prior behavior.
func WithTaskCancellationCheck(ctx context.Context, check TaskCancellationCheckFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if check == nil {
		return ctx
	}
	return context.WithValue(ctx, taskCancellationCheckContextKey{}, check)
}

func shouldCancelTask(ctx context.Context) bool {
	check, ok := ctx.Value(taskCancellationCheckContextKey{}).(TaskCancellationCheckFunc)
	if !ok {
		return true
	}
	return check(ctx)
}
