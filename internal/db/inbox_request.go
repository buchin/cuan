package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

var ErrInboxQueueFull = errors.New("inbox queue full")

// InboxRequestWindow bounds one claimed chat request. It must outlast the
// provider's own print timeout (900s) or the request deadline always wins the
// race: production showed a stage still reading files at 346.8s of a 346.97s
// budget, so its answer was destroyed before the provider could finish. The
// extra minute lets the provider stop on its own terms and report what it has.
const InboxRequestWindow = 960 * time.Second

var ErrInboxRequestConflict = errors.New("request key already belongs to different content")

const InboxCodexReplyCheckKind = "codex_reply_check"

type InboxRequest struct {
	// Set only by the executor after its deadline has expired and processing returned.
	ExecutionTimedOut bool        `json:"-"`
	OwnerID           string      `json:"-"`
	AgentID           string      `json:"agent_id,omitempty"`
	RoomID            string      `json:"room_id"`
	RequestID         string      `json:"request_id"`
	PayloadHash       string      `json:"-"`
	MessageID         string      `json:"message_id"`
	ReplyID           string      `json:"reply_id"`
	State             string      `json:"state"`
	SafeError         string      `json:"safe_error,omitempty"`
	CreatedAt         time.Time   `json:"created_at"`
	Deadline          time.Time   `json:"deadline"`
	StartedAt         *time.Time  `json:"started_at,omitempty"`
	Steps             []InboxStep `json:"steps,omitempty"`
}

