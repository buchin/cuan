package db

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

type MemoryObservabilityRepository struct {
	mu           sync.RWMutex
	healthChecks map[string]*HealthCheck
	metrics      []*ServerMetric
	channels     map[string]*AlertChannel
	incidents    map[string]*AlertIncident
}

// NewMemoryObservabilityRepository instantiates a new thread-safe in-memory ObservabilityRepository.
func NewMemoryObservabilityRepository() *MemoryObservabilityRepository {
	return &MemoryObservabilityRepository{
		healthChecks: make(map[string]*HealthCheck),
		metrics:      make([]*ServerMetric, 0),
		channels:     make(map[string]*AlertChannel),
		incidents:    make(map[string]*AlertIncident),
	}
}

// --- Health Checks (Memory) ---

func (m *MemoryObservabilityRepository) CreateHealthCheck(ctx context.Context, hc *HealthCheck) error {
	if hc == nil {
		return errors.New("health check cannot be nil")
	}
	if strings.TrimSpace(hc.DeploymentID) == "" {
		return ErrEmptyDeploymentID
	}
	if err := ValidateHealthCheckURL(hc.URL); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, existing := range m.healthChecks {
		if existing.DeploymentID == hc.DeploymentID {
			return ErrDuplicateHealthCheck
		}
	}

	if strings.TrimSpace(hc.ID) == "" {
		hc.ID = generateObservabilityID("hc")
	}
	if strings.TrimSpace(hc.Status) == "" {
		hc.Status = "healthy"
	}
	now := time.Now().UTC()
	if hc.CreatedAt.IsZero() {
		hc.CreatedAt = now
	}
	hc.UpdatedAt = now

	copied := *hc
	m.healthChecks[hc.ID] = &copied
	return nil
}

func (m *MemoryObservabilityRepository) GetHealthCheckByID(ctx context.Context, id string) (*HealthCheck, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	hc, exists := m.healthChecks[id]
	if !exists {
		return nil, ErrHealthCheckNotFound
	}
	copied := *hc
	return &copied, nil
}

func (m *MemoryObservabilityRepository) GetHealthCheckByDeploymentID(ctx context.Context, deploymentID string) (*HealthCheck, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, hc := range m.healthChecks {
		if hc.DeploymentID == deploymentID {
			copied := *hc
			return &copied, nil
		}
	}
	return nil, ErrHealthCheckNotFound
}

func (m *MemoryObservabilityRepository) ListHealthChecks(ctx context.Context) ([]HealthCheck, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]HealthCheck, 0, len(m.healthChecks))
	for _, hc := range m.healthChecks {
		list = append(list, *hc)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return list, nil
}

func (m *MemoryObservabilityRepository) UpdateHealthCheck(ctx context.Context, hc *HealthCheck) error {
	if hc == nil {
		return errors.New("health check cannot be nil")
	}
	if err := ValidateHealthCheckURL(hc.URL); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.healthChecks[hc.ID]
	if !exists {
		return ErrHealthCheckNotFound
	}

	hc.UpdatedAt = time.Now().UTC()
	copied := *hc
	copied.CreatedAt = existing.CreatedAt
	m.healthChecks[hc.ID] = &copied
	return nil
}

func (m *MemoryObservabilityRepository) UpdateHealthCheckResult(ctx context.Context, id string, status string, statusCode int, responseTimeMs int64, consecutiveFailures int, checkedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	hc, exists := m.healthChecks[id]
	if !exists {
		return ErrHealthCheckNotFound
	}

	hc.Status = status
	hc.LastStatusCode = statusCode
	hc.ResponseTimeMs = responseTimeMs
	hc.ConsecutiveFailures = consecutiveFailures
	t := checkedAt.UTC()
	hc.LastCheckedAt = &t
	hc.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *MemoryObservabilityRepository) DeleteHealthCheck(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.healthChecks[id]; !exists {
		return ErrHealthCheckNotFound
	}
	delete(m.healthChecks, id)
	return nil
}

// --- Server & Deployment Metrics (Memory) ---

