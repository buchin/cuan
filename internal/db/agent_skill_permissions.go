package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrAgentSkillPermissionInvalidInput indicates a missing agent_id or skill_id.
	ErrAgentSkillPermissionInvalidInput = errors.New("agent_id and skill_id are required")
)

// AgentSkillPermission represents a persisted per-agent skill access binding.
type AgentSkillPermission struct {
	AgentID      string    `json:"agent_id"`
	SkillID      string    `json:"skill_id"`
	Enabled      bool      `json:"enabled"`
	AllowedTools *[]string `json:"allowed_tools,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// AgentSkillPermissionRepository persists per-agent skill permissions across restarts.
type AgentSkillPermissionRepository interface {
	ListAgentSkillPermissions(ctx context.Context) ([]*AgentSkillPermission, error)
	SetAgentSkillPermission(ctx context.Context, agentID, skillID string, enabled bool) error
	BulkSetAgentSkillPermissions(ctx context.Context, perms []AgentSkillPermission) error
	DeleteSkillPermissions(ctx context.Context, skillID string) error
}

// SQLAgentSkillPermissionRepository implements AgentSkillPermissionRepository using PostgreSQL.
type SQLAgentSkillPermissionRepository struct {
	db *sql.DB
}

// NewSQLAgentSkillPermissionRepository constructs a new SQL-backed permission repository.
func NewSQLAgentSkillPermissionRepository(db *sql.DB) *SQLAgentSkillPermissionRepository {
	return &SQLAgentSkillPermissionRepository{db: db}
}

func (r *SQLAgentSkillPermissionRepository) ListAgentSkillPermissions(ctx context.Context) ([]*AgentSkillPermission, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT agent_id, skill_id, enabled, allowed_tools, updated_at
		FROM agent_skill_permissions
		ORDER BY agent_id ASC, skill_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*AgentSkillPermission
	for rows.Next() {
		var p AgentSkillPermission
		var rawAllowedTools []byte
		if err := rows.Scan(&p.AgentID, &p.SkillID, &p.Enabled, &rawAllowedTools, &p.UpdatedAt); err != nil {
			return nil, err
		}
		if rawAllowedTools != nil {
			var allowedTools []string
			if err := json.Unmarshal(rawAllowedTools, &allowedTools); err != nil {
				return nil, err
			}
			p.AllowedTools = &allowedTools
		}
		list = append(list, &p)
	}
	return list, rows.Err()
}

func (r *SQLAgentSkillPermissionRepository) SetAgentSkillPermission(ctx context.Context, agentID, skillID string, enabled bool) error {
	agentID = strings.TrimSpace(agentID)
	skillID = strings.TrimSpace(skillID)
	if agentID == "" || skillID == "" {
		return ErrAgentSkillPermissionInvalidInput
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO agent_skill_permissions (agent_id, skill_id, enabled, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (agent_id, skill_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
	`, agentID, skillID, enabled)
	return err
}

func (r *SQLAgentSkillPermissionRepository) BulkSetAgentSkillPermissions(ctx context.Context, perms []AgentSkillPermission) error {
	if len(perms) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, p := range perms {
		agentID := strings.TrimSpace(p.AgentID)
		skillID := strings.TrimSpace(p.SkillID)
		if agentID == "" || skillID == "" {
			return ErrAgentSkillPermissionInvalidInput
		}
		var allowedToolsJSON any
		if p.AllowedTools != nil {
			encoded, err := json.Marshal(*p.AllowedTools)
			if err != nil {
				return err
			}
			allowedToolsJSON = string(encoded)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_skill_permissions (agent_id, skill_id, enabled, allowed_tools, updated_at)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (agent_id, skill_id) DO UPDATE SET
				enabled = EXCLUDED.enabled,
				allowed_tools = COALESCE(EXCLUDED.allowed_tools, agent_skill_permissions.allowed_tools),
				updated_at = NOW()
		`, agentID, skillID, p.Enabled, allowedToolsJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *SQLAgentSkillPermissionRepository) DeleteSkillPermissions(ctx context.Context, skillID string) error {
	skillID = strings.TrimSpace(skillID)
	if skillID == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `DELETE FROM agent_skill_permissions WHERE skill_id = $1`, skillID)
	return err
}

// MemoryAgentSkillPermissionRepository provides an in-memory implementation for tests and local mode.
type MemoryAgentSkillPermissionRepository struct {
	mu    sync.RWMutex
	items map[string]*AgentSkillPermission
}

// NewMemoryAgentSkillPermissionRepository constructs an in-memory permission repository.
func NewMemoryAgentSkillPermissionRepository() *MemoryAgentSkillPermissionRepository {
	return &MemoryAgentSkillPermissionRepository{
		items: make(map[string]*AgentSkillPermission),
	}
}

func permCompositeKey(agentID, skillID string) string {
	return agentID + "\x00" + skillID
}

func (r *MemoryAgentSkillPermissionRepository) ListAgentSkillPermissions(_ context.Context) ([]*AgentSkillPermission, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	list := make([]*AgentSkillPermission, 0, len(r.items))
	for _, item := range r.items {
		cp := *item
		if item.AllowedTools != nil {
			allowedTools := append([]string(nil), (*item.AllowedTools)...)
			cp.AllowedTools = &allowedTools
		}
		list = append(list, &cp)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].AgentID != list[j].AgentID {
			return list[i].AgentID < list[j].AgentID
		}
		return list[i].SkillID < list[j].SkillID
	})
	return list, nil
}

func (r *MemoryAgentSkillPermissionRepository) SetAgentSkillPermission(_ context.Context, agentID, skillID string, enabled bool) error {
	agentID = strings.TrimSpace(agentID)
	skillID = strings.TrimSpace(skillID)
	if agentID == "" || skillID == "" {
		return ErrAgentSkillPermissionInvalidInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := permCompositeKey(agentID, skillID)
	item := r.items[key]
	if item == nil {
		item = &AgentSkillPermission{AgentID: agentID, SkillID: skillID}
		r.items[key] = item
	}
	item.Enabled = enabled
	item.UpdatedAt = time.Now().UTC()
	return nil
}

func (r *MemoryAgentSkillPermissionRepository) BulkSetAgentSkillPermissions(ctx context.Context, perms []AgentSkillPermission) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range perms {
		agentID := strings.TrimSpace(p.AgentID)
		skillID := strings.TrimSpace(p.SkillID)
		if agentID == "" || skillID == "" {
			return ErrAgentSkillPermissionInvalidInput
		}
		key := permCompositeKey(agentID, skillID)
		item := r.items[key]
		if item == nil {
			item = &AgentSkillPermission{AgentID: agentID, SkillID: skillID}
			r.items[key] = item
		}
		item.Enabled = p.Enabled
		if p.AllowedTools != nil {
			allowedTools := append([]string(nil), (*p.AllowedTools)...)
			item.AllowedTools = &allowedTools
		}
		item.UpdatedAt = time.Now().UTC()
	}
	return nil
}

func (r *MemoryAgentSkillPermissionRepository) DeleteSkillPermissions(_ context.Context, skillID string) error {
	skillID = strings.TrimSpace(skillID)
	if skillID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.items {
		if v.SkillID == skillID {
			delete(r.items, k)
		}
	}
	return nil
}
