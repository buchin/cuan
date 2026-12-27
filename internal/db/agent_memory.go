package db

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Thread-Safe In-Memory Store
// ============================================================================

type MemoryAgentRepository struct {
	mu          sync.RWMutex
	agents      map[string]*Agent
	connections map[string]*AgentConnection
}

// NewMemoryAgentRepository creates a new thread-safe in-memory AgentRepository.
func NewMemoryAgentRepository() *MemoryAgentRepository {
	return &MemoryAgentRepository{
		agents:      make(map[string]*Agent),
		connections: make(map[string]*AgentConnection),
	}
}

func (m *MemoryAgentRepository) CreateAgent(_ context.Context, agent *Agent) error {
	if agent == nil {
		return errors.New("agent cannot be nil")
	}
	if strings.TrimSpace(agent.Name) == "" {
		return ErrEmptyAgentName
	}
	if strings.TrimSpace(agent.Provider) == "" {
		if strings.TrimSpace(agent.Harness) != "" {
			agent.Provider = agent.Harness
		} else {
			agent.Provider = DefaultAgentProvider
		}
	}
	if strings.TrimSpace(agent.Harness) == "" {
		if agent.Provider != DefaultAgentProvider {
			agent.Harness = agent.Provider
		} else {
			agent.Harness = "agy"
		}
	}
	if strings.TrimSpace(agent.ConnectionID) != "" {
		if agent.ModelID != "" && agent.ModelID != agent.ConnectionID && !strings.HasPrefix(agent.ModelID, "conn_") {
			agent.ModelID = agent.ConnectionID + "#" + agent.ModelID
		} else if agent.ModelID == "" || agent.ModelID == DefaultAgentModelID {
			agent.ModelID = agent.ConnectionID
		}
	}
	if agent.Status == "" {
		if agent.Enabled {
			agent.Status = AgentStatusActive
		} else {
			agent.Status = AgentStatusInactive
		}
	}
	normStatus, err := NormalizeAgentStatus(agent.Status)
	if err != nil {
		return err
	}
	agent.Status = normStatus
	agent.Enabled = (normStatus == AgentStatusActive)

	if strings.TrimSpace(agent.ID) == "" {
		agent.ID = GenerateUUID()
	}
	if strings.TrimSpace(agent.ModelID) == "" {
		agent.ModelID = DefaultAgentModelID
	}
	if strings.TrimSpace(agent.Provider) == "" {
		agent.Provider = DefaultAgentProvider
	}

	now := time.Now().UTC()
	if agent.CreatedAt.IsZero() {
		agent.CreatedAt = now
	}
	if agent.UpdatedAt.IsZero() {
		agent.UpdatedAt = now
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.agents[agent.ID]; exists {
		return ErrDuplicateAgent
	}
	m.agents[agent.ID] = agent.Clone()
	return nil
}

// HasAgentRow reports whether a row with exactly this ID exists, ignoring the
// alias/projection fallbacks in GetAgentByID. EnsureBuiltinAgents uses it to
// tell "seed missing" from "update existing" instead of trusting the
// projection returned by GetAgentByID.
func (m *MemoryAgentRepository) HasAgentRow(_ context.Context, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, exists := m.agents[id]
	return exists
}

// GetAgentByRowID returns the raw row stored under exactly this ID, without
// the alias fallbacks of GetAgentByID.
func (m *MemoryAgentRepository) GetAgentByRowID(_ context.Context, id string) (*Agent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, exists := m.agents[id]
	if !exists {
		return nil, ErrAgentNotFound
	}
	return a.Clone(), nil
}

func (m *MemoryAgentRepository) GetAgentByID(_ context.Context, id string) (*Agent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, exists := m.agents[id]
	if !exists {
		// Canonical alias resolution: every legacy spelling is a runtime alias
		// of the single public assistant.
		cleanID := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(id), "@"))
		if ResolveAgentAlias(cleanID) == AgentIDCuan {
			if canonical, ok := m.agents[AgentIDCuan]; ok {
				return canonical.Clone(), nil
			}
			return &Agent{ID: AgentIDCuan, Name: DefaultAgentHandle, Harness: "agy", Provider: "agy", Enabled: true, Status: AgentStatusActive}, nil
		}
		if !strings.HasPrefix(cleanID, "agent_") && cleanID != "" {
			if prefixed, ok := m.agents["agent_"+cleanID]; ok {
				return prefixed.Clone(), nil
			}
		}
		return nil, ErrAgentNotFound
	}
	return a.Clone(), nil
}

