package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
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
	db       *sql.DB
	byProj   map[string][]ResourceAuditEvent
	byGlobal []ResourceAuditEvent
}

var defaultResourceAuditStore = &resourceAuditStore{
	byProj: make(map[string][]ResourceAuditEvent),
}

func configureResourceAuditStore(db *sql.DB) {
	defaultResourceAuditStore.mu.Lock()
	defaultResourceAuditStore.db = db
	defaultResourceAuditStore.mu.Unlock()
}

func newAuditEventID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "ra_" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "ra_" + hex.EncodeToString(b[:])
}

func recordResourceAuditErr(ev ResourceAuditEvent) error {
	if ev.EventID == "" {
		ev.EventID = newAuditEventID()
	}
	if ev.RequestedAt.IsZero() {
		ev.RequestedAt = time.Now().UTC()
	}
	// Production writes append-only rows to SQL and fails closed on encode or
	// persistence errors so sensitive operations never proceed unaudited. The
	// bounded memory copy remains only for database-free unit fixtures.
	defaultResourceAuditStore.mu.Lock()
	db := defaultResourceAuditStore.db
	if db != nil {
		defaultResourceAuditStore.mu.Unlock()
		encoded, err := json.Marshal(ev)
		if err != nil {
			log.Printf("resource audit encode failed")
			return fmt.Errorf("resource audit encode failed: %w", err)
		}
		if _, err := db.Exec(`INSERT INTO resource_audit_events (event_id, project_id, resource_id, requested_at, event_json) VALUES ($1,$2,NULLIF($3,''),$4,$5::jsonb)`, ev.EventID, ev.ProjectID, ev.ResourceID, ev.RequestedAt, string(encoded)); err != nil {
			log.Printf("resource audit persistence failed")
			return fmt.Errorf("resource audit persistence failed: %w", err)
		}
	} else {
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
	}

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
	return nil
}

func recordResourceAudit(ev ResourceAuditEvent) {
	if err := recordResourceAuditErr(ev); err != nil {
		log.Printf("[resource-audit] failed to persist audit event project=%s task=%s category=%s op=%s decision=%s: %v",
			ev.ProjectID, ev.TaskID, ev.Category, ev.Operation, ev.Decision, err)
	}
}

func listResourceAuditEvents(projectID, resourceID string, limit int) []ResourceAuditEvent {
	if limit <= 0 || limit > maxProjectAuditEvents {
		limit = 50
	}
	defaultResourceAuditStore.mu.Lock()
	db := defaultResourceAuditStore.db
	if db != nil {
		defaultResourceAuditStore.mu.Unlock()
		query := `SELECT event_json FROM resource_audit_events WHERE project_id=$1`
		args := []any{projectID}
		if resourceID != "" {
			query += ` AND (resource_id=$2 OR event_json->>'resource_name'=$3)`
			args = append(args, resourceID, strings.TrimPrefix(strings.TrimPrefix(resourceID, "secret:"), "tool:"))
		}
		query += ` ORDER BY requested_at DESC, event_id DESC LIMIT $` + strconv.Itoa(len(args)+1)
		args = append(args, limit)
		rows, err := db.Query(query, args...)
		if err != nil {
			return nil
		}
		defer rows.Close()
		result := make([]ResourceAuditEvent, 0, limit)
		for rows.Next() {
			var raw []byte
			var ev ResourceAuditEvent
			if rows.Scan(&raw) != nil || json.Unmarshal(raw, &ev) != nil {
				continue
			}
			result = append(result, ev)
		}
		return result
	}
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