func (m *MemoryObservabilityRepository) RecordServerMetric(ctx context.Context, metric *ServerMetric) error {
	if metric == nil {
		return errors.New("server metric cannot be nil")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(metric.ID) == "" {
		metric.ID = generateObservabilityID("met")
	}
	if metric.RecordedAt.IsZero() {
		metric.RecordedAt = time.Now().UTC()
	}

	copied := *metric
	m.metrics = append(m.metrics, &copied)
	return nil
}

func (m *MemoryObservabilityRepository) ListServerMetrics(ctx context.Context, serverID string, limit int) ([]ServerMetric, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if limit <= 0 {
		limit = 50
	}

	var list []ServerMetric
	for i := len(m.metrics) - 1; i >= 0; i-- {
		met := m.metrics[i]
		if met.ServerID != nil && *met.ServerID == serverID {
			list = append(list, *met)
			if len(list) >= limit {
				break
			}
		}
	}
	return list, nil
}

func (m *MemoryObservabilityRepository) ListDeploymentMetrics(ctx context.Context, deploymentID string, limit int) ([]ServerMetric, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if limit <= 0 {
		limit = 50
	}

	var list []ServerMetric
	for i := len(m.metrics) - 1; i >= 0; i-- {
		met := m.metrics[i]
		if met.DeploymentID != nil && *met.DeploymentID == deploymentID {
			list = append(list, *met)
			if len(list) >= limit {
				break
			}
		}
	}
	return list, nil
}

func (m *MemoryObservabilityRepository) GetLatestServerMetric(ctx context.Context, serverID string) (*ServerMetric, error) {
	metrics, err := m.ListServerMetrics(ctx, serverID, 1)
	if err != nil {
		return nil, err
	}
	if len(metrics) == 0 {
		return nil, sql.ErrNoRows
	}
	return &metrics[0], nil
}

// --- Alert Channels (Memory) ---

func (m *MemoryObservabilityRepository) CreateAlertChannel(ctx context.Context, channel *AlertChannel) error {
	if channel == nil {
		return errors.New("alert channel cannot be nil")
	}
	if strings.TrimSpace(channel.ProjectID) == "" {
		return ErrEmptyProjectID
	}
	if strings.TrimSpace(channel.Name) == "" {
		return ErrEmptyChannelName
	}
	if err := ValidateChannelType(channel.Type); err != nil {
		return err
	}
	channel.Type = strings.ToLower(strings.TrimSpace(channel.Type))

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(channel.ID) == "" {
		channel.ID = generateObservabilityID("alc")
	}
	now := time.Now().UTC()
	if channel.CreatedAt.IsZero() {
		channel.CreatedAt = now
	}
	channel.UpdatedAt = now

	copied := *channel
	m.channels[channel.ID] = &copied
	return nil
}

func (m *MemoryObservabilityRepository) GetAlertChannelByID(ctx context.Context, id string) (*AlertChannel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ch, exists := m.channels[id]
	if !exists {
		return nil, ErrAlertChannelNotFound
	}
	copied := *ch
	return &copied, nil
}

func (m *MemoryObservabilityRepository) ListAlertChannelsByProjectID(ctx context.Context, projectID string) ([]AlertChannel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]AlertChannel, 0)
	for _, ch := range m.channels {
		if ch.ProjectID == projectID {
			list = append(list, *ch)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list, nil
}

func (m *MemoryObservabilityRepository) UpdateAlertChannel(ctx context.Context, channel *AlertChannel) error {
	if channel == nil {
		return errors.New("alert channel cannot be nil")
	}
	if strings.TrimSpace(channel.Name) == "" {
		return ErrEmptyChannelName
	}
	if err := ValidateChannelType(channel.Type); err != nil {
		return err
	}
	channel.Type = strings.ToLower(strings.TrimSpace(channel.Type))

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.channels[channel.ID]
	if !exists {
		return ErrAlertChannelNotFound
	}

	channel.UpdatedAt = time.Now().UTC()
	copied := *channel
	copied.CreatedAt = existing.CreatedAt
	m.channels[channel.ID] = &copied
	return nil
}

func (m *MemoryObservabilityRepository) DeleteAlertChannel(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.channels[id]; !exists {
		return ErrAlertChannelNotFound
	}
	delete(m.channels, id)
	return nil
}

// --- Alert Incidents (Memory) ---

func (m *MemoryObservabilityRepository) CreateAlertIncident(ctx context.Context, incident *AlertIncident) error {
	if incident == nil {
		return errors.New("alert incident cannot be nil")
	}
	if strings.TrimSpace(incident.ProjectID) == "" {
		return ErrEmptyProjectID
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(incident.ID) == "" {
		incident.ID = generateObservabilityID("inc")
	}
	if strings.TrimSpace(incident.Status) == "" {
		incident.Status = "firing"
	}
	if incident.TriggeredAt.IsZero() {
		incident.TriggeredAt = time.Now().UTC()
	}

	copied := *incident
	m.incidents[incident.ID] = &copied
	return nil
}

func (m *MemoryObservabilityRepository) GetAlertIncidentByID(ctx context.Context, id string) (*AlertIncident, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inc, exists := m.incidents[id]
	if !exists {
		return nil, ErrAlertIncidentNotFound
	}
	copied := *inc
	return &copied, nil
}

func (m *MemoryObservabilityRepository) ListAlertIncidents(ctx context.Context, limit int) ([]AlertIncident, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if limit <= 0 {
		limit = 50
	}

	list := make([]AlertIncident, 0, len(m.incidents))
	for _, inc := range m.incidents {
		list = append(list, *inc)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].TriggeredAt.After(list[j].TriggeredAt)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func (m *MemoryObservabilityRepository) ListAlertIncidentsByProjectID(ctx context.Context, projectID string, limit int) ([]AlertIncident, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if limit <= 0 {
		limit = 50
	}

	list := make([]AlertIncident, 0)
	for _, inc := range m.incidents {
		if inc.ProjectID == projectID {
			list = append(list, *inc)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].TriggeredAt.After(list[j].TriggeredAt)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func (m *MemoryObservabilityRepository) ListActiveAlertIncidents(ctx context.Context, projectID string) ([]AlertIncident, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]AlertIncident, 0)
	for _, inc := range m.incidents {
		if inc.ProjectID == projectID && inc.Status == "firing" {
			list = append(list, *inc)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].TriggeredAt.After(list[j].TriggeredAt)
	})
	return list, nil
}

func (m *MemoryObservabilityRepository) ResolveAlertIncident(ctx context.Context, id string, resolvedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inc, exists := m.incidents[id]
	if !exists {
		return ErrAlertIncidentNotFound
	}
	inc.Status = "resolved"
	t := resolvedAt.UTC()
	inc.ResolvedAt = &t
	return nil
}
