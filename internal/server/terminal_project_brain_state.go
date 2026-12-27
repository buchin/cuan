package server

import (
	"context"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/terminal"
)

type projectTerminalBrainState struct {
	active             *projectTerminalBrainInfo
	preferredAccountID string
	lastStoppedID      string
	rotateOffset       int
}

func (s *Server) ensureProjectTerminalStateLocked(projID string) *projectTerminalBrainState {
	if s.projectTerminalState == nil {
		s.projectTerminalState = make(map[string]*projectTerminalBrainState)
	}
	st, ok := s.projectTerminalState[projID]
	if !ok {
		st = &projectTerminalBrainState{}
		s.projectTerminalState[projID] = st
	}
	return st
}

// boundBrainModel returns the model configured on the provider account bound
// to this agent identity. The second result reports whether such an account
// exists at all: a bound account with an empty model is an intentional Auto
// choice and still outranks the identity's stale connect-time copy.
func boundBrainModel(ownerID string, registered *db.Agent) (string, bool) {
	if registered == nil || strings.TrimSpace(ownerID) == "" {
		return "", false
	}
	acct, err := agent.ProviderAccountForConnection(ownerID, registered.ID, registered.ConnectionID)
	if err != nil || acct == nil {
		return "", false
	}
	return strings.TrimSpace(acct.ExecutionModelID()), true
}

// prepareBrainHarnessConfig writes the BYOK harness config for a leased brain
// into its profile home and returns the environment the CLI needs. It reports
// false for subscription brains (agy, Google login), which manage their own
// credentials.
func (s *Server) prepareBrainHarnessConfig(brain *agent.ProviderAccount, home, model string) ([]string, bool) {
	if brain == nil || s.AIProviderStore() == nil {
		return nil, false
	}
	provider := strings.ToLower(strings.TrimSpace(brain.Provider))
	if provider == "" || provider == "agy" || provider == "antigravity" || provider == "google" {
		return nil, false
	}
	key, err := s.AIProviderStore().GetDecryptedAPIKey(provider)
	if err != nil || key == "" {
		return nil, false
	}
	cfg := s.AIProviderStore().GetConfig(provider)
	baseURL := cfg.BaseURL
	if baseURL == "" {
		// Only providers that ship an official endpoint may default to one.
		baseURL = s.defaultEndpointForProvider(provider)
	}
	harnessModel := model
	if harnessModel == "" || harnessModel == "default" {
		harnessModel = cfg.DefaultModel
	}
	if harnessModel == "" || harnessModel == "default" {
		return nil, false
	}
	customProviderID := ""
	if strings.EqualFold(provider, agent.HarnessOpenCode) {
		customProviderID = strings.ToLower(strings.TrimSpace(brain.Label))
	}
	if err := agent.PrepareHarnessCustomConfig(provider, home, key, baseURL, harnessModel, 128000, customProviderID); err != nil {
		return nil, false
	}
	// AntigravityProfileEnvironment redirects XDG_CONFIG_HOME into the profile,
	// so OpenCode is told explicitly where its config lives rather than relying
	// on the default ~/.config path.
	customEnv := agent.HarnessCustomEnv(provider, key, baseURL, harnessModel, home, 128000)
	return customEnv, true
}

// defaultEndpointForProvider returns the official API endpoint for providers
// Cuan can address without user configuration. OpenCode deliberately has none:
// it runs on the endpoint the user supplied.
func (s *Server) defaultEndpointForProvider(provider string) string {
	switch provider {
	case "claude", "anthropic":
		return "https://api.anthropic.com"
	case "codex", "openai":
		return "https://api.openai.com/v1"
	case "grok", "xai":
		return "https://api.x.ai/v1"
	default:
		return ""
	}
}

func (s *Server) localServerBaseURL() string {
	if s != nil {
		if u := strings.TrimRight(strings.TrimSpace(s.taskAgentURL), "/"); u != "" {
			return u
		}
		if s.cfg != nil {
			if u := strings.TrimRight(strings.TrimSpace(s.cfg.RunnerServerURL), "/"); u != "" {
				return u
			}
			if port := strings.TrimSpace(s.cfg.ServerPort); port != "" {
				return "http://127.0.0.1:" + port
			}
		}
	}
	return "http://127.0.0.1:8080"
}