func (m *MemoryAgentRepository) ListAgents(_ context.Context, filter AgentFilter) ([]Agent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []Agent
	search := strings.ToLower(strings.TrimSpace(filter.Search))

	for _, a := range m.agents {
		if filter.Provider != "" && !strings.EqualFold(a.Provider, filter.Provider) {
			continue
		}
		if filter.Status != "" {
			if !strings.EqualFold(a.Status, filter.Status) {
				continue
			}
		} else if IsArchivedBuiltinAgent(a.ID) && a.Status == AgentStatusArchived {
			// Archived legacy personas are runtime-readable but not public roster.
			continue
		}
		if filter.Role != "" && !strings.EqualFold(a.Role, filter.Role) {
			continue
		}
		if search != "" {
			nameMatch := strings.Contains(strings.ToLower(a.Name), search)
			roleMatch := strings.Contains(strings.ToLower(a.Role), search)
			promptMatch := strings.Contains(strings.ToLower(a.SystemPrompt), search)
			if !nameMatch && !roleMatch && !promptMatch {
				continue
			}
		}
		list = append(list, *a.Clone())
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID > list[j].ID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})

	if filter.Offset > 0 {
		if filter.Offset >= len(list) {
			return []Agent{}, nil
		}
		list = list[filter.Offset:]
	}
	if filter.Limit > 0 && len(list) > filter.Limit {
		list = list[:filter.Limit]
	}

	return list, nil
}

func (m *MemoryAgentRepository) UpdateAgent(_ context.Context, agent *Agent) error {
	if agent == nil {
		return errors.New("agent cannot be nil")
	}
	if strings.TrimSpace(agent.Name) == "" {
		return ErrEmptyAgentName
	}
	if agent.Status == "" {
		if agent.Enabled {
			agent.Status = AgentStatusActive
		} else {
			agent.Status = AgentStatusInactive
		}
	}
	normStatus, err := NormalizeAgentStatus(agent.Status)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.agents[agent.ID]
	if !exists {
		return ErrAgentNotFound
	}

	existing.Name = agent.Name
	if strings.TrimSpace(agent.Harness) != "" {
		existing.Harness = agent.Harness
		existing.Provider = agent.Harness
	}
	if strings.TrimSpace(agent.ConnectionID) != "" {
		existing.ConnectionID = agent.ConnectionID
	}
	existing.Enabled = (normStatus == AgentStatusActive)
	existing.Avatar = agent.Avatar
	existing.Role = agent.Role
	existing.SystemPrompt = agent.SystemPrompt
	if strings.TrimSpace(agent.ConnectionID) != "" {
		existing.ConnectionID = agent.ConnectionID
	}
	if strings.TrimSpace(agent.ModelID) != "" {
		existing.ModelID = agent.ModelID
	}
	existing.FallbackModelID = agent.FallbackModelID
	if agent.Temperature != nil {
		tVal := *agent.Temperature
		existing.Temperature = &tVal
	} else {
		existing.Temperature = nil
	}
	if agent.TokenBudget != nil {
		bVal := *agent.TokenBudget
		existing.TokenBudget = &bVal
	} else {
		existing.TokenBudget = nil
	}
	if strings.TrimSpace(agent.Provider) != "" {
		existing.Provider = agent.Provider
	}
	existing.Status = normStatus
	existing.UpdatedAt = time.Now().UTC()

	return nil
}

func (m *MemoryAgentRepository) DeleteAgent(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.agents[id]; !exists {
		return ErrAgentNotFound
	}
	delete(m.agents, id)
	return nil
}

