package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"
)

const maxProjectAuditEvents = 200

// ResourceAuditEvent is a structured, secret-free audit record for Resource
// Broker operations (discover, read, invoke, grant, revoke, policy_update,
// migrate). It never stores secret values, auth headers, raw arguments, or
// untrusted caller-supplied resource identifiers.
type ResourceAuditEvent struct {
	EventID         string    `json:"event_id"`
	TaskID          string    `json:"task_id,omitempty"`
	ProjectID       string    `json:"project_id"`
	SessionID       string    `json:"session_id,omitempty"`
	ActorID         string    `json:"actor_id,omitempty"`
	ResourceID      string    `json:"resource_id,omitempty"`
	Category        string    `json:"category"`
	ResourceName    string    `json:"resource_name,omitempty"`
	Operation       string    `json:"operation"`
	RequestedAt     time.Time `json:"requested_at"`
	CompletedAt     time.Time `json:"completed_at,omitempty"`
	Decision        string    `json:"decision"`
	ReasonCode      string    `json:"reason_code,omitempty"`
	PolicyVersion   int       `json:"policy_version,omitempty"`
	ResourceVersion string    `json:"resource_version,omitempty"`
	ProviderStatus  string    `json:"provider_status,omitempty"`
	InvocationID    string    `json:"invocation_id,omitempty"`
}

type resourceAuditStore struct {
	mu       sync.Mutex
	byProj   map[string][]ResourceAuditEvent
	byGlobal []ResourceAuditEvent
}

var defaultResourceAuditStore = &resourceAuditStore{
	byProj: make(map[string][]ResourceAuditEvent),
}

func newAuditEventID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "ra_" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "ra_" + hex.EncodeToString(b[:])
}

func recordResourceAudit(ev ResourceAuditEvent) {
	if ev.EventID == "" {
		ev.EventID = newAuditEventID()
	}
	if ev.RequestedAt.IsZero() {
		ev.RequestedAt = time.Now().UTC()
	}
	// Enforce append-only bounded storage per project (newest kept).
	defaultResourceAuditStore.mu.Lock()
	if ev.ProjectID != "" {
		list := append(defaultResourceAuditStore.byProj[ev.ProjectID], ev)
		if len(list) > maxProjectAuditEvents {
			list = list[len(list)-maxProjectAuditEvents:]
		}
		defaultResourceAuditStore.byProj[ev.ProjectID] = list
	}
	defaultResourceAuditStore.byGlobal = append(defaultResourceAuditStore.byGlobal, ev)
	if len(defaultResourceAuditStore.byGlobal) > maxProjectAuditEvents*4 {
		defaultResourceAuditStore.byGlobal = defaultResourceAuditStore.byGlobal[len(defaultResourceAuditStore.byGlobal)-maxProjectAuditEvents*4:]
	}
	defaultResourceAuditStore.mu.Unlock()

	entry := map[string]any{
		"event":         "resource_broker",
		"event_id":      ev.EventID,
		"task_id":       ev.TaskID,
		"project_id":    ev.ProjectID,
		"operation":     ev.Operation,
		"category":      ev.Category,
		"resource_name": ev.ResourceName,
		"requested_at":  ev.RequestedAt,
		"decision":      ev.Decision,
	}
	if ev.ResourceID != "" {
		entry["resource_id"] = ev.ResourceID
	}
	if ev.ActorID != "" {
		entry["actor_id"] = ev.ActorID
	}
	if ev.ReasonCode != "" {
		entry["reason_code"] = ev.ReasonCode
	}
	if ev.PolicyVersion > 0 {
		entry["policy_version"] = ev.PolicyVersion
	}
	if ev.InvocationID != "" {
		entry["invocation_id"] = ev.InvocationID
	}
	if encoded, err := json.Marshal(entry); err == nil {
		log.Printf("%s", encoded)
	}
}

func listResourceAuditEvents(projectID, resourceID string, limit int) []ResourceAuditEvent {
	if limit <= 0 || limit > maxProjectAuditEvents {
		limit = 50
	}
	defaultResourceAuditStore.mu.Lock()
	defer defaultResourceAuditStore.mu.Unlock()
	src := defaultResourceAuditStore.byProj[projectID]
	result := make([]ResourceAuditEvent, 0, min(limit, len(src)))
	for i := len(src) - 1; i >= 0 && len(result) < limit; i-- {
		ev := src[i]
		if resourceID != "" && ev.ResourceID != resourceID && !strings.EqualFold(ev.ResourceName, strings.TrimPrefix(strings.TrimPrefix(resourceID, "secret:"), "tool:")) {
			continue
		}
		result = append(result, ev)
	}
	return result
}
