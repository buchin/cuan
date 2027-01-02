package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

const taskAgentMCPCheckpointMaxBytes = 64 * 1024

type taskAgentMCPCheckpoint struct {
	TaskID           string                `json:"task_id"`
	AttemptID        string                `json:"attempt_id"`
	InstructionsHash string                `json:"instructions_hash"`
	AgentID          string                `json:"agent_id"`
	ProjectID        string                `json:"project_id"`
	ToolName         string                `json:"tool_name"`
	ArgumentsHash    string                `json:"arguments_hash"`
	InvocationID     string                `json:"invocation_id"`
	RequestState     string                `json:"request_state"`
	InputResponses   map[string]any        `json:"input_responses,omitempty"`
	Response         *mcp.ToolCallResponse `json:"response,omitempty"`
	Started          bool                  `json:"started,omitempty"`
	Complete         bool                  `json:"complete,omitempty"`
	UpdatedAt        time.Time             `json:"updated_at"`
}

type taskAgentMCPCheckpointCandidate struct {
	Path       string
	Checkpoint taskAgentMCPCheckpoint
}

func taskAgentMCPCheckpointDir(digest [32]byte) string {
	return taskGrantPath(digest) + ".mcp"
}

// Task checkpoints outlive a single ephemeral agent grant. They remain private
// to one task and are encrypted with the server key; the attempt lineage and
// approved instruction hash are checked before reuse.
func taskAgentMCPCheckpointDirForTask(taskID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(taskID)))
	return filepath.Join(filepath.Dir(taskGrantPath([32]byte{})), "task-mcp", hex.EncodeToString(sum[:]))
}

func taskAgentMCPCheckpointPath(digest [32]byte, invocationID, argumentsHash string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(invocationID) + "\x00" + strings.TrimSpace(argumentsHash)))
	return filepath.Join(taskAgentMCPCheckpointDir(digest), hex.EncodeToString(sum[:])+".json")
}

func taskAgentMCPArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	return inboxMCPTaskArgumentsHash(agentID, projectID, toolName, arguments)
}

func taskAgentMCPCheckpointFromUpdate(g taskAgentGrant, instructionsHash, agentID, projectID, toolName, argumentsHash, invocationID string, update mcp.TaskCheckpoint) taskAgentMCPCheckpoint {
	return taskAgentMCPCheckpoint{
		TaskID:           g.TaskID,
		AttemptID:        g.AttemptID,
		InstructionsHash: instructionsHash,
		AgentID:          strings.TrimSpace(agentID),
		ProjectID:        strings.TrimSpace(projectID),
		ToolName:         strings.TrimSpace(toolName),
		ArgumentsHash:    argumentsHash,
		InvocationID:     strings.TrimSpace(invocationID),
		RequestState:     update.RequestState,
		InputResponses:   update.InputResponses,
		Response:         update.Response,
		Complete:         update.Response != nil && strings.EqualFold(strings.TrimSpace(update.Response.ResultType), "complete"),
		UpdatedAt:        time.Now().UTC(),
	}
}

func (s *Server) writeTaskAgentMCPCheckpoint(digest [32]byte, checkpoint taskAgentMCPCheckpoint) error {
	s.taskAgentMCPCheckpointMu.Lock()
	defer s.taskAgentMCPCheckpointMu.Unlock()
	return s.writeTaskAgentMCPCheckpointLocked(digest, checkpoint)
}

