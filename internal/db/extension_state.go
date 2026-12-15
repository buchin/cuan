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

// ExtensionState is the host-owned lifecycle state of one registered extension.
// ProjectID is empty for the installation-wide default and set when a project
// overrides event delivery.
type ExtensionState struct {
	ExtensionID string          `json:"extension_id"`
	ProjectID   string          `json:"project_id"`
	Enabled     bool            `json:"enabled"`
	Config      json.RawMessage `json:"config,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type ExtensionStateRepository interface {
	ListExtensionStates(ctx context.Context) ([]ExtensionState, error)
	GetExtensionState(ctx context.Context, extensionID, projectID string) (*ExtensionState, error)
	UpsertExtensionState(ctx context.Context, state *ExtensionState) error
}

var ErrExtensionStateNotFound = errors.New("extension state not found")

type SQLExtensionStateRepository struct{ db *sql.DB }

func NewSQLExtensionStateRepository(db *sql.DB) *SQLExtensionStateRepository {
	return &SQLExtensionStateRepository{db: db}
}

func (r *SQLExtensionStateRepository) ListExtensionStates(ctx context.Context) ([]ExtensionState, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT extension_id, project_id, enabled, config, updated_at FROM extension_states ORDER BY extension_id, project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExtensionState{}
	for rows.Next() {
		var state ExtensionState
		var raw []byte
		if err := rows.Scan(&state.ExtensionID, &state.ProjectID, &state.Enabled, &raw, &state.UpdatedAt); err != nil {
			return nil, err
		}
		state.Config = json.RawMessage(raw)
		out = append(out, state)
	}
	return out, rows.Err()
}

func (r *SQLExtensionStateRepository) GetExtensionState(ctx context.Context, extensionID, projectID string) (*ExtensionState, error) {
	var state ExtensionState
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT extension_id, project_id, enabled, config, updated_at FROM extension_states WHERE extension_id = $1 AND project_id = $2`, extensionID, projectID).
		Scan(&state.ExtensionID, &state.ProjectID, &state.Enabled, &raw, &state.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrExtensionStateNotFound
	}
	if err != nil {
		return nil, err
	}
	state.Config = json.RawMessage(raw)
	return &state, nil
}

func (r *SQLExtensionStateRepository) UpsertExtensionState(ctx context.Context, state *ExtensionState) error {
	if state == nil || strings.TrimSpace(state.ExtensionID) == "" {
		return errors.New("extension id is required")
	}
	config := state.Config
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	if !json.Valid(config) {
		return errors.New("extension config must be valid JSON")
	}
	state.UpdatedAt = time.Now().UTC()
	_, err := r.db.ExecContext(ctx, `INSERT INTO extension_states (extension_id, project_id, enabled, config, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (extension_id, project_id) DO UPDATE SET enabled = EXCLUDED.enabled, config = EXCLUDED.config, updated_at = EXCLUDED.updated_at`,
		state.ExtensionID, state.ProjectID, state.Enabled, []byte(config), state.UpdatedAt)
	return err
}

type MemoryExtensionStateRepository struct {
	mu     sync.RWMutex
	states map[string]ExtensionState
}

func NewMemoryExtensionStateRepository() *MemoryExtensionStateRepository {
	return &MemoryExtensionStateRepository{states: map[string]ExtensionState{}}
}

func extensionStateKey(extensionID, projectID string) string {
	return extensionID + "\x00" + projectID
}

func (m *MemoryExtensionStateRepository) ListExtensionStates(ctx context.Context) ([]ExtensionState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ExtensionState, 0, len(m.states))
	for _, state := range m.states {
		copy := state
		copy.Config = append(json.RawMessage{}, state.Config...)
		out = append(out, copy)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExtensionID != out[j].ExtensionID {
			return out[i].ExtensionID < out[j].ExtensionID
		}
		return out[i].ProjectID < out[j].ProjectID
	})
	return out, nil
}

func (m *MemoryExtensionStateRepository) GetExtensionState(ctx context.Context, extensionID, projectID string) (*ExtensionState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[extensionStateKey(extensionID, projectID)]
	if !ok {
		return nil, ErrExtensionStateNotFound
	}
	copy := state
	copy.Config = append(json.RawMessage{}, state.Config...)
	return &copy, nil
}

func (m *MemoryExtensionStateRepository) UpsertExtensionState(ctx context.Context, state *ExtensionState) error {
	if state == nil || strings.TrimSpace(state.ExtensionID) == "" {
		return errors.New("extension id is required")
	}
	config := state.Config
	if len(config) == 0 {
		config = json.RawMessage(`{}`)
	}
	if !json.Valid(config) {
		return errors.New("extension config must be valid JSON")
	}
	copy := *state
	copy.Config = append(json.RawMessage{}, config...)
	copy.UpdatedAt = time.Now().UTC()
	state.UpdatedAt = copy.UpdatedAt
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states[extensionStateKey(copy.ExtensionID, copy.ProjectID)] = copy
	return nil
}
