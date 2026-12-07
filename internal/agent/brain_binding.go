package agent

import (
	"errors"
	"strings"
)

// ErrBrainBindingIncomplete means an agent exists but no provider account is
// bound to it, so no runtime can be leased on its behalf. Reporting it is the
// honest alternative to leasing another harness and letting the agent execute on
// a brain its owner never chose.
var ErrBrainBindingIncomplete = errors.New("this agent has no brain bound to it; reconnect the agent so Cuan can bind its own account")

// HarnessOwnsBrainAccount reports whether a harness can own a provider account
// that a runtime can be leased from. Antigravity profiles and every CLI harness
// can; a bare shell cannot.
func HarnessOwnsBrainAccount(harness string) bool {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case HarnessAGY, HarnessClaude, HarnessCodex, HarnessGrok, HarnessOpenCode, HarnessCommandCode:
		return true
	}
	return false
}

// EnsureAgentBrainBinding resolves the provider account that belongs to this
// agent and, when the owner has exactly one unbound account for that harness,
// binds it. It is idempotent: a brain already bound to this agent/connection is
// returned unchanged.
//
// The binding used to be written only on one connect path. An account
// materialised later from a saved API key (byok_opencode, seen in production)
// stayed unbound, so ProviderAccountForConnection returned "not found", the
// claim carried no account, and the runner leased any healthy brain — an
// OpenCode task then ran on the Antigravity brain. Resolving the binding here
// closes that gap for both new connections and records already on disk.
func EnsureAgentBrainBinding(owner, agentID, connectionID, harness string) (*ProviderAccount, error) {
	owner = strings.TrimSpace(owner)
	agentID = strings.TrimSpace(agentID)
	connectionID = strings.TrimSpace(connectionID)
	harness = strings.ToLower(strings.TrimSpace(harness))
	if owner == "" || agentID == "" || connectionID == "" || !HarnessOwnsBrainAccount(harness) {
		return nil, ErrBrainBindingIncomplete
	}
	if bound, err := ProviderAccountForConnection(owner, agentID, connectionID); err == nil && bound != nil {
		return bound, nil
	}

	// ListProviderAccounts may materialise accounts from saved API keys, so it
	// must run before the account lock is taken.
	candidates, err := ListProviderAccounts(owner)
	if err != nil {
		return nil, ErrBrainBindingIncomplete
	}
	unbound := make([]*ProviderAccount, 0, 1)
	for _, a := range candidates {
		if a == nil || a.Legacy || HarnessForProvider(a.Provider) != harness {
			continue
		}
		if a.AgentID == agentID && a.ConnectionID == connectionID {
			return a, nil
		}
		if a.AgentID != "" || a.ConnectionID != "" {
			continue
		}
		unbound = append(unbound, a)
	}
	// More than one unbound brain cannot be assigned by guessing: the owner must
	// say which account this agent runs on. Refusing is honest; picking one at
	// random would repeat the silent-routing bug in a new form.
	if len(unbound) != 1 {
		return nil, ErrBrainBindingIncomplete
	}
	if err := bindProviderAccountConnection(owner, unbound[0].ID, agentID, connectionID, harness); err != nil {
		return nil, ErrBrainBindingIncomplete
	}
	return GetProviderAccount(owner, unbound[0].ID)
}

// BindProviderAccountForHarness binds a brain to a connection owned by a named
// CLI harness. A connection created before the CLI had a brain (a plain conn_
// id) is still exclusive to that one agent, so it may be bound; the shared
// Antigravity identity may not.
func BindProviderAccountForHarness(owner, id, agentID, connectionID, harness string) error {
	return bindProviderAccountConnection(owner, id, agentID, connectionID, harness)
}

// bindProviderAccountConnection is the single binding writer. A connection made
// by the Add agent flow carries the conn_profile_ prefix and is dedicated by
// construction. Legacy rows (for example an OpenCode connection created before
// its API key was saved) carry a plain conn_ id but are still exclusive to one
// agent, so a CLI harness may bind to them. Antigravity keeps the strict prefix:
// its shared connection is not an identity and must never be made exclusive.
func bindProviderAccountConnection(owner, id, agentID, connectionID, harness string) error {
	accountProfileMu.Lock()
	defer accountProfileMu.Unlock()
	a, err := GetProviderAccount(owner, id)
	if err != nil {
		return err
	}
	if a.Legacy {
		return errors.New("Complete agent sign-in first")
	}
	// A CommandCode brain is created before its CLI sign-in finishes: the connect
	// call binds the brain, then the browser login writes the credential into its
	// HOME. Requiring the credential here refused the binding and the signed-in
	// brain never reached the pool. Every other brain still proves its sign-in.
	if !a.CredentialsPresent && !strings.EqualFold(a.Provider, ProviderCommandCode) {
		return errors.New("Complete agent sign-in first")
	}
	if agentID == "" || connectionID == "" {
		return errors.New("Invalid agent connection")
	}
	dedicated := strings.HasPrefix(connectionID, "conn_profile_") ||
		(harness != "" && !strings.EqualFold(harness, HarnessAGY))
	if !dedicated {
		return errors.New("Invalid agent connection")
	}
	if a.ConnectionID != "" && (a.ConnectionID != connectionID || a.AgentID != agentID) {
		return errors.New("This connection is already used by another agent")
	}
	a.AgentID = agentID
	a.ConnectionID = connectionID
	return saveProviderAccount(a)
}