func (s *Server) writeTaskAgentMCPCheckpointLocked(digest [32]byte, checkpoint taskAgentMCPCheckpoint) error {
	if checkpoint.TaskID == "" || checkpoint.AttemptID == "" || checkpoint.InstructionsHash == "" || checkpoint.AgentID == "" || checkpoint.ToolName == "" || checkpoint.ArgumentsHash == "" || checkpoint.InvocationID == "" || (checkpoint.RequestState == "" && checkpoint.Response == nil && !checkpoint.Started) {
		return errors.New("task-agent MCP checkpoint is incomplete")
	}
	checkpoint.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	if len(raw) > taskAgentMCPCheckpointMaxBytes {
		return fmt.Errorf("task-agent MCP checkpoint exceeds %d bytes", taskAgentMCPCheckpointMaxBytes)
	}
	encrypted, err := crypto.Encrypt(string(raw), s.cfg.AuthSecret)
	if err != nil {
		return err
	}
	directory := taskAgentMCPCheckpointDirForTask(checkpoint.TaskID)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	path := filepath.Join(taskAgentMCPCheckpointDirForTask(checkpoint.TaskID), filepath.Base(taskAgentMCPCheckpointPath(digest, checkpoint.InvocationID, checkpoint.ArgumentsHash)))
	tmp, err := os.CreateTemp(directory, ".checkpoint-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(encrypted); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Server) readTaskAgentMCPCheckpoint(path string) (taskAgentMCPCheckpoint, error) {
	var checkpoint taskAgentMCPCheckpoint
	info, err := os.Lstat(path)
	if err != nil {
		return checkpoint, err
	}
	if !info.Mode().IsRegular() || info.Size() > taskAgentMCPCheckpointMaxBytes*2 {
		return checkpoint, errors.New("invalid task-agent MCP checkpoint file")
	}
	encrypted, err := os.ReadFile(path)
	if err != nil {
		return checkpoint, err
	}
	plain, err := crypto.Decrypt(string(encrypted), s.cfg.AuthSecret)
	if err != nil {
		return checkpoint, err
	}
	if err := json.Unmarshal([]byte(plain), &checkpoint); err != nil {
		return checkpoint, err
	}
	if checkpoint.TaskID == "" || checkpoint.AttemptID == "" || checkpoint.InstructionsHash == "" || checkpoint.AgentID == "" || checkpoint.ToolName == "" || checkpoint.ArgumentsHash == "" || checkpoint.InvocationID == "" || (checkpoint.RequestState == "" && checkpoint.Response == nil && !checkpoint.Started) {
		return taskAgentMCPCheckpoint{}, errors.New("incomplete task-agent MCP checkpoint")
	}
	return checkpoint, nil
}

func (s *Server) findTaskAgentMCPCheckpoint(digest [32]byte, g taskAgentGrant, detail *task.TaskDetailResponse, agentID, projectID, toolName, invocationID string, arguments map[string]any) (*taskAgentMCPCheckpointCandidate, error) {
	argumentsHash, err := taskAgentMCPArgumentsHash(agentID, projectID, toolName, arguments)
	if err != nil {
		return nil, err
	}
	instructionsHash := ""
	if detail != nil {
		instructionsHash = task.LaunchInstructionsHash(detail.Instructions)
	}
	if strings.TrimSpace(invocationID) != "" {
		path := filepath.Join(taskAgentMCPCheckpointDirForTask(g.TaskID), filepath.Base(taskAgentMCPCheckpointPath(digest, invocationID, argumentsHash)))
		checkpoint, err := s.readTaskAgentMCPCheckpoint(path)
		if err == nil {
			if checkpoint.TaskID != g.TaskID || !taskAgentMCPCheckpointAttemptAllowed(checkpoint, g, detail) || checkpoint.InstructionsHash != instructionsHash || checkpoint.AgentID != strings.TrimSpace(agentID) || checkpoint.ProjectID != strings.TrimSpace(projectID) || checkpoint.ToolName != strings.TrimSpace(toolName) || checkpoint.ArgumentsHash != argumentsHash || checkpoint.InvocationID != strings.TrimSpace(invocationID) {
				return nil, errors.New("saved task-agent MCP checkpoint does not match this attempt")
			}
			return &taskAgentMCPCheckpointCandidate{Path: path, Checkpoint: checkpoint}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read saved task-agent MCP checkpoint: %w", err)
		}
	}

	directory := taskAgentMCPCheckpointDirForTask(g.TaskID)
	entries, err := os.ReadDir(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list saved task-agent MCP checkpoints: %w", err)
	}
	var pending []taskAgentMCPCheckpointCandidate
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		checkpoint, readErr := s.readTaskAgentMCPCheckpoint(path)
		if readErr != nil {
			return nil, fmt.Errorf("read saved task-agent MCP checkpoint: %w", readErr)
		}
		if checkpoint.TaskID != g.TaskID || checkpoint.InstructionsHash != instructionsHash || checkpoint.AgentID != strings.TrimSpace(agentID) || checkpoint.ProjectID != strings.TrimSpace(projectID) || checkpoint.ToolName != strings.TrimSpace(toolName) || checkpoint.ArgumentsHash != argumentsHash {
			continue
		}
		if !taskAgentMCPCheckpointAttemptAllowed(checkpoint, g, detail) {
			continue
		}
		pending = append(pending, taskAgentMCPCheckpointCandidate{Path: path, Checkpoint: checkpoint})
	}
	if len(pending) > 1 {
		return nil, errors.New("multiple unfinished task-agent MCP calls match this tool; inspect the provider before continuing")
	}
	if len(pending) == 1 {
		return &pending[0], nil
	}
	return nil, nil
}

func taskAgentMCPCheckpointAttemptAllowed(checkpoint taskAgentMCPCheckpoint, grant taskAgentGrant, detail *task.TaskDetailResponse) bool {
	if checkpoint.AttemptID == grant.AttemptID {
		return true
	}
	if detail == nil {
		return false
	}
	for _, previous := range detail.Attempts {
		if previous == nil || previous.ID != checkpoint.AttemptID || previous.TaskID != grant.TaskID || previous.CancelRequested || previous.CanceledAt != nil {
			continue
		}
		exitCode := 0
		if previous.ExitCode != nil {
			exitCode = *previous.ExitCode
		}
		if runner.IsInfraFault(previous.Status, previous.ErrorMessage, exitCode) {
			return true
		}
	}
	return false
}