type InboxStep struct {
	Seq  int       `json:"seq"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// InboxLifecycleRepository extends legacy acceptance with atomic FIFO claims.
type InboxLifecycleRepository interface {
	InboxRequestRepository
	ClaimInboxRequest(context.Context, string, string) (InboxRequest, bool, error)
	AppendInboxStep(context.Context, string, string, string, string) error
	CancelInboxRequest(context.Context, string, string) (bool, error)
	GetInboxRequestState(context.Context, string, string) (string, error)
}

type InboxRequestRepository interface {
	AcceptInboxRequest(context.Context, InboxRequest, *ProjectMessage) (InboxRequest, bool, error)
	FinishInboxRequest(context.Context, InboxRequest, *ProjectMessage) error
	// FinishInboxRequestWithFollowup accepts a successor in the same room only
	// when the original reply is saved, with both writes committed together.
	FinishInboxRequestWithFollowup(context.Context, InboxRequest, *ProjectMessage, InboxRequest, *ProjectMessage) error
	ListInboxRequests(context.Context, string) ([]InboxRequest, error)
}

const interruptedInbox = "The process was interrupted or timed out. Your message is saved, but the provider's result is unknown. Refresh history to check. This request was not rerun."

// effectiveInboxRequest applies deadline semantics to a read snapshot without
// mutating the durable row. Lifecycle writes materialize the same transition
// before they admit new work, so polling history stays read-only without
// leaving expired requests blocking the room queue.
func effectiveInboxRequest(q InboxRequest, now time.Time) InboxRequest {
	if !q.Deadline.IsZero() && now.After(q.Deadline) {
		switch q.State {
		case "running":
			q.State = "interrupted"
			q.SafeError = interruptedInbox
		case "cancelling":
			q.State = "cancelled"
		}
	}
	return q
}

func expireInboxRequestMap(requests map[string]InboxRequest, room string, now time.Time) {
	for key, q := range requests {
		if q.RoomID != room {
			continue
		}
		effective := effectiveInboxRequest(q, now)
		if effective.State != q.State || effective.SafeError != q.SafeError {
			requests[key] = effective
		}
	}
}

func expireInboxRequestsTx(ctx context.Context, tx *sql.Tx, room, requestID string) error {
	query := `UPDATE inbox_requests
SET state=CASE WHEN state='cancelling' THEN 'cancelled' ELSE 'interrupted' END,
    safe_error=CASE WHEN state='cancelling' THEN safe_error ELSE $2 END
WHERE room_id=$1 AND state IN ('running','cancelling') AND deadline<NOW()`
	args := []any{room, interruptedInbox}
	if requestID != "" {
		query += ` AND request_id=$3`
		args = append(args, requestID)
	}
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

func (r *SQLProjectStudioRepository) AcceptInboxRequest(ctx context.Context, q InboxRequest, m *ProjectMessage) (InboxRequest, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return q, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "inbox:"+q.RoomID); err != nil {
		return q, false, err
	}
	if err = expireInboxRequestsTx(ctx, tx, q.RoomID, ""); err != nil {
		return q, false, err
	}
	saved, fresh, err := acceptInboxRequestTx(ctx, tx, q, m)
	if err != nil {
		return saved, false, err
	}
	return saved, fresh, tx.Commit()
}

func acceptInboxRequestTx(ctx context.Context, tx *sql.Tx, q InboxRequest, m *ProjectMessage) (InboxRequest, bool, error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox_requests WHERE room_id=$1 AND state IN ('queued','running','cancelling') AND NOT EXISTS(SELECT 1 FROM inbox_requests WHERE room_id=$1 AND request_id=$2)`, q.RoomID, q.RequestID).Scan(&count); err != nil {
		return q, false, err
	}
	if count >= 20 {
		return q, false, ErrInboxQueueFull
	}
	steps := q.Steps
	if steps == nil {
		steps = []InboxStep{}
	}
	payload, err := json.Marshal(steps)
	if err != nil {
		return q, false, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO inbox_requests(room_id,request_id,payload_hash,message_id,reply_id,state,created_at,deadline,owner_id,agent_id,steps) VALUES($1,$2,$3,$4,$5,$8,$6,$7,$9,$10,$11) ON CONFLICT DO NOTHING`, q.RoomID, q.RequestID, q.PayloadHash, q.MessageID, q.ReplyID, q.CreatedAt, q.Deadline, q.State, q.OwnerID, q.AgentID, payload)
	if err != nil {
		return q, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return q, false, err
	}
	if n == 0 {
		var old InboxRequest
		var steps []byte
		err = tx.QueryRowContext(ctx, `SELECT room_id,request_id,payload_hash,message_id,reply_id,state,safe_error,created_at,deadline,started_at,steps,owner_id,agent_id FROM inbox_requests WHERE room_id=$1 AND request_id=$2`, q.RoomID, q.RequestID).Scan(&old.RoomID, &old.RequestID, &old.PayloadHash, &old.MessageID, &old.ReplyID, &old.State, &old.SafeError, &old.CreatedAt, &old.Deadline, &old.StartedAt, &steps, &old.OwnerID, &old.AgentID)
		if err == nil {
			err = json.Unmarshal(steps, &old.Steps)
		}
		if err != nil {
			return q, false, err
		}
		if old.PayloadHash != q.PayloadHash {
			return old, false, ErrInboxRequestConflict
		}
		return old, false, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_messages(id,room_id,author_type,author_id,author_name,actor_type,actor_handle,source_task_id,content,prompt_choices,created_at,updated_at,reply_to_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12)`, m.ID, m.RoomID, m.AuthorType, m.AuthorID, m.AuthorName, m.ActorType, m.ActorHandle, m.SourceTaskID, m.Content, nullableJSONParam(m.PromptChoices), m.CreatedAt, m.ReplyToID)
	if err != nil {
		return q, false, err
	}
	if err = insertMessageAttachmentLinks(ctx, tx, m.ID, m.RoomID, m.Content, m.CreatedAt); err != nil {
		return q, false, err
	}
	return q, true, nil
}

func (r *SQLProjectStudioRepository) FinishInboxRequest(ctx context.Context, q InboxRequest, m *ProjectMessage) error {
	return r.finishInboxRequest(ctx, q, m, InboxRequest{}, nil)
}

