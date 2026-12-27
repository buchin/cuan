package task

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	ExecutionStageEvent               = "execution_stage"
	ExecutionStageAgent               = "agent"
	ExecutionStageProjectVerification = "project_verification"
	ExecutionStageStarted             = "started"
	ExecutionStageFinished            = "finished"
)

// ExecutionStageRecord is a structured, non-prose system log event emitted by
// the runner when entering or leaving an execution stage (agent or
// project_verification).
type ExecutionStageRecord struct {
	Event     string    `json:"event"`
	Stage     string    `json:"stage"`
	State     string    `json:"state"`
	Outcome   string    `json:"outcome,omitempty"`
	Deadline  time.Time `json:"deadline"`
	ElapsedMS int64     `json:"elapsed_ms"`
}

const executionStageLogPrefix = `{"event":"` + ExecutionStageEvent + `"`

// ParseExecutionStageRecord decodes a single system log line if it is a valid
// execution_stage event. Lines exceeding 1024 bytes are ignored.
func ParseExecutionStageRecord(line string) (ExecutionStageRecord, bool) {
	if len(line) > 1024 || !strings.HasPrefix(line, executionStageLogPrefix) {
		return ExecutionStageRecord{}, false
	}
	var record ExecutionStageRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil || record.Event != ExecutionStageEvent {
		return ExecutionStageRecord{}, false
	}
	return record, true
}

// IsProjectVerificationStageActive returns true when the newest valid
// execution_stage record in logs (ordered oldest-to-newest) indicates that the
// runner is currently executing project_verification.
func IsProjectVerificationStageActive(logs []*LogRecord) bool {
	for i := len(logs) - 1; i >= 0; i-- {
		log := logs[i]
		if log == nil || log.Stream != "system" {
			continue
		}
		rec, ok := ParseExecutionStageRecord(log.Line)
		if !ok {
			continue
		}
		return rec.Stage == ExecutionStageProjectVerification && rec.State == ExecutionStageStarted
	}
	return false
}

// ActiveProjectVerificationReader reports which running attempt IDs currently
// have project_verification as their latest execution_stage event.
type ActiveProjectVerificationReader interface {
	ActiveProjectVerificationAttempts(ctx context.Context, attemptIDs []string) (map[string]bool, error)
}

func (s *DBStore) ActiveProjectVerificationAttempts(ctx context.Context, attemptIDs []string) (map[string]bool, error) {
	result := map[string]bool{}
	if len(attemptIDs) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT ON (attempt_id) attempt_id, line
		FROM agent_logs
		WHERE attempt_id = ANY($1::text[])
		  AND stream = 'system'
		  AND line LIKE $2
		ORDER BY attempt_id, id DESC
	`, attemptIDs, executionStageLogPrefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var attemptID, line string
		if err := rows.Scan(&attemptID, &line); err != nil {
			return nil, err
		}
		if rec, ok := ParseExecutionStageRecord(line); ok && rec.Stage == ExecutionStageProjectVerification && rec.State == ExecutionStageStarted {
			result[attemptID] = true
		}
	}
	return result, rows.Err()
}

func (m *MemoryStore) ActiveProjectVerificationAttempts(_ context.Context, attemptIDs []string) (map[string]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := map[string]bool{}
	for _, id := range attemptIDs {
		if IsProjectVerificationStageActive(m.logs[id]) {
			result[id] = true
		}
	}
	return result, nil
}