func (s *Server) resolveProjectTerminalAgentID(ctx context.Context, requestedAgentID string, selectedBrain *agent.ProviderAccount) string {
	if norm := mcp.NormalizeSkillAgentID(requestedAgentID); norm != "" {
		return norm
	}
	if s != nil && s.agentRepo != nil && selectedBrain != nil {
		if agents, err := s.agentRepo.ListAgents(ctx, db.AgentFilter{}); err == nil && len(agents) > 0 {
			if connID := strings.TrimSpace(selectedBrain.ConnectionID); connID != "" {
				var matched []string
				for _, a := range agents {
					if strings.TrimSpace(a.ConnectionID) == connID && strings.TrimSpace(a.ID) != "" {
						matched = append(matched, a.ID)
					}
				}
				if len(matched) == 1 {
					return matched[0]
				}
				for _, id := range matched {
					if id == "agent_cuan" {
						return id
					}
				}
			}
			provider := strings.ToLower(strings.TrimSpace(selectedBrain.Provider))
			if provider != "" && provider != "agy" && provider != "antigravity" && provider != "google" {
				var matched []string
				for _, a := range agents {
					if strings.EqualFold(strings.TrimSpace(a.Harness), provider) || strings.EqualFold(strings.TrimSpace(a.Provider), provider) {
						matched = append(matched, a.ID)
					}
				}
				if len(matched) == 1 {
					return matched[0]
				}
			}
		}
	}
	if selectedBrain != nil {
		switch strings.ToLower(strings.TrimSpace(selectedBrain.Provider)) {
		case "commandcode":
			return "agent_cc"
		case agent.ProviderOpenCode:
			return "agent_opencode"
		}
	}
	return "agent_cuan"
}

func (s *Server) projectTerminalMCPEnv(ctx context.Context, ownerID, home string, selectedBrain *agent.ProviderAccount, requestedAgentID string) []string {
	if s == nil {
		return nil
	}
	harness := ""
	if selectedBrain != nil {
		harness = selectedBrain.Provider
	}
	termAgentID := s.resolveProjectTerminalAgentID(ctx, requestedAgentID, selectedBrain)
	apiURL := s.localServerBaseURL()

	mcpEnv := map[string]string{
		"CUAN_API_URL":  apiURL,
		"CUAN_AGENT_ID": termAgentID,
	}
	out := []string{
		"CUAN_API_URL=" + apiURL,
		"CUAN_AGENT_ID=" + termAgentID,
	}
	if ownerID != "" && s.authSvc != nil {
		if token, err := s.authSvc.IssueEphemeralSession(ctx, ownerID, 7*24*time.Hour); err == nil && strings.TrimSpace(token) != "" {
			mcpEnv["CUAN_AUTH_TOKEN"] = token
			out = append(out, "CUAN_AUTH_TOKEN="+token)
		}
	}
	if strings.TrimSpace(home) != "" && db.NormalizeHarness(harness, "") != agent.HarnessCodex {
		cuanBin := agent.ResolveCuanMCPBinary()
		_ = agent.EnsureHarnessMCPConfig(harness, home, cuanBin, []string{"mcp"}, mcpEnv)
	}
	return out
}