func (r *SQLProjectStudioRepository) FinishInboxRequestWithFollowup(ctx context.Context, q InboxRequest, m *ProjectMessage, follow InboxRequest, followMessage *ProjectMessage) error {
	return r.finishInboxRequest(ctx, q, m, follow, followMessage)
}

func (r *SQLProjectStudioRepository) finishInboxRequest(ctx context.Context, q InboxRequest, m *ProjectMessage, follow InboxRequest, followMessage *ProjectMessage) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if followMessage != nil {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "inbox:"+q.RoomID); err != nil {
			return err
		}
	}
	if err = expireInboxRequestsTx(ctx, tx, q.RoomID, q.RequestID); err != nil {
		return err
	}
	var finalState string
	var raw []byte
	var archived int
	err = tx.QueryRowContext(ctx, `SELECT state,steps,COALESCE((SELECT MAX(seq) FROM inbox_request_steps s WHERE s.room_id=q.room_id AND s.request_id=q.request_id),0) FROM inbox_requests q WHERE room_id=$1 AND request_id=$2 AND state IN ('running','queued','cancelling','interrupted') FOR UPDATE`, q.RoomID, q.RequestID).Scan(&finalState, &raw, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var steps []InboxStep
	if err = json.Unmarshal(raw, &steps); err != nil {
		return err
	}
	// A history read can expire the row before the executor returns. Preserve
	// that unknown outcome, but retain the later executor-return observation.
	// It is not proof of success or permission to repeat external effects.
	if finalState == "interrupted" {
		if !inboxHasExecutionReturn(steps) {
			if err = recordInboxStepTx(ctx, tx, q.RoomID, q.RequestID, steps, archived, inboxExecutionReturnKind(q), "The original executor returned after interruption; external outcomes remain unverified."); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	if q.State == "interrupted" && q.ExecutionTimedOut && finalState != "cancelling" && !inboxHasExecutionReturn(steps) {
		if err = recordInboxStepTx(ctx, tx, q.RoomID, q.RequestID, steps, archived, inboxExecutionReturnKind(q), "The original executor returned after interruption; external outcomes remain unverified."); err != nil {
			return err
		}
		// Reload the projection so finalization cannot overwrite the new receipt.
		if err = tx.QueryRowContext(ctx, `SELECT steps FROM inbox_requests WHERE room_id=$1 AND request_id=$2`, q.RoomID, q.RequestID).Scan(&raw); err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &steps); err != nil {
			return err
		}
	}
	if err = recordInboxStepTx(ctx, tx, q.RoomID, q.RequestID, steps, archived, "finished", "Reply processing ended."); err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `UPDATE inbox_requests SET deadline=CASE WHEN $3='queued' THEN NOW()+INTERVAL '24 hours' ELSE deadline END,state=CASE WHEN state='cancelling' THEN 'cancelled' ELSE $3 END,safe_error=CASE WHEN state='cancelling' THEN safe_error ELSE $4 END WHERE room_id=$1 AND request_id=$2 RETURNING state`, q.RoomID, q.RequestID, q.State, q.SafeError).Scan(&finalState)
	if err != nil {
		return err
	}
	n := 1
	if finalState == "cancelled" {
		m = nil
	}
	if n > 0 && m != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO project_messages(id,room_id,author_type,author_id,author_name,content,prompt_choices,reply_to_id,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$9)`, m.ID, m.RoomID, m.AuthorType, m.AuthorID, m.AuthorName, m.Content, nullableJSONParam(m.PromptChoices), q.MessageID, m.CreatedAt)
		if err != nil {
			return err
		}
		if err = insertMessageAttachmentLinks(ctx, tx, m.ID, m.RoomID, m.Content, m.CreatedAt); err != nil {
			return err
		}
		if followMessage != nil {
			if _, _, err := acceptInboxRequestTx(ctx, tx, follow, followMessage); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (r *SQLProjectStudioRepository) ListInboxRequests(ctx context.Context, room string) ([]InboxRequest, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT room_id,request_id,payload_hash,message_id,reply_id,
CASE WHEN state='cancelling' AND deadline<NOW() THEN 'cancelled' WHEN state='running' AND deadline<NOW() THEN 'interrupted' ELSE state END,
CASE WHEN state='running' AND deadline<NOW() THEN $2 ELSE safe_error END,
created_at,deadline,started_at,steps,owner_id,agent_id
FROM inbox_requests WHERE room_id=$1 ORDER BY created_at,request_id`, room, interruptedInbox)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InboxRequest{}
	for rows.Next() {
		var q InboxRequest
		var steps []byte
		if err := rows.Scan(&q.RoomID, &q.RequestID, &q.PayloadHash, &q.MessageID, &q.ReplyID, &q.State, &q.SafeError, &q.CreatedAt, &q.Deadline, &q.StartedAt, &steps, &q.OwnerID, &q.AgentID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(steps, &q.Steps); err != nil {
			return nil, err
		}
		q.Steps = compactInboxSteps(append([]InboxStep(nil), q.Steps...))
		out = append(out, q)
	}
	return out, rows.Err()
}