func (m *MemoryAgentRepository) CountAgents(_ context.Context, filter AgentFilter) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	count := 0
	search := strings.ToLower(strings.TrimSpace(filter.Search))

	for _, a := range m.agents {
		if filter.Provider != "" && !strings.EqualFold(a.Provider, filter.Provider) {
			continue
		}
		if filter.Status != "" && !strings.EqualFold(a.Status, filter.Status) {
			continue
		}
		if filter.Role != "" && !strings.EqualFold(a.Role, filter.Role) {
			continue
		}
		if search != "" {
			nameMatch := strings.Contains(strings.ToLower(a.Name), search)
			roleMatch := strings.Contains(strings.ToLower(a.Role), search)
			promptMatch := strings.Contains(strings.ToLower(a.SystemPrompt), search)
			if !nameMatch && !roleMatch && !promptMatch {
				continue
			}
		}
		count++
	}
	return count, nil
}

func (m *MemoryAgentRepository) CreateConnection(_ context.Context, conn *AgentConnection) error {
	if conn == nil {
		return errors.New("connection cannot be nil")
	}
	if strings.TrimSpace(conn.UserID) == "" {
		return ErrEmptyUserID
	}
	normStatus, err := NormalizeConnectionStatus(conn.Status)
	if err != nil {
		return err
	}
	conn.Status = normStatus

	if strings.TrimSpace(conn.ID) == "" {
		conn.ID = GenerateUUID()
	}
	if strings.TrimSpace(conn.Provider) == "" {
		conn.Provider = DefaultConnectionProvider
	}

	now := time.Now().UTC()
	if conn.CreatedAt.IsZero() {
		conn.CreatedAt = now
	}
	if conn.UpdatedAt.IsZero() {
		conn.UpdatedAt = now
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.connections[conn.ID]; exists {
		return ErrDuplicateConnection
	}
	m.connections[conn.ID] = conn.Clone()
	return nil
}

func (m *MemoryAgentRepository) GetConnectionByID(_ context.Context, id string) (*AgentConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, exists := m.connections[id]
	if !exists {
		return nil, ErrAgentConnectionNotFound
	}
	return c.Clone(), nil
}

func (m *MemoryAgentRepository) GetConnectionByUserAndProvider(_ context.Context, userID, provider string) (*AgentConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var matches []*AgentConnection
	for _, c := range m.connections {
		if c.UserID == userID && strings.EqualFold(c.Provider, provider) {
			matches = append(matches, c.Clone())
		}
	}
	if len(matches) == 0 {
		return nil, ErrAgentConnectionNotFound
	}

	sort.Slice(matches, func(i, j int) bool {
		return matches[i].CreatedAt.After(matches[j].CreatedAt)
	})
	return matches[0], nil
}

func (m *MemoryAgentRepository) ListConnections(_ context.Context, filter AgentConnectionFilter) ([]AgentConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []AgentConnection
	for _, c := range m.connections {
		if filter.UserID != "" && c.UserID != filter.UserID {
			continue
		}
		if filter.Provider != "" && !strings.EqualFold(c.Provider, filter.Provider) {
			continue
		}
		if filter.Status != "" && !strings.EqualFold(c.Status, filter.Status) {
			continue
		}
		list = append(list, *c.Clone())
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID > list[j].ID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})

	if filter.Offset > 0 {
		if filter.Offset >= len(list) {
			return []AgentConnection{}, nil
		}
		list = list[filter.Offset:]
	}
	if filter.Limit > 0 && len(list) > filter.Limit {
		list = list[:filter.Limit]
	}

	return list, nil
}

func (m *MemoryAgentRepository) UpdateConnection(_ context.Context, conn *AgentConnection) error {
	if conn == nil {
		return errors.New("connection cannot be nil")
	}
	normStatus, err := NormalizeConnectionStatus(conn.Status)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.connections[conn.ID]
	if !exists {
		return ErrAgentConnectionNotFound
	}

	if strings.TrimSpace(conn.Provider) != "" {
		existing.Provider = conn.Provider
	}
	existing.CredentialsEncrypted = conn.CredentialsEncrypted
	existing.PlanHint = conn.PlanHint
	existing.Status = normStatus
	existing.UpdatedAt = time.Now().UTC()

	return nil
}

