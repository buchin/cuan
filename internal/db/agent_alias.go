package db

import "strings"

// ResolveAgentAlias is the single canonical source that maps every runtime
// spelling of an agent — the public @cuan handle plus all legacy persona
// aliases (@sm, @dev, @support, @team) — to its agent row ID. Legacy personas
// are archived but stay readable forever through these aliases, so every
// consumer (server runtime, terminal, launch recovery, MCP connectors,
// diagnostics) must ask this helper instead of keeping its own copy of the
// alias list.
func ResolveAgentAlias(id string) string {
	a := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(id), "@"))
	switch a {
	case "cuan", "agent_cuan",
		"sm", "agent_sm", "scrum", "scrum_master",
		"dev", "agent_dev", "developer",
		"support", "agent_support", "cs",
		"team":
		return AgentIDCuan
	}
	if strings.HasPrefix(a, "agent_") {
		return a
	}
	return a
}

// legacyPersonaAgentIDs lists the pre-single-assistant persona rows that are
// archived (never deleted) and resolve to @cuan at runtime.
func legacyPersonaAgentIDs() []string {
	return []string{"agent_sm", "agent_dev", "agent_support"}
}

// IsLegacyPersonaID reports whether id is one of the archived legacy personas.
func IsLegacyPersonaID(id string) bool {
	for _, legacy := range legacyPersonaAgentIDs() {
		if id == legacy {
			return true
		}
	}
	return false
}

// IsArchivedBuiltinAgent reports whether id is a builtin persona row that has
// been archived; archived builtins stay runtime-readable but leave the public
// agent roster (ListAgents without an explicit status filter).
func IsArchivedBuiltinAgent(id string) bool {
	return IsLegacyPersonaID(id)
}