func (r *MemoryProjectStudioRepository) AcceptInboxRequest(ctx context.Context, q InboxRequest, m *ProjectMessage) (InboxRequest, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.acceptInboxRequest(q, m)
}

func (r *MemoryProjectStudioRepository) acceptInboxRequest(q InboxRequest, m *ProjectMessage) (InboxRequest, bool, error) {
	expireInboxRequestMap(r.requests, q.RoomID, time.Now())
	key := q.RoomID + q.RequestID
	if old, ok := r.requests[key]; ok {
		if old.PayloadHash != q.PayloadHash {
			return old, false, ErrInboxRequestConflict
		}
		return old, false, nil
	}
	count := 0
	for _, other := range r.requests {
		if other.RoomID == q.RoomID && (other.State == "queued" || other.State == "running" || other.State == "cancelling") {
			count++
		}
	}
	if count >= 20 {
		return q, false, ErrInboxQueueFull
	}
	r.requests[key] = q
	r.messages[m.ID] = cloneMessage(m)
	return q, true, nil
}
func (r *MemoryProjectStudioRepository) FinishInboxRequest(ctx context.Context, q InboxRequest, m *ProjectMessage) error {
	return r.finishInboxRequest(q, m, InboxRequest{}, nil)
}

func (r *MemoryProjectStudioRepository) FinishInboxRequestWithFollowup(ctx context.Context, q InboxRequest, m *ProjectMessage, follow InboxRequest, followMessage *ProjectMessage) error {
	return r.finishInboxRequest(q, m, follow, followMessage)
}

