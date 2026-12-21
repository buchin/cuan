package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/diagnostics"
)

// diagnoseInboxChatSessionPrereqs returns a safe, non-secret reason code when
// prepareInboxChatSession cannot be initialized for the current request context.
func diagnoseInboxChatSessionPrereqs(ctx context.Context, hasAuthSvc bool) string {
	trace, ok := ctx.Value(inboxRequestTraceKey{}).(inboxRequestTrace)
	if !ok {
		return "missing_trace"
	}
	if trace.RoomID == "" {
		return "missing_room_id"
	}
	if trace.RequestID == "" {
		return "missing_request_id"
	}
	owner, _ := ctx.Value(tasteMemberKey{}).(string)
	if owner == "" {
		return "missing_owner"
	}
	if !hasAuthSvc {
		return "auth_service_unavailable"
	}
	return ""
}

// prepareInboxChatSession creates an isolated, per-turn authenticated MCP session
// file bound to the requesting owner and workspace, with a short-lived token
// that is revoked when the chat turn completes.
func (s *Server) prepareInboxChatSession(ctx context.Context, workspace, crmSnapshot string) (string, func(), error) {
	noop := func() {}
	if diagnoseInboxChatSessionPrereqs(ctx, s.authSvc != nil) != "" {
		return "", noop, nil
	}
	trace := ctx.Value(inboxRequestTraceKey{}).(inboxRequestTrace)
	owner, _ := ctx.Value(tasteMemberKey{}).(string)

	token, err := s.authSvc.IssueInboxTurnSession(ctx, owner, trace.RoomID, trace.RequestID)
	if err != nil {
		return "", noop, err
	}

	apiURL := s.localServerBaseURL()
	if s.cfg != nil && strings.TrimSpace(s.cfg.RunnerServerURL) != "" {
		apiURL = strings.TrimRight(strings.TrimSpace(s.cfg.RunnerServerURL), "/")
	}

	currentContactID := ""
	if crmSnapshot != "" {
		if rawCRM, readErr := os.ReadFile(crmSnapshot); readErr == nil {
			var snap diagnostics.InboxCRMSnapshot
			if json.Unmarshal(rawCRM, &snap) == nil {
				currentContactID = snap.CurrentContactID
			}
		}
	}

	agentID := strings.TrimSpace(trace.AgentID)
	if agentID == "" {
		agentID = "agent_cuan"
	}
	projectID := ""
	if s.projectStudioRepo != nil {
		if room, roomErr := s.projectStudioRepo.GetRoomByID(ctx, trace.RoomID); roomErr == nil && room != nil {
			projectID = room.ProjectID
		}
	}
	var remoteConnectors []diagnostics.InboxChatRemoteConnector
	if s.mcpRegistry != nil {
		s.syncMCPRegistryState(ctx)
		remoteTools := s.MCPRegistry().ListRemoteMCPToolsForAgentInProject(agentID, projectID)
		toolsByApp := make(map[string][]string)
		for _, rt := range remoteTools {
			toolsByApp[rt.AppID] = append(toolsByApp[rt.AppID], rt.Name)
		}
		for _, app := range s.MCPRegistry().ListApps() {
			if app == nil || !app.IsCustom || app.Status != "connected" {
				continue
			}
			exposed := toolsByApp[app.ID]
			if len(exposed) == 0 {
				continue
			}
			remoteConnectors = append(remoteConnectors, diagnostics.InboxChatRemoteConnector{
				AppID:   app.ID,
				AppName: app.Name,
				SkillID: "skill_" + app.ID,
				Tools:   exposed,
			})
		}
	}
	session := diagnostics.InboxChatSession{
		OwnerID:          owner,
		AgentID:          agentID,
		RoomID:           trace.RoomID,
		ProjectID:        projectID,
		RequestID:        trace.RequestID,
		Workspace:        workspace,
		CurrentContactID: currentContactID,
		RemoteConnectors: remoteConnectors,
		APIURL:           apiURL,
		AuthToken:        token,
		ObservedAt:       time.Now().UTC(),
	}
	raw, err := json.Marshal(session)
	if err != nil {
		_ = s.authSvc.Logout(context.Background(), token)
		return "", noop, err
	}
	if len(raw) > 1<<20 {
		_ = s.authSvc.Logout(context.Background(), token)
		return "", noop, fmt.Errorf("chat session exceeds the bounded context limit")
	}

	directory, err := os.MkdirTemp("", "cuan-inbox-chat-")
	if err != nil {
		_ = s.authSvc.Logout(context.Background(), token)
		return "", noop, err
	}
	cleanup := func() {
		_ = s.authSvc.Logout(context.Background(), token)
		_ = os.RemoveAll(directory)
	}
	path := filepath.Join(directory, "session.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		cleanup()
		return "", noop, err
	}
	return path, cleanup, nil
}
