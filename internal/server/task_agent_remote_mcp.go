package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// Route: GET /api/v1/task-agent/{id}/mcp/remote-tools
func (s *Server) handleTaskAgentRemoteMCPTools(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	discovery := s.MCPRegistry().DiscoverRemoteMCPToolsForAgentInProject(s.taskAgentGrantEffectiveID(g), detail.ProjectID)
	if s.projectSvc != nil {
		if p, projectErr := s.projectSvc.Get(r.Context(), detail.ProjectID); projectErr == nil && p != nil {
			modes := project.SettingsFromMetadata(p.Metadata).ResourceAccessModes
			filtered := discovery.Tools[:0]
			for _, tool := range discovery.Tools {
				mode, configured := remoteToolConfiguredAccessMode(modes, tool)
				if !configured || mode == "auto" {
					filtered = append(filtered, tool)
				}
			}
			discovery.Tools = filtered
		}
	}
	respondJSON(w, http.StatusOK, discovery)
}

func (s *Server) handleTaskAgentRemoteMCPContext(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	kind := mcp.RemoteMCPContextKind(r.URL.Query().Get("kind"))
	if !kind.Valid() {
		respondJSONError(w, http.StatusBadRequest, "invalid MCP context kind")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	context := s.MCPRegistry().ListRemoteMCPContextForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, kind)
	respondJSON(w, http.StatusOK, context)
}

func (s *Server) handleTaskAgentRemoteMCPResourceRead(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	result, err := s.MCPRegistry().ReadRemoteMCPResourceForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.URI)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