func (r *MemoryProjectStudioRepository) finishInboxRequest(q InboxRequest, m *ProjectMessage, follow InboxRequest, followMessage *ProjectMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	expireInboxRequestMap(r.requests, q.RoomID, time.Now())
	key := q.RoomID + q.RequestID
	if old, ok := r.requests[key]; ok && old.State == "interrupted" {
		if !inboxHasExecutionReturn(old.Steps) {
			r.recordInboxStep(key, &old, inboxExecutionReturnKind(q), "The original executor returned after interruption; external outcomes remain unverified.")
			r.requests[key] = old
		}
		return nil
	}
	if old, ok := r.requests[key]; ok && (old.State == "running" || old.State == "queued" || old.State == "cancelling") {
		if old.State == "cancelling" {
			q.State = "cancelled"
			q.SafeError = old.SafeError
			m = nil
		}
		if m != nil && followMessage != nil {
			// Free the current request's queue slot before accepting its successor.
			r.requests[key] = q
			if _, _, err := r.acceptInboxRequest(follow, followMessage); err != nil {
				r.requests[key] = old
				return err
			}
		}
		q.Steps = append([]InboxStep(nil), old.Steps...)
		if q.State == "interrupted" && q.ExecutionTimedOut && !inboxHasExecutionReturn(q.Steps) {
			r.recordInboxStep(key, &q, inboxExecutionReturnKind(q), "The original executor returned after interruption; external outcomes remain unverified.")
		}
		r.recordInboxStep(key, &q, "finished", "Reply processing ended.")
		q.StartedAt = old.StartedAt
		r.requests[key] = q
		if m != nil {
			r.messages[m.ID] = cloneMessage(m)
		}
	}
	return nil
}
func (r *MemoryProjectStudioRepository) ListInboxRequests(ctx context.Context, room string) ([]InboxRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []InboxRequest{}
	for _, q := range r.requests {
		if q.RoomID != room {
			continue
		}
		q = effectiveInboxRequest(q, time.Now())
		q.Steps = compactInboxSteps(append([]InboxStep(nil), q.Steps...))
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].RequestID < out[j].RequestID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// ClaimInboxRequest serializes claimers across processes and claims only the FIFO
// head. A running request is never replayed after an unknown provider outcome.
func (r *SQLProjectStudioRepository) ClaimInboxRequest(ctx context.Context, room, id string) (InboxRequest, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return InboxRequest{}, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "inbox:"+room); err != nil {
		return InboxRequest{}, false, err
	}
	if err = expireInboxRequestsTx(ctx, tx, room, ""); err != nil {
		return InboxRequest{}, false, err
	}
	// Decouple background task reviews (`task-review:*`) from ordinary chat
	// turns so a slow or stuck review never blocks the user from replying in
	// the same room (matching Fural's chat-vs-verification separation). Each
	// lane remains strictly FIFO within itself.
	var payloadHash string
	if err = tx.QueryRowContext(ctx, `SELECT payload_hash FROM inbox_requests WHERE room_id=$1 AND request_id=$2`, room, id).Scan(&payloadHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InboxRequest{}, false, nil
		}
		return InboxRequest{}, false, err
	}
	isReview := strings.HasPrefix(payloadHash, "task-review:")
	var q InboxRequest
	var steps []byte
	err = tx.QueryRowContext(ctx, `UPDATE inbox_requests SET state='running',safe_error='',started_at=NOW(),deadline=NOW()+INTERVAL '1 second' * $3
 WHERE room_id=$1 AND request_id=$2 AND state='queued'
 AND NOT EXISTS(
   SELECT 1 FROM inbox_requests
   WHERE room_id=$1 AND state IN ('running','cancelling')
   AND ((payload_hash LIKE 'task-review:%') = $4)
 )
 AND request_id=(
   SELECT request_id FROM inbox_requests
   WHERE room_id=$1 AND state='queued'
   AND ((payload_hash LIKE 'task-review:%') = $4)
   ORDER BY created_at,request_id LIMIT 1
 )
 RETURNING room_id,request_id,payload_hash,message_id,reply_id,state,safe_error,created_at,deadline,started_at,steps,owner_id,agent_id`, room, id, int(InboxRequestWindow.Seconds()), isReview).Scan(&q.RoomID, &q.RequestID, &q.PayloadHash, &q.MessageID, &q.ReplyID, &q.State, &q.SafeError, &q.CreatedAt, &q.Deadline, &q.StartedAt, &steps, &q.OwnerID, &q.AgentID)
	if errors.Is(err, sql.ErrNoRows) {
		return q, false, nil
	}
	if err != nil {
		return q, false, err
	}
	if err = json.Unmarshal(steps, &q.Steps); err != nil {
		return q, false, err
	}
	return q, true, tx.Commit()
}
func (r *SQLProjectStudioRepository) AppendInboxStep(ctx context.Context, room, id, kind, text string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var archived int
	err = tx.QueryRowContext(ctx, `SELECT steps,COALESCE((SELECT MAX(seq) FROM inbox_request_steps s WHERE s.room_id=q.room_id AND s.request_id=q.request_id),0) FROM inbox_requests q WHERE room_id=$1 AND request_id=$2 AND state IN ('running','queued') AND (state='queued' OR deadline>=NOW()) FOR UPDATE`, room, id).Scan(&raw, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var steps []InboxStep
	if err = json.Unmarshal(raw, &steps); err != nil {
		return err
	}
	if err = recordInboxStepTx(ctx, tx, room, id, steps, archived, kind, text); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLProjectStudioRepository) CancelInboxRequest(ctx context.Context, room, id string) (bool, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE inbox_requests SET state=CASE WHEN state='running' THEN 'cancelling' ELSE 'cancelled' END,safe_error='Dibatalkan. Pesan tersimpan; efek provider yang sudah terjadi tidak dapat ditarik kembali.' WHERE room_id=$1 AND request_id=$2 AND state IN ('queued','running')`, room, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (r *SQLProjectStudioRepository) GetInboxRequestState(ctx context.Context, room, id string) (string, error) {
	var state string
	err := r.db.QueryRowContext(ctx, `SELECT CASE WHEN state='cancelling' AND deadline<NOW() THEN 'cancelled' WHEN state='running' AND deadline<NOW() THEN 'interrupted' ELSE state END FROM inbox_requests WHERE room_id=$1 AND request_id=$2`, room, id).Scan(&state)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return state, nil
}
func (r *MemoryProjectStudioRepository) ClaimInboxRequest(ctx context.Context, room, id string) (InboxRequest, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	expireInboxRequestMap(r.requests, room, time.Now())
	key := room + id
	q, ok := r.requests[key]
	if !ok || q.State != "queued" {
		return q, false, nil
	}
	isReview := strings.HasPrefix(q.PayloadHash, "task-review:")
	for _, other := range r.requests {
		if other.RoomID != room {
			continue
		}
		if strings.HasPrefix(other.PayloadHash, "task-review:") != isReview {
			continue
		}
		if (other.State == "running" || other.State == "cancelling") || (other.State == "queued" && (other.CreatedAt.Before(q.CreatedAt) || (other.CreatedAt.Equal(q.CreatedAt) && other.RequestID < id))) {
			return q, false, nil
		}
	}
	now := time.Now().UTC()
	q.State = "running"
	q.SafeError = ""
	q.StartedAt = &now
	q.Deadline = now.Add(InboxRequestWindow)
	r.requests[key] = q
	return q, true, nil
}
func (r *MemoryProjectStudioRepository) AppendInboxStep(ctx context.Context, room, id, kind, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := room + id
	q, ok := r.requests[key]
	if ok && (q.State == "queued" || q.State == "running" && (q.Deadline.IsZero() || !time.Now().After(q.Deadline))) {
		r.recordInboxStep(key, &q, kind, text)
		r.requests[key] = q
	}
	return nil
}
func (r *MemoryProjectStudioRepository) CancelInboxRequest(ctx context.Context, room, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := room + id
	q, ok := r.requests[key]
	if !ok || (q.State != "running" && q.State != "queued") {
		return false, nil
	}
	if q.State == "running" {
		q.State = "cancelling"
	} else {
		q.State = "cancelled"
	}
	q.SafeError = "Cancelled. Your message is saved. Provider actions that already occurred cannot be undone."
	r.requests[key] = q
	return true, nil
}

func (r *MemoryProjectStudioRepository) GetInboxRequestState(ctx context.Context, room, id string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := room + id
	if q, ok := r.requests[key]; ok {
		return effectiveInboxRequest(q, time.Now()).State, nil
	}
	return "", nil
}

// This receipt records a returned executor, not a verified business outcome.
func inboxHasExecutionReturn(steps []InboxStep) bool {
	for _, step := range steps {
		if step.Kind == "execution_returned" || step.Kind == "execution_timeout_returned" {
			return true
		}
	}
	return false
}

func inboxExecutionReturnKind(q InboxRequest) string {
	if q.ExecutionTimedOut {
		return "execution_timeout_returned"
	}
	return "execution_returned"
}
