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
)

const taskAgentMCPCheckpointMaxBytes = 64 * 1024

type taskAgentMCPCheckpoint struct {
	TaskID         string                `json:"task_id"`
	AttemptID      string                `json:"attempt_id"`
	AgentID        string                `json:"agent_id"`
	ProjectID      string                `json:"project_id"`
	ToolName       string                `json:"tool_name"`
	ArgumentsHash  string                `json:"arguments_hash"`
	InvocationID   string                `json:"invocation_id"`
	RequestState   string                `json:"request_state"`
	InputResponses map[string]any        `json:"input_responses,omitempty"`
	Response       *mcp.ToolCallResponse `json:"response,omitempty"`
	Started        bool                  `json:"started,omitempty"`
	Complete       bool                  `json:"complete,omitempty"`
	UpdatedAt      time.Time             `json:"updated_at"`
}

type taskAgentMCPCheckpointCandidate struct {
	Path       string
	Exact      bool
	Checkpoint taskAgentMCPCheckpoint
}

func taskAgentMCPCheckpointDir(digest [32]byte) string {
	return taskGrantPath(digest) + ".mcp"
}

func taskAgentMCPCheckpointPath(digest [32]byte, invocationID, argumentsHash string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(invocationID) + "\x00" + strings.TrimSpace(argumentsHash)))
	return filepath.Join(taskAgentMCPCheckpointDir(digest), hex.EncodeToString(sum[:])+".json")
}

func taskAgentMCPArgumentsHash(agentID, projectID, toolName string, arguments map[string]any) (string, error) {
	return inboxMCPTaskArgumentsHash(agentID, projectID, toolName, arguments)
}

func taskAgentMCPCheckpointFromUpdate(g taskAgentGrant, agentID, projectID, toolName, argumentsHash, invocationID string, update mcp.TaskCheckpoint) taskAgentMCPCheckpoint {
	return taskAgentMCPCheckpoint{
		TaskID:         g.TaskID,
		AttemptID:      g.AttemptID,
		AgentID:        strings.TrimSpace(agentID),
		ProjectID:      strings.TrimSpace(projectID),
		ToolName:       strings.TrimSpace(toolName),
		ArgumentsHash:  argumentsHash,
		InvocationID:   strings.TrimSpace(invocationID),
		RequestState:   update.RequestState,
		InputResponses: update.InputResponses,
		Response:       update.Response,
		Complete:       update.Response != nil && strings.EqualFold(strings.TrimSpace(update.Response.ResultType), "complete"),
		UpdatedAt:      time.Now().UTC(),
	}
}

func (s *Server) writeTaskAgentMCPCheckpoint(digest [32]byte, checkpoint taskAgentMCPCheckpoint) error {
	s.taskAgentMCPCheckpointMu.Lock()
	defer s.taskAgentMCPCheckpointMu.Unlock()
	return s.writeTaskAgentMCPCheckpointLocked(digest, checkpoint)
}

func (s *Server) writeTaskAgentMCPCheckpointLocked(digest [32]byte, checkpoint taskAgentMCPCheckpoint) error {
	if checkpoint.TaskID == "" || checkpoint.AttemptID == "" || checkpoint.AgentID == "" || checkpoint.ToolName == "" || checkpoint.ArgumentsHash == "" || checkpoint.InvocationID == "" || (checkpoint.RequestState == "" && checkpoint.Response == nil && !checkpoint.Started) {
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
	directory := taskAgentMCPCheckpointDir(digest)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	path := taskAgentMCPCheckpointPath(digest, checkpoint.InvocationID, checkpoint.ArgumentsHash)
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
	if checkpoint.TaskID == "" || checkpoint.AttemptID == "" || checkpoint.AgentID == "" || checkpoint.ToolName == "" || checkpoint.ArgumentsHash == "" || checkpoint.InvocationID == "" || (checkpoint.RequestState == "" && checkpoint.Response == nil && !checkpoint.Started) {
		return taskAgentMCPCheckpoint{}, errors.New("incomplete task-agent MCP checkpoint")
	}
	return checkpoint, nil
}

func (s *Server) findTaskAgentMCPCheckpoint(digest [32]byte, g taskAgentGrant, agentID, projectID, toolName, invocationID string, arguments map[string]any) (*taskAgentMCPCheckpointCandidate, error) {
	argumentsHash, err := taskAgentMCPArgumentsHash(agentID, projectID, toolName, arguments)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(invocationID) != "" {
		path := taskAgentMCPCheckpointPath(digest, invocationID, argumentsHash)
		checkpoint, err := s.readTaskAgentMCPCheckpoint(path)
		if err == nil {
			if checkpoint.TaskID != g.TaskID || checkpoint.AttemptID != g.AttemptID || checkpoint.AgentID != strings.TrimSpace(agentID) || checkpoint.ProjectID != strings.TrimSpace(projectID) || checkpoint.ToolName != strings.TrimSpace(toolName) || checkpoint.ArgumentsHash != argumentsHash || checkpoint.InvocationID != strings.TrimSpace(invocationID) {
				return nil, errors.New("saved task-agent MCP checkpoint does not match this attempt")
			}
			return &taskAgentMCPCheckpointCandidate{Path: path, Exact: true, Checkpoint: checkpoint}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read saved task-agent MCP checkpoint: %w", err)
		}
	}

	directory := taskAgentMCPCheckpointDir(digest)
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
		if checkpoint.TaskID != g.TaskID || checkpoint.AttemptID != g.AttemptID || checkpoint.AgentID != strings.TrimSpace(agentID) || checkpoint.ProjectID != strings.TrimSpace(projectID) || checkpoint.ToolName != strings.TrimSpace(toolName) || checkpoint.ArgumentsHash != argumentsHash || checkpoint.Complete {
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