func (m *MemoryAgentRepository) DeleteConnection(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.connections[id]; !exists {
		return ErrAgentConnectionNotFound
	}
	delete(m.connections, id)
	return nil
}

func (m *MemoryAgentRepository) CountConnections(_ context.Context, filter AgentConnectionFilter) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	count := 0
	for _, c := range m.connections {
		if filter.UserID != "" && c.UserID != filter.UserID {
			continue
		}
		if filter.Provider != "" && !strings.EqualFold(c.Provider, filter.Provider) {
			continue
		}
		if filter.Status != "" && !strings.EqualFold(c.Status, filter.Status) {
			continue
		}
		count++
	}
	return count, nil
}

// EnsureBuiltinAgents checks and seeds the default builtin agents (@cuan, @sm, @dev, @support)
// with sensible model configurations if they do not yet exist in the repository.
// @cuan acts as the primary Single Agent Facade.
// EnsureBuiltinAgents seeds the single public assistant @cuan and archives the
// legacy persona rows. It NEVER deletes and never re-activates an archived
// builtin on restart: the legacy personas live on as runtime aliases of @cuan,
// and their historical references (tasks, launches, rooms) stay intact.
func EnsureBuiltinAgents(ctx context.Context, repo AgentRepository) error {
	if repo == nil {
		return nil
	}
	defaultCuanTemp := 0.7
	defaultCuanBudget := 8192

	builtin := &Agent{
		ID:              AgentIDCuan,
		Name:            DefaultAgentHandle,
		Role:            "Cuan Universal Assistant",
		SystemPrompt:    "You are @cuan, the universal AI assistant for Cuan. You assist users with operations, customer support, task management, code implementation, and business automation. You communicate warmly, concisely, and effectively without technical jargon. You have full access to platform tools and orchestrate execution seamlessly across available engines.",
		ModelID:         "gemini-1.5-pro",
		FallbackModelID: "gemini-1.5-flash",
		Temperature:     &defaultCuanTemp,
		TokenBudget:     &defaultCuanBudget,
		Harness:         "agy",
		Provider:        "google",
		Status:          AgentStatusActive,
		Enabled:         true,
	}

	if !repo.HasAgentRow(ctx, builtin.ID) {
		if errCreate := repo.CreateAgent(ctx, builtin); errCreate != nil && !errors.Is(errCreate, ErrDuplicateAgent) {
			return fmt.Errorf("ensure builtin @cuan agent: %w", errCreate)
		}
	} else if existing, err := repo.GetAgentByID(ctx, builtin.ID); err == nil && existing != nil {
		if existing.FallbackModelID == "" && builtin.FallbackModelID != "" {
			existing.FallbackModelID = builtin.FallbackModelID
		}
		if existing.Temperature == nil && builtin.Temperature != nil {
			existing.Temperature = builtin.Temperature
		}
		if existing.TokenBudget == nil && builtin.TokenBudget != nil {
			existing.TokenBudget = builtin.TokenBudget
		}
		if existing.Status != AgentStatusActive {
			existing.Status = AgentStatusActive
			existing.Enabled = true
		}
		if errUpdate := repo.UpdateAgent(ctx, existing); errUpdate != nil && !errors.Is(errUpdate, ErrAgentNotFound) {
			return fmt.Errorf("ensure builtin @cuan agent: %w", errUpdate)
		}
	}

	// Legacy personas are archived, never deleted: restarts must not re-activate
	// them and historical references keep resolving through runtime aliases.
	// The row must be read raw (GetAgentByRowID), not through GetAgentByID:
	// the alias projection resolves every legacy ID onto @cuan, so the archived
	// branch used to see agent_cuan and skip this work entirely on SQL storage.
	for _, id := range legacyPersonaAgentIDs() {
		a, err := repo.GetAgentByRowID(ctx, id)
		if err != nil || a == nil || a.ID != id || a.Status != AgentStatusActive {
			continue
		}
		a.Status = AgentStatusArchived
		if errUpdate := repo.UpdateAgent(ctx, a); errUpdate != nil && !errors.Is(errUpdate, ErrAgentNotFound) {
			return fmt.Errorf("archive legacy persona %s: %w", id, errUpdate)
		}
	}
	return nil
}
