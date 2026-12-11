package agent

import (
	"context"
	"time"
)

// ExecutionRequest represents the task execution parameters for an agent adapter.
type ExecutionRequest struct {
	TaskID       string
	Prompt       string
	WorkingDir   string
	Env          map[string]string
	Secrets      []string
	Timeout      time.Duration
	Model        string
	OutputFormat string // "json" or "text"

	// OnLog is called line-by-line as output arrives in real-time from the agent process.
	OnLog func(stream, line string)

	// OnStdoutLine is called for each stdout line emitted live.
	OnStdoutLine func(line string)

	// OnStderrLine is called for each stderr line emitted live.
	OnStderrLine func(line string)

	// SteerChan allows streaming interactive steering prompts to the agent process stdin.
	SteerChan <-chan string

	// RegisterSteer receives a handle to write steering prompts to stdin directly.
	RegisterSteer func(steerFn func(prompt string) error)
}

// StructuredOutput represents parsed machine-readable output from the agent.
type StructuredOutput struct {
	ConversationID string     `json:"conversation_id,omitempty"`
	Status         string     `json:"status,omitempty"`
	Response       string     `json:"response,omitempty"`
	DurationSec    float64    `json:"duration_seconds,omitempty"`
	NumTurns       int        `json:"num_turns,omitempty"`
	Usage          TokenUsage `json:"usage,omitempty"`
}

type TokenUsage struct {
	InputTokens    int64 `json:"input_tokens,omitempty"`
	OutputTokens   int64 `json:"output_tokens,omitempty"`
	ThinkingTokens int64 `json:"thinking_tokens,omitempty"`
	TotalTokens    int64 `json:"total_tokens,omitempty"`
}

// ExecutionResult represents the execution outcome of an agent run.
type ExecutionResult struct {
	Status           string            `json:"status"` // SUCCESS, FAILED, CANCELED, TIMEOUT
	ExitCode         int               `json:"exit_code"`
	Stdout           string            `json:"stdout"`
	Stderr           string            `json:"stderr"`
	StructuredOutput *StructuredOutput `json:"structured_output,omitempty"`
	Duration         time.Duration     `json:"duration"`
	PeakRSSBytes     int64             `json:"peak_rss_bytes"`
	Error            string            `json:"error,omitempty"`
	// SawWorkOutput reports whether the attempt produced meaningful work
	// output (the same signal the progress watchdog credits) at any point,
	// as opposed to only provider animation frames. A STALLED attempt with
	// no work output is evidence the route itself hung before doing any
	// work, which is what stall route-cooldowns key on; a stall after real
	// output is an agent that got stuck mid-task and earns no cooldown.
	SawWorkOutput bool `json:"-"`
}

// Adapter defines the interface for running coding agents in headless mode.
type Adapter interface {
	Name() string
	Version() (string, error)
	Execute(ctx context.Context, req ExecutionRequest) (*ExecutionResult, error)
}