// projectTerminalBrainInfo returns the brain a project terminal currently serves.
func (s *Server) projectTerminalBrainInfo(projID string) *projectTerminalBrainInfo {
	if projID == "" {
		return nil
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	if st, ok := s.projectTerminalState[projID]; ok && st.active != nil {
		copyInfo := *st.active
		return &copyInfo
	}
	return nil
}

// projectTerminalWantsGitLaunch reports whether a launch today would carry
// the Owner-authorized Git tools for this brain: a signed-in owner, a Codex
// brain, and a resolvable owner commit identity (the same conditions the
// launch path checks before setting CUAN_PROJECT_TERMINAL_GIT=1).
func projectTerminalWantsGitLaunch(ownerID, provider string, identityOK bool) bool {
	return ownerID != "" && identityOK && db.NormalizeHarness(provider, "") == agent.HarnessCodex
}

// projectTerminalGitIdentityOK probes the launch-time identity condition
// without mutating anything. It fails closed on error: during a database
// outage the caller keeps the live session instead of churning terminals.
func (s *Server) projectTerminalGitIdentityOK(ctx context.Context, ownerID string) bool {
	if s == nil || s.authSvc == nil || ownerID == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := s.taskCommitEnvironment(ctx, ownerID)
	return err == nil
}

// projectTerminalGitLaunchStale reports whether the live session was launched
// without the Git approvals a Codex launch today would carry. Persistent
// terminals freeze their launch capabilities into the agent process and
// survive deploys, so a session started before the Git tools (or downgraded
// when its launch-time identity check failed) could never publish a branch:
// shell Git is sandbox-blocked and the MCP tools stay unapproved. Such a
// session must be replaced on attach so the relaunch gains the approvals.
// Sessions already launched with Git, non-Codex sessions, and moments when
// the identity cannot be proven are left attached.
func (s *Server) projectTerminalGitLaunchStale(ctx context.Context, routingKey, ownerID string, launchedGitEnabled bool) bool {
	return s.projectTerminalSessionGitLaunchStale(ctx, routingKey, ownerID, launchedGitEnabled, "")
}

// projectTerminalSessionGitLaunchStale is projectTerminalGitLaunchStale with
// the live session's own harness as ground truth. sessionProvider comes from
// the session being attached (its run history command, or the worker meta
// provider) and wins over the brain recorded for the routing key: that record
// describes the project-wide terminal, so after a restart, or when a
// dedicated task runs a different harness than the project-wide terminal, it
// can name the wrong brain for the session actually being attached.
func (s *Server) projectTerminalSessionGitLaunchStale(ctx context.Context, routingKey, ownerID string, launchedGitEnabled bool, sessionProvider string) bool {
	if launchedGitEnabled || ownerID == "" {
		return false
	}
	provider := strings.TrimSpace(sessionProvider)
	if provider == "" {
		if active := s.activeProjectTerminalBrain(routingKey); active != nil {
			provider = active.Provider
		}
	}
	if db.NormalizeHarness(provider, "") != agent.HarnessCodex {
		return false
	}
	return projectTerminalWantsGitLaunch(ownerID, provider, s.projectTerminalGitIdentityOK(ctx, ownerID))
}

// projectTerminalReplaceAllowed is a churn circuit breaker for session
// replacement on attach. A requested-vs-recorded brain mismatch that the
// spawn path cannot satisfy (the requested brain is unleaseable, so every
// spawn legitimately lands on another brain) would otherwise replace the
// session on every attach: each cycle terminates and respawns the harness,
// which never paints and leaks processes while the terminal sits on
// "Preparing" forever. Legitimate Owner-driven switches are human-paced
// and unaffected by a 3s window.
func (s *Server) projectTerminalReplaceAllowed(sessionKey string) bool {
	if sessionKey == "" {
		return true
	}
	s.projectTerminalReplaceMu.Lock()
	defer s.projectTerminalReplaceMu.Unlock()
	if s.projectTerminalLastReplace == nil {
		s.projectTerminalLastReplace = make(map[string]time.Time)
	}
	if last, ok := s.projectTerminalLastReplace[sessionKey]; ok && time.Since(last) < 3*time.Second {
		return false
	}
	s.projectTerminalLastReplace[sessionKey] = time.Now()
	return true
}

// projectTerminalBelongsToAnotherBrain reports whether the live project
// terminal belongs to a brain other than the requested one. A terminal with no
// recorded brain (e.g. an unowned session) cannot be proven to belong to the
// requested brain, so it is replaced too. An empty request keeps the default
// attach behaviour.
func (s *Server) projectTerminalBelongsToAnotherBrain(projID, requestedAccountID string) bool {
	if requestedAccountID == "" {
		return false
	}
	active := s.activeProjectTerminalBrain(projID)
	if active == nil || active.AccountID == "" {
		return true
	}
	return active.AccountID != requestedAccountID
}

func (s *Server) recordProjectTerminalBrain(projID string, brain *agent.ProviderAccount, model string) {
	if projID == "" {
		return
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	if brain == nil {
		st.active = nil
		return
	}
	st.active = &projectTerminalBrainInfo{
		AccountID:    brain.ID,
		AccountLabel: brain.Label,
		ModelID:      model,
		Provider:     brain.Provider,
	}
}

func (s *Server) setProjectTerminalPreferredBrain(projID string, brain *agent.ProviderAccount, model string) {
	if projID == "" || brain == nil {
		return
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	st.preferredAccountID = brain.ID
	st.active = &projectTerminalBrainInfo{
		AccountID:    brain.ID,
		AccountLabel: brain.Label,
		ModelID:      model,
		Provider:     brain.Provider,
	}
}

func (s *Server) markProjectTerminalStopped(projID string) {
	if projID == "" {
		return
	}
	meta, hasMeta := terminal.ReadProjectWorkerMeta(projID)
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	if st.active != nil && st.active.AccountID != "" {
		st.lastStoppedID = st.active.AccountID
	} else if hasMeta && meta.AccountID != "" {
		st.lastStoppedID = meta.AccountID
	}
	st.active = nil
	st.preferredAccountID = ""
	st.rotateOffset++
}

func (s *Server) bumpProjectTerminalRotateOffset(projID string) int {
	if projID == "" {
		return 0
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st := s.ensureProjectTerminalStateLocked(projID)
	st.rotateOffset++
	return st.rotateOffset
}

func (s *Server) consumeProjectTerminalPreference(projID string) (preferredAccountID, lastStoppedID string, rotateOffset int) {
	if projID == "" {
		return "", "", 0
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	st, ok := s.projectTerminalState[projID]
	if !ok {
		return "", "", 0
	}
	preferredAccountID = st.preferredAccountID
	st.preferredAccountID = ""
	return preferredAccountID, st.lastStoppedID, st.rotateOffset
}

func (s *Server) activeProjectTerminalBrain(projID string) *projectTerminalBrainInfo {
	if projID == "" {
		return nil
	}
	if meta, ok := terminal.ReadProjectWorkerMeta(projID); ok && (meta.AccountID != "" || meta.ModelID != "") {
		return &projectTerminalBrainInfo{
			AccountID:    meta.AccountID,
			AccountLabel: meta.AccountLabel,
			ModelID:      meta.ModelID,
			Provider:     meta.Provider,
		}
	}
	s.projectTerminalMu.Lock()
	defer s.projectTerminalMu.Unlock()
	if st, ok := s.projectTerminalState[projID]; ok && st.active != nil {
		copyInfo := *st.active
		return &copyInfo
	}
	return nil
}