func (s *Server) handleTaskAgentRemoteMCPPromptGet(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s.syncMCPRegistryState(r.Context())
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	result, err := s.MCPRegistry().GetRemoteMCPPromptForAgentInProject(r.Context(), s.taskAgentGrantEffectiveID(g), detail.ProjectID, req.Name, req.Arguments)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// handleTaskAgentRemoteMCPToolCall executes a remote MCP tool permitted for the task grant's agent.
// Route: POST /api/v1/task-agent/{id}/mcp/remote-tools/call
func (s *Server) handleTaskAgentRemoteMCPToolCall(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	var req struct {
		Name           string         `json:"name"`
		Arguments      map[string]any `json:"arguments"`
		RequestState   string         `json:"request_state,omitempty"`
		InputResponses map[string]any `json:"input_responses,omitempty"`
		InvocationID   string         `json:"invocation_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if isTaskResourceBrokerCall(r.Context()) {
		req.Arguments = applyTaskResourceSecretLeases(r.Context(), req.Arguments)
	}
	toolName := strings.TrimSpace(req.Name)
	if toolName == "" {
		respondJSONError(w, http.StatusBadRequest, "tool name is required")
		return
	}
	if len(req.InputResponses) > 0 || (strings.TrimSpace(req.RequestState) != "" && !strings.HasPrefix(req.RequestState, "mcp-task:")) {
		respondJSONError(w, http.StatusForbidden, "Provider form responses must be submitted through the Owner-reviewed Inbox form")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	invocationID := strings.TrimSpace(req.InvocationID)
	if invocationID == "" {
		respondJSONError(w, http.StatusBadRequest, "task-agent MCP call is missing its invocation ID")
		return
	}
	agentID := s.taskAgentGrantEffectiveID(g)
	projectID := detail.ProjectID
	s.syncMCPRegistryState(r.Context())
	mode, policyConfigured := s.remoteMCPAccessPolicy(r.Context(), projectID, agentID, toolName)
	if policyConfigured && (mode == "approval" || mode == "pull" && !isTaskResourceBrokerCall(r.Context())) {
		resourceAudit(g.TaskID, projectID, "invoke", "tool", "", "approval_required")
		if mode == "approval" {
			respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		} else {
			respondJSONError(w, http.StatusForbidden, "resource must be invoked through the task resource broker")
		}
		return
	}
	if err := s.MCPRegistry().ValidateRemoteMCPToolForAgentInProject(agentID, projectID, toolName); err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	argumentsHash, err := taskAgentMCPArgumentsHash(agentID, projectID, toolName, req.Arguments)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "MCP tool arguments are invalid")
		return
	}
	digest := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	// Reserve the invocation before dialing the provider. An ambiguous
	// disconnect must not cause a second execution of the same external action.
	s.taskAgentMCPCheckpointMu.Lock()
	instructionsHash := task.LaunchInstructionsHash(detail.Instructions)
	checkpoint, findErr := s.findTaskAgentMCPCheckpoint(digest, g, detail, agentID, projectID, toolName, invocationID, req.Arguments)
	if findErr == nil && checkpoint == nil {
		starting := taskAgentMCPCheckpoint{
			TaskID: g.TaskID, AttemptID: g.AttemptID, AgentID: agentID,
			InstructionsHash: instructionsHash,
			ProjectID:        projectID, ToolName: toolName, ArgumentsHash: argumentsHash,
			InvocationID: invocationID, RequestState: "task-agent-mcp-call:starting", Started: true,
		}
		findErr = s.writeTaskAgentMCPCheckpointLocked(digest, starting)
	}
	s.taskAgentMCPCheckpointMu.Unlock()
	if findErr != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Saved MCP task state is unavailable; the external action was not repeated")
		return
	}
	if checkpoint != nil {
		if req.RequestState != "" && req.RequestState != checkpoint.Checkpoint.RequestState {
			respondJSONError(w, http.StatusConflict, "MCP task continuation does not match the saved task-agent call")
			return
		}
		if checkpoint.Checkpoint.Complete && checkpoint.Checkpoint.Response != nil {
			respondJSON(w, http.StatusOK, checkpoint.Checkpoint.Response)
			return
		}
		if checkpoint.Checkpoint.Started {
			respondJSONError(w, http.StatusConflict, "The previous MCP action may have reached its provider. Cuan will not repeat it until its outcome is checked.")
			return
		}
		if checkpoint.Checkpoint.Response != nil && checkpoint.Checkpoint.Response.ResultType == "input_required" {
			respondJSONError(w, http.StatusForbidden, "This MCP action needs Owner confirmation in the Inbox form")
			return
		}
		if !strings.HasPrefix(checkpoint.Checkpoint.RequestState, "mcp-task:") {
			respondJSONError(w, http.StatusConflict, "The saved MCP action cannot be resumed automatically; check its provider outcome")
			return
		}
		req.RequestState = checkpoint.Checkpoint.RequestState
		req.InvocationID = checkpoint.Checkpoint.InvocationID
	} else if req.RequestState != "" {
		respondJSONError(w, http.StatusConflict, "MCP task continuation is not bound to this task attempt")
		return
	}
	ctx := mcp.WithFormElicitation(r.Context(), false)
	ctx = mcp.WithTaskCheckpoint(ctx, func(_ context.Context, update mcp.TaskCheckpoint) error {
		checkpoint := taskAgentMCPCheckpointFromUpdate(g, instructionsHash, agentID, projectID, toolName, argumentsHash, req.InvocationID, update)
		return s.writeTaskAgentMCPCheckpoint(digest, checkpoint)
	})
	ctx = mcp.WithTaskCancellationCheck(ctx, func(context.Context) bool {
		checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		current, checkErr := s.taskSvc.GetTaskDetail(checkCtx, g.TaskID)
		return checkErr == nil && (current.LatestAttempt == nil || current.LatestAttempt.ID != g.AttemptID || current.LatestAttempt.Status != task.AttemptStatusRunning || current.LatestAttempt.CancelRequested)
	})
	resp, err := s.MCPRegistry().ExecuteRemoteMCPToolWithInputForAgentInProject(ctx, agentID, projectID, toolName, req.Arguments, req.RequestState, nil)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	if resp != nil {
		checkpoint := taskAgentMCPCheckpointFromUpdate(g, instructionsHash, agentID, projectID, toolName, argumentsHash, req.InvocationID, mcp.TaskCheckpoint{RequestState: resp.RequestState, Response: resp})
		if err := s.writeTaskAgentMCPCheckpoint(digest, checkpoint); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "The provider action returned but its result could not be saved; Cuan will not repeat it")
			return
		}
	}
	respondJSON(w, http.StatusOK, resp)
}
