package db

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// MemoryWordPressRepository implements WordPressRepository with an in-memory thread-safe map.
type MemoryWordPressRepository struct {
	mu           sync.RWMutex
	deployments  map[string]*WordPressDeployment
	pluginThemes map[string]*WordPressPluginTheme
	actions      map[string]*WordPressWebmasterAction
}

// NewMemoryWordPressRepository constructs a new MemoryWordPressRepository.
func NewMemoryWordPressRepository() *MemoryWordPressRepository {
	return &MemoryWordPressRepository{
		deployments:  make(map[string]*WordPressDeployment),
		pluginThemes: make(map[string]*WordPressPluginTheme),
		actions:      make(map[string]*WordPressWebmasterAction),
	}
}

func (m *MemoryWordPressRepository) CreateDeployment(ctx context.Context, dep *WordPressDeployment) error {
	if dep == nil {
		return errors.New("wordpress deployment cannot be nil")
	}
	if strings.TrimSpace(dep.ProjectID) == "" {
		return ErrEmptyWordPressProjectID
	}
	if strings.TrimSpace(dep.SiteTitle) == "" {
		return ErrEmptyWordPressSiteTitle
	}
	if strings.TrimSpace(dep.AdminEmail) == "" {
		return ErrEmptyWordPressAdminEmail
	}
	if strings.TrimSpace(dep.AdminUsername) == "" {
		return ErrEmptyWordPressAdminUsername
	}
	if strings.TrimSpace(dep.Domain) == "" {
		return ErrEmptyWordPressDomain
	}

	normStatus, err := NormalizeWPStatus(dep.Status)
	if err != nil {
		return err
	}
	dep.Status = normStatus

	normHealth, err := NormalizeWPHealthStatus(dep.HealthStatus)
	if err != nil {
		return err
	}
	dep.HealthStatus = normHealth

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(dep.ID) == "" {
		dep.ID = GenerateUUID()
	}
	if strings.TrimSpace(dep.DBHost) == "" {
		dep.DBHost = "127.0.0.1"
	}
	if dep.DBPort <= 0 {
		dep.DBPort = 3306
	}
	if strings.TrimSpace(dep.TablePrefix) == "" {
		dep.TablePrefix = "wp_"
	}
	if strings.TrimSpace(dep.WPVersion) == "" {
		dep.WPVersion = "latest"
	}
	if strings.TrimSpace(dep.PermalinkStructure) == "" {
		dep.PermalinkStructure = "/%postname%/"
	}

	now := time.Now().UTC()
	if dep.CreatedAt.IsZero() {
		dep.CreatedAt = now
	}
	dep.UpdatedAt = now

	cp := *dep
	m.deployments[dep.ID] = &cp
	return nil
}

func (m *MemoryWordPressRepository) GetDeploymentByID(ctx context.Context, id string) (*WordPressDeployment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	dep, exists := m.deployments[id]
	if !exists {
		return nil, ErrWordPressDeploymentNotFound
	}
	cp := *dep
	return &cp, nil
}

func (m *MemoryWordPressRepository) GetDeploymentByProjectID(ctx context.Context, projectID string) (*WordPressDeployment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var latest *WordPressDeployment
	for _, dep := range m.deployments {
		if dep.ProjectID == projectID {
			if latest == nil || dep.CreatedAt.After(latest.CreatedAt) {
				latest = dep
			}
		}
	}
	if latest == nil {
		return nil, ErrWordPressDeploymentNotFound
	}
	cp := *latest
	return &cp, nil
}

func (m *MemoryWordPressRepository) ListDeployments(ctx context.Context) ([]*WordPressDeployment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []*WordPressDeployment
	for _, dep := range m.deployments {
		cp := *dep
		list = append(list, &cp)
	}
	return list, nil
}

func (m *MemoryWordPressRepository) ListDeploymentsByProjectID(ctx context.Context, projectID string) ([]*WordPressDeployment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []*WordPressDeployment
	for _, dep := range m.deployments {
		if dep.ProjectID == projectID {
			cp := *dep
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *MemoryWordPressRepository) UpdateDeployment(ctx context.Context, dep *WordPressDeployment) error {
	if dep == nil {
		return errors.New("wordpress deployment cannot be nil")
	}
	if strings.TrimSpace(dep.ID) == "" {
		return ErrEmptyWordPressDeploymentID
	}
	normStatus, err := NormalizeWPStatus(dep.Status)
	if err != nil {
		return err
	}
	dep.Status = normStatus

	normHealth, err := NormalizeWPHealthStatus(dep.HealthStatus)
	if err != nil {
		return err
	}
	dep.HealthStatus = normHealth

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.deployments[dep.ID]
	if !exists {
		return ErrWordPressDeploymentNotFound
	}

	dep.CreatedAt = existing.CreatedAt
	dep.UpdatedAt = time.Now().UTC()

	cp := *dep
	m.deployments[dep.ID] = &cp
	return nil
}

func (m *MemoryWordPressRepository) UpdateDeploymentStatus(ctx context.Context, id, status string) error {
	normStatus, err := NormalizeWPStatus(status)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.deployments[id]
	if !exists {
		return ErrWordPressDeploymentNotFound
	}
	existing.Status = normStatus
	existing.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *MemoryWordPressRepository) UpdateDeploymentHealth(ctx context.Context, id, healthStatus string) error {
	normHealth, err := NormalizeWPHealthStatus(healthStatus)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.deployments[id]
	if !exists {
		return ErrWordPressDeploymentNotFound
	}
	existing.HealthStatus = normHealth
	existing.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *MemoryWordPressRepository) DeleteDeployment(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.deployments[id]; !exists {
		return ErrWordPressDeploymentNotFound
	}
	delete(m.deployments, id)

	// Cascade delete plugins/themes and actions for this deployment
	for ptID, pt := range m.pluginThemes {
		if pt.DeploymentID == id {
			delete(m.pluginThemes, ptID)
		}
	}
	for actID, act := range m.actions {
		if act.DeploymentID == id {
			delete(m.actions, actID)
		}
	}
	return nil
}

func (m *MemoryWordPressRepository) CreatePluginTheme(ctx context.Context, pt *WordPressPluginTheme) error {
	if pt == nil {
		return errors.New("plugin/theme item cannot be nil")
	}
	if strings.TrimSpace(pt.DeploymentID) == "" {
		return ErrEmptyWordPressDeploymentID
	}
	if strings.TrimSpace(pt.Slug) == "" {
		return ErrEmptyWordPressPluginSlug
	}
	if strings.TrimSpace(pt.Name) == "" {
		return ErrEmptyWordPressPluginName
	}
	normKind, err := NormalizePluginThemeKind(pt.Kind)
	if err != nil {
		return err
	}
	pt.Kind = normKind

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(pt.ID) == "" {
		pt.ID = GenerateUUID()
	}
	if pt.InstalledAt.IsZero() {
		pt.InstalledAt = time.Now().UTC()
	}

	cp := *pt
	m.pluginThemes[pt.ID] = &cp
	return nil
}

func (m *MemoryWordPressRepository) GetPluginThemeByID(ctx context.Context, id string) (*WordPressPluginTheme, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pt, exists := m.pluginThemes[id]
	if !exists {
		return nil, ErrWordPressPluginThemeNotFound
	}
	cp := *pt
	return &cp, nil
}

func (m *MemoryWordPressRepository) ListPluginsThemesByDeploymentID(ctx context.Context, deploymentID string, kind string) ([]*WordPressPluginTheme, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var normKind string
	if strings.TrimSpace(kind) != "" {
		k, err := NormalizePluginThemeKind(kind)
		if err != nil {
			return nil, err
		}
		normKind = k
	}

	var list []*WordPressPluginTheme
	for _, pt := range m.pluginThemes {
		if pt.DeploymentID == deploymentID {
			if normKind == "" || pt.Kind == normKind {
				cp := *pt
				list = append(list, &cp)
			}
		}
	}
	return list, nil
}

func (m *MemoryWordPressRepository) UpdatePluginThemeStatus(ctx context.Context, id string, isActive bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.pluginThemes[id]
	if !exists {
		return ErrWordPressPluginThemeNotFound
	}
	existing.IsActive = isActive
	return nil
}

func (m *MemoryWordPressRepository) DeletePluginTheme(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.pluginThemes[id]; !exists {
		return ErrWordPressPluginThemeNotFound
	}
	delete(m.pluginThemes, id)
	return nil
}

func (m *MemoryWordPressRepository) RecordWebmasterAction(ctx context.Context, act *WordPressWebmasterAction) error {
	if act == nil {
		return errors.New("webmaster action cannot be nil")
	}
	if strings.TrimSpace(act.DeploymentID) == "" {
		return ErrEmptyWordPressDeploymentID
	}
	normActionType, err := NormalizeWebmasterActionType(act.ActionType)
	if err != nil {
		return err
	}
	act.ActionType = normActionType

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(act.ID) == "" {
		act.ID = GenerateUUID()
	}
	if act.AppliedAt.IsZero() {
		act.AppliedAt = time.Now().UTC()
	}
	if len(act.Payload) == 0 {
		act.Payload = json.RawMessage("{}")
	}

	cp := *act
	m.actions[act.ID] = &cp
	return nil
}

func (m *MemoryWordPressRepository) GetWebmasterActionByID(ctx context.Context, id string) (*WordPressWebmasterAction, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	act, exists := m.actions[id]
	if !exists {
		return nil, ErrWordPressWebmasterActionNotFound
	}
	cp := *act
	return &cp, nil
}

func (m *MemoryWordPressRepository) ListWebmasterActionsByDeploymentID(ctx context.Context, deploymentID string) ([]*WordPressWebmasterAction, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []*WordPressWebmasterAction
	for _, act := range m.actions {
		if act.DeploymentID == deploymentID {
			cp := *act
			list = append(list, &cp)
		}
	}
	return list, nil
}
