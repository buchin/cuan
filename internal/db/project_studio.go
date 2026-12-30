package db

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	ErrRoomNotFound           = errors.New("project room not found")
	ErrMessageNotFound        = errors.New("project message not found")
	ErrTaskNotFound           = errors.New("project task not found")
	ErrInvalidUUID            = errors.New("invalid uuid format")
	ErrInvalidAuthorType      = errors.New("invalid author type: must be user, agent, or system")
	ErrInvalidTaskStatus      = errors.New("invalid task status: must be backlog, todo, doing, review, or done")
	ErrInvalidTaskPriority    = errors.New("invalid task priority: must be low, normal, high, or urgent")
	ErrInvalidExecutionStatus = errors.New("invalid execution status: must be idle, running, completed, or failed")
	ErrEmptyRoomTitle         = errors.New("room title cannot be empty")
	ErrEmptyTaskTitle         = errors.New("task title cannot be empty")
	ErrEmptyMessageContent    = errors.New("message content cannot be empty")
	ErrDuplicateRoom          = errors.New("project room already exists")
	ErrDuplicateMessage       = errors.New("project message already exists")
	ErrDuplicateTask          = errors.New("project task already exists")
)

var uuidRegex = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

// IsValidUUID validates standard RFC 4122 UUID string format.
func IsValidUUID(u string) bool {
	return uuidRegex.MatchString(strings.TrimSpace(u))
}

// GenerateUUID produces a cryptographically secure RFC 4122 v4 UUID string.
func GenerateUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := time.Now().UnixNano()
		return fmt.Sprintf("%08x-%04x-4%03x-%04x-%012x",
			uint32(now),
			uint16(now>>32),
			uint16(now>>48)&0x0fff,
			0x8000|(uint16(now>>16)&0x3fff),
			uint64(now)&0xffffffffffff)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// GenerateDeterministicUUID generates an RFC 4122 v5 deterministic UUID from namespace and name.
func GenerateDeterministicUUID(namespace, name string) string {
	h := sha1.New()
	h.Write([]byte(namespace))
	h.Write([]byte(":" + name))
	sum := h.Sum(nil)
	var b [16]byte
	copy(b[:], sum[:16])
	b[6] = (b[6] & 0x0f) | 0x50 // Version 5
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// NormalizeAuthorType validates and returns lowercase author type.
func NormalizeAuthorType(authorType string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(authorType))
	switch norm {
	case "user", "agent", "system":
		return norm, nil
	default:
		return "", ErrInvalidAuthorType
	}
}

// NormalizeTaskStatus validates and returns lowercase task status.
func NormalizeTaskStatus(status string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(status))
	switch norm {
	case "backlog", "todo", "queued", "doing", "review", "done", "failed", "blocked":
		return norm, nil
	case "canceled", "cancelled":
		return "cancelled", nil
	default:
		return "", ErrInvalidTaskStatus
	}
}

// NormalizeTaskPriority validates and returns lowercase task priority.
func NormalizeTaskPriority(priority string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(priority))
	switch norm {
	case "low", "normal", "high", "urgent":
		return norm, nil
	default:
		return "", ErrInvalidTaskPriority
	}
}

// NormalizeTaskExecutionStatus validates and returns lowercase task execution status.
func NormalizeTaskExecutionStatus(status string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(status))
	if norm == "" {
		return "idle", nil
	}
	switch norm {
	case "idle", "running", "completed", "failed":
		return norm, nil
	default:
		return "", ErrInvalidExecutionStatus
	}
}

const (
	// ActorTypeTaskSession marks isolated chat rooms and messages created by a bound task session.
	ActorTypeTaskSession = "task_session"
	// TaskSessionActorHandle is the explicit actor handle for isolated task-session test chat.
	TaskSessionActorHandle = "@cuan"
)

// ProjectRoom represents a collaboration and discussion room bound to a project.
type ProjectRoom struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	Title           string     `json:"title"`
	Topic           string     `json:"topic"`
	ActorType       string     `json:"actor_type,omitempty"`
	ActorHandle     string     `json:"actor_handle,omitempty"`
	CreatedByTaskID string     `json:"created_by_task_id,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
}

// ProjectRoomDTO is the public Data Transfer Object for ProjectRoom.
type ProjectRoomDTO struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	Title           string     `json:"title"`
	Topic           string     `json:"topic"`
	ActorType       string     `json:"actor_type,omitempty"`
	ActorHandle     string     `json:"actor_handle,omitempty"`
	CreatedByTaskID string     `json:"created_by_task_id,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
}

// ToDTO converts a ProjectRoom to its public DTO.
func (r *ProjectRoom) ToDTO() ProjectRoomDTO {
	return ProjectRoomDTO{
		ID:              r.ID,
		ProjectID:       r.ProjectID,
		Title:           r.Title,
		Topic:           r.Topic,
		ActorType:       r.ActorType,
		ActorHandle:     r.ActorHandle,
		CreatedByTaskID: r.CreatedByTaskID,
		CreatedAt:       r.CreatedAt,
		UpdatedAt:       r.UpdatedAt,
		ResolvedAt:      r.ResolvedAt,
	}
}

// ProjectMessage represents an individual chat or agent interaction message within a room.
type ProjectMessage struct {
	ID           string    `json:"id"`
	RoomID       string    `json:"room_id"`
	AuthorType   string    `json:"author_type"` // 'user', 'agent', 'system'
	AuthorID     string    `json:"author_id"`
	AuthorName   string    `json:"author_name"`
	ActorType    string    `json:"actor_type,omitempty"`
	ActorHandle  string    `json:"actor_handle,omitempty"`
	SourceTaskID  string          `json:"source_task_id,omitempty"`
	Content       string          `json:"content"`
	PromptChoices json.RawMessage `json:"prompt_choices,omitempty"`
	ReplyToID     *string         `json:"reply_to_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// ProjectMessageDTO is the public Data Transfer Object for ProjectMessage.
type ProjectMessageDTO struct {
	ID            string          `json:"id"`
	RoomID        string          `json:"room_id"`
	AuthorType    string          `json:"author_type"`
	AuthorID      string          `json:"author_id"`
	AuthorName    string          `json:"author_name"`
	ActorType     string          `json:"actor_type,omitempty"`
	ActorHandle   string          `json:"actor_handle,omitempty"`
	SourceTaskID  string          `json:"source_task_id,omitempty"`
	Content       string          `json:"content"`
	PromptChoices json.RawMessage `json:"prompt_choices,omitempty"`
	ReplyToID     *string         `json:"reply_to_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// ToDTO converts a ProjectMessage to its public DTO.
func (m *ProjectMessage) ToDTO() ProjectMessageDTO {
	return ProjectMessageDTO{
		ID:            m.ID,
		RoomID:        m.RoomID,
		AuthorType:    m.AuthorType,
		AuthorID:      m.AuthorID,
		AuthorName:    m.AuthorName,
		ActorType:     m.ActorType,
		ActorHandle:   m.ActorHandle,
		SourceTaskID:  m.SourceTaskID,
		Content:       m.Content,
		PromptChoices: m.PromptChoices,
		ReplyToID:     m.ReplyToID,
		CreatedAt:     m.CreatedAt,
		UpdatedAt:     m.UpdatedAt,
	}
}

func nullableJSONParam(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func scanRawJSONBytes(raw sql.NullString) json.RawMessage {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	return json.RawMessage(raw.String)
}

// DoDItem represents a single checklist item in a task's Definition of Done.
type DoDItem struct {
	ID        string `json:"id,omitempty"`
	Text      string `json:"text"`
	Completed bool   `json:"completed"`
}

// ProjectTask represents a structured task with fan-out hierarchy and multi-project batch capabilities.
type ProjectTask struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	ProjectIDs      []string   `json:"project_ids,omitempty"`
	RoomID          *string    `json:"room_id,omitempty"`
	Title           string     `json:"title"`
	Description     string     `json:"description"`
	Status          string     `json:"status"`   // 'backlog', 'doing', 'review', 'done'
	Priority        string     `json:"priority"` // 'low', 'normal', 'high', 'urgent'
	DoDChecklist    []DoDItem  `json:"dod_checklist"`
	AssigneeID      *string    `json:"assignee_id,omitempty"`
	ParentTaskID    *string    `json:"parent_task_id,omitempty"` // For fan-out hierarchy
	BatchID         *string    `json:"batch_id,omitempty"`       // For multi-project batch grouping
	Tags            []string   `json:"tags"`                     // For tag selectors e.g. ["wordpress", "adsense"]
	AgentOutput     string     `json:"agent_output"`             // Generated agent output/deliverables
	ExecutionStatus string     `json:"execution_status"`         // 'idle', 'running', 'completed', 'failed'
	ScheduledAt     *time.Time `json:"scheduled_at,omitempty"`   // Publication schedule
	PublishedAt     *time.Time `json:"published_at,omitempty"`   // Publication timestamp
	PublicationURL  string     `json:"publication_url"`          // URL of published post/article
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ProjectTaskDTO is the public Data Transfer Object for ProjectTask.
type ProjectTaskDTO struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	ProjectIDs      []string   `json:"project_ids,omitempty"`
	RoomID          *string    `json:"room_id,omitempty"`
	Title           string     `json:"title"`
	Description     string     `json:"description"`
	Status          string     `json:"status"`
	Priority        string     `json:"priority"`
	DoDChecklist    []DoDItem  `json:"dod_checklist"`
	AssigneeID      *string    `json:"assignee_id,omitempty"`
	ParentTaskID    *string    `json:"parent_task_id,omitempty"`
	BatchID         *string    `json:"batch_id,omitempty"`
	Tags            []string   `json:"tags"`
	AgentOutput     string     `json:"agent_output"`
	ExecutionStatus string     `json:"execution_status"`
	ScheduledAt     *time.Time `json:"scheduled_at,omitempty"`
	PublishedAt     *time.Time `json:"published_at,omitempty"`
	PublicationURL  string     `json:"publication_url"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ToDTO converts a ProjectTask to its public DTO.
func (t *ProjectTask) ToDTO() ProjectTaskDTO {
	tagsCopy := make([]string, len(t.Tags))
	copy(tagsCopy, t.Tags)
	checklistCopy := make([]DoDItem, len(t.DoDChecklist))
	copy(checklistCopy, t.DoDChecklist)

	execStatus := t.ExecutionStatus
	if execStatus == "" {
		execStatus = "idle"
	}

	pidsCopy := make([]string, len(t.ProjectIDs))
	copy(pidsCopy, t.ProjectIDs)
	if len(pidsCopy) == 0 && t.ProjectID != "" {
		pidsCopy = []string{t.ProjectID}
	}

	var scheduledAt *time.Time
	if t.ScheduledAt != nil {
		st := *t.ScheduledAt
		scheduledAt = &st
	}
	var publishedAt *time.Time
	if t.PublishedAt != nil {
		pt := *t.PublishedAt
		publishedAt = &pt
	}

	return ProjectTaskDTO{
		ID:              t.ID,
		ProjectID:       t.ProjectID,
		ProjectIDs:      pidsCopy,
		RoomID:          t.RoomID,
		Title:           t.Title,
		Description:     t.Description,
		Status:          t.Status,
		Priority:        t.Priority,
		DoDChecklist:    checklistCopy,
		AssigneeID:      t.AssigneeID,
		ParentTaskID:    t.ParentTaskID,
		BatchID:         t.BatchID,
		Tags:            tagsCopy,
		AgentOutput:     t.AgentOutput,
		ExecutionStatus: execStatus,
		ScheduledAt:     scheduledAt,
		PublishedAt:     publishedAt,
		PublicationURL:  t.PublicationURL,
		CreatedAt:       t.CreatedAt,
		UpdatedAt:       t.UpdatedAt,
	}
}

// ProjectTaskFilter holds criteria for filtering project tasks.
type ProjectTaskFilter struct {
	ProjectID       string
	RoomID          *string
	Status          string
	Priority        string
	ParentTaskID    *string
	BatchID         *string
	Tag             string
	AssigneeID      *string
	ExecutionStatus string
}

// ProjectStudioRepository defines data operations for Project Rooms, Messages, and Tasks.
type ProjectStudioRepository interface {
	// Rooms
	CreateRoom(ctx context.Context, room *ProjectRoom) error
	GetRoomByID(ctx context.Context, id string) (*ProjectRoom, error)
	ListRoomsByProjectID(ctx context.Context, projectID string) ([]ProjectRoom, error)
	ListAllRooms(ctx context.Context) ([]ProjectRoom, error)
	UpdateRoom(ctx context.Context, room *ProjectRoom) error
	SetRoomResolved(ctx context.Context, id string, at *time.Time) error
	DeleteRoom(ctx context.Context, id string) error

	// Messages
	CreateMessage(ctx context.Context, msg *ProjectMessage) error
	GetMessageByID(ctx context.Context, id string) (*ProjectMessage, error)
	ListMessagesByRoomID(ctx context.Context, roomID string) ([]ProjectMessage, error)
	// ListRecentMessagesByRoomID returns at most limit newest messages in chronological order.
	// A non-positive limit returns an empty list.
	ListRecentMessagesByRoomID(ctx context.Context, roomID string, limit int) ([]ProjectMessage, error)
	ListAllMessages(ctx context.Context) (map[string][]ProjectMessage, error)
	ListRecentMessages(ctx context.Context, limitPerRoom int) (map[string][]ProjectMessage, error)
	// SearchMessagesByContent returns newest-first visible matches containing
	// query, at most limitPerRoom matches per room (no global newest-first
	// cap, so a busy room cannot starve an older matching room out of the
	// results). Internal review inputs and transient system notices are
	// excluded before the per-room bound, so hidden matches cannot crowd
	// out a room's older visible match.
	SearchMessagesByContent(ctx context.Context, query string, limitPerRoom int) ([]ProjectMessage, error)
	UpdateMessage(ctx context.Context, msg *ProjectMessage) error
	DeleteMessage(ctx context.Context, id string) error

	// Tasks
	CreateTask(ctx context.Context, task *ProjectTask) error
	GetTaskByID(ctx context.Context, id string) (*ProjectTask, error)
	ListTasksByProjectID(ctx context.Context, projectID string) ([]ProjectTask, error)
	ListTasksByRoomID(ctx context.Context, roomID string) ([]ProjectTask, error)
	ListTasksByParentID(ctx context.Context, parentTaskID string) ([]ProjectTask, error)
	ListTasksByBatchID(ctx context.Context, batchID string) ([]ProjectTask, error)
	ListTasksByTag(ctx context.Context, tag string) ([]ProjectTask, error)
	ListTasks(ctx context.Context, filter ProjectTaskFilter) ([]ProjectTask, error)
	UpdateTask(ctx context.Context, task *ProjectTask) error
	UpdateTaskStatus(ctx context.Context, id string, status string) error
	UpdateTaskExecution(ctx context.Context, id string, executionStatus string, agentOutput string) error
	DeleteTask(ctx context.Context, id string) error
}

// ProjectStudioMessagePageRepository provides bounded, chronological Inbox
// history reads. VisibleBefore is the number of visible messages before the
// cursor (or the visible room total when the cursor is empty), preserving the
// historical numeric DTO IDs without loading every message body into Go.
type ProjectStudioMessagePageRepository interface {
	ListVisibleMessagesByRoomIDPage(ctx context.Context, roomID string, limit int, beforeID string, fileDeliveryReplyTo map[string]string) (messages []ProjectMessage, visibleBefore int64, hasMore bool, err error)
	ListInboxMessageStateCandidates(ctx context.Context, roomID string, replyToIDs []string, contentNeedle string) ([]ProjectMessage, error)
}

// SQLProjectStudioRepository implements ProjectStudioRepository using PostgreSQL.
type SQLProjectStudioRepository struct {
	db *sql.DB
}

// NewSQLProjectStudioRepository creates a new SQLProjectStudioRepository instance.
func NewSQLProjectStudioRepository(db *sql.DB) *SQLProjectStudioRepository {
	return &SQLProjectStudioRepository{db: db}
}

// CreateRoom inserts a new project room.
func (r *SQLProjectStudioRepository) CreateRoom(ctx context.Context, room *ProjectRoom) error {
	if room == nil {
		return errors.New("project room cannot be nil")
	}
	if strings.TrimSpace(room.ProjectID) == "" {
		return ErrEmptyProjectID
	}
	if strings.TrimSpace(room.Title) == "" {
		return ErrEmptyRoomTitle
	}
	if strings.TrimSpace(room.ID) == "" {
		room.ID = GenerateUUID()
	} else if !IsValidUUID(room.ID) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, room.ID)
	}

	now := time.Now().UTC()
	if room.CreatedAt.IsZero() {
		room.CreatedAt = now
	}
	room.UpdatedAt = now

	query := `
		INSERT INTO project_rooms (id, project_id, title, topic, actor_type, actor_handle, created_by_task_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := r.db.ExecContext(ctx, query,
		room.ID,
		room.ProjectID,
		room.Title,
		room.Topic,
		room.ActorType,
		room.ActorHandle,
		room.CreatedByTaskID,
		room.CreatedAt,
		room.UpdatedAt,
	)
	if err != nil {
		if IsUniqueConstraintError(err) {
			return ErrDuplicateRoom
		}
		return fmt.Errorf("create project room: %w", err)
	}
	return nil
}

// GetRoomByID retrieves a project room by its UUID.
func (r *SQLProjectStudioRepository) GetRoomByID(ctx context.Context, id string) (*ProjectRoom, error) {
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, id)
	}

	query := `
		SELECT id, project_id, title, topic, actor_type, actor_handle, created_by_task_id, created_at, updated_at, resolved_at
		FROM project_rooms
		WHERE id = $1
	`
	var room ProjectRoom
	row := r.db.QueryRowContext(ctx, query, id)
	err := row.Scan(
		&room.ID,
		&room.ProjectID,
		&room.Title,
		&room.Topic,
		&room.ActorType,
		&room.ActorHandle,
		&room.CreatedByTaskID,
		&room.CreatedAt,
		&room.UpdatedAt,
		&room.ResolvedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRoomNotFound
		}
		return nil, fmt.Errorf("get project room by id: %w", err)
	}
	return &room, nil
}

// ListRoomsByProjectID lists all rooms belonging to a project ordered by creation time.
func (r *SQLProjectStudioRepository) ListRoomsByProjectID(ctx context.Context, projectID string) ([]ProjectRoom, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, ErrEmptyProjectID
	}

	query := `
		SELECT id, project_id, title, topic, actor_type, actor_handle, created_by_task_id, created_at, updated_at, resolved_at
		FROM project_rooms
		WHERE project_id = $1
		ORDER BY created_at ASC
	`
	rows, err := r.db.QueryContext(ctx, query, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project rooms: %w", err)
	}
	defer rows.Close()

	var list []ProjectRoom
	for rows.Next() {
		var room ProjectRoom
		if err := rows.Scan(
			&room.ID,
			&room.ProjectID,
			&room.Title,
			&room.Topic,
			&room.ActorType,
			&room.ActorHandle,
			&room.CreatedByTaskID,
			&room.CreatedAt,
			&room.UpdatedAt,
			&room.ResolvedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project room: %w", err)
		}
		list = append(list, room)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project rooms: %w", err)
	}
	return list, nil
}

// ListAllRooms lists all project rooms across all projects, ordered by updated_at desc.
func (r *SQLProjectStudioRepository) ListAllRooms(ctx context.Context) ([]ProjectRoom, error) {
	query := `
		SELECT id, project_id, title, topic, actor_type, actor_handle, created_by_task_id, created_at, updated_at, resolved_at
		FROM project_rooms
		ORDER BY updated_at DESC, created_at DESC
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list all project rooms: %w", err)
	}
	defer rows.Close()

	var list []ProjectRoom
	for rows.Next() {
		var room ProjectRoom
		if err := rows.Scan(
			&room.ID,
			&room.ProjectID,
			&room.Title,
			&room.Topic,
			&room.ActorType,
			&room.ActorHandle,
			&room.CreatedByTaskID,
			&room.CreatedAt,
			&room.UpdatedAt,
			&room.ResolvedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project room: %w", err)
		}
		list = append(list, room)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate all project rooms: %w", err)
	}
	return list, nil
}

// UpdateRoom updates a room's title and topic.
func (r *SQLProjectStudioRepository) UpdateRoom(ctx context.Context, room *ProjectRoom) error {
	if room == nil {
		return errors.New("project room cannot be nil")
	}
	if !IsValidUUID(room.ID) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, room.ID)
	}
	if strings.TrimSpace(room.Title) == "" {
		return ErrEmptyRoomTitle
	}

	now := time.Now().UTC()
	room.UpdatedAt = now

	projectID := strings.TrimSpace(room.ProjectID)
	if projectID == "" {
		projectID = "default"
	}

	query := `
		UPDATE project_rooms
		SET title = $2, topic = $3, project_id = $4, updated_at = $5
		WHERE id = $1
	`
	res, err := r.db.ExecContext(ctx, query, room.ID, room.Title, room.Topic, projectID, room.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update project room: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update project room rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrRoomNotFound
	}
	return nil
}

// DeleteRoom deletes a room by ID (cascades to messages and sets room_id to null on tasks).
func (r *SQLProjectStudioRepository) DeleteRoom(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, id)
	}

	query := `DELETE FROM project_rooms WHERE id = $1`
	res, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("delete project room: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete project room rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrRoomNotFound
	}
	return nil
}

// CreateMessage inserts a new message in a room.
func (r *SQLProjectStudioRepository) CreateMessage(ctx context.Context, msg *ProjectMessage) error {
	if msg == nil {
		return errors.New("project message cannot be nil")
	}
	if !IsValidUUID(msg.RoomID) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, msg.RoomID)
	}
	if strings.TrimSpace(msg.Content) == "" {
		return ErrEmptyMessageContent
	}
	normAuthor, err := NormalizeAuthorType(msg.AuthorType)
	if err != nil {
		return err
	}
	msg.AuthorType = normAuthor

	if strings.TrimSpace(msg.ID) == "" {
		msg.ID = GenerateUUID()
	} else if !IsValidUUID(msg.ID) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, msg.ID)
	}

	if msg.ReplyToID != nil && strings.TrimSpace(*msg.ReplyToID) != "" {
		if !IsValidUUID(*msg.ReplyToID) {
			return fmt.Errorf("%w: reply_to_id %s", ErrInvalidUUID, *msg.ReplyToID)
		}
	} else {
		msg.ReplyToID = nil
	}

	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	msg.UpdatedAt = now

	query := `
		INSERT INTO project_messages (
			id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err = r.db.ExecContext(ctx, query,
		msg.ID,
		msg.RoomID,
		msg.AuthorType,
		msg.AuthorID,
		msg.AuthorName,
		msg.ActorType,
		msg.ActorHandle,
		msg.SourceTaskID,
		msg.Content,
		nullableJSONParam(msg.PromptChoices),
		msg.ReplyToID,
		msg.CreatedAt,
		msg.UpdatedAt,
	)
	if err != nil {
		if IsUniqueConstraintError(err) {
			return ErrDuplicateMessage
		}
		return fmt.Errorf("create project message: %w", err)
	}
	if err := insertMessageAttachmentLinks(ctx, r.db, msg.ID, msg.RoomID, msg.Content, msg.CreatedAt); err != nil {
		return fmt.Errorf("index message attachment links: %w", err)
	}
	return nil
}

// GetMessageByID retrieves a project message by ID.
func (r *SQLProjectStudioRepository) GetMessageByID(ctx context.Context, id string) (*ProjectMessage, error) {
	id = strings.TrimPrefix(strings.TrimSpace(id), "msg_")
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: message id %s", ErrInvalidUUID, id)
	}

	query := `
		SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		FROM project_messages
		WHERE id = $1
	`
	var msg ProjectMessage
	var rawPromptChoices sql.NullString
	row := r.db.QueryRowContext(ctx, query, id)
	err := row.Scan(
		&msg.ID,
		&msg.RoomID,
		&msg.AuthorType,
		&msg.AuthorID,
		&msg.AuthorName,
		&msg.ActorType,
		&msg.ActorHandle,
		&msg.SourceTaskID,
		&msg.Content,
		&rawPromptChoices,
		&msg.ReplyToID,
		&msg.CreatedAt,
		&msg.UpdatedAt,
	)
	msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMessageNotFound
		}
		return nil, fmt.Errorf("get project message by id: %w", err)
	}
	return &msg, nil
}

// ListMessagesByRoomID lists all messages in a room chronologically.
func (r *SQLProjectStudioRepository) ListMessagesByRoomID(ctx context.Context, roomID string) ([]ProjectMessage, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}

	query := `
		SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		FROM project_messages
		WHERE room_id = $1
		ORDER BY created_at ASC
	`
	rows, err := r.db.QueryContext(ctx, query, roomID)
	if err != nil {
		return nil, fmt.Errorf("list project messages: %w", err)
	}
	defer rows.Close()

	var list []ProjectMessage
	for rows.Next() {
		var msg ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&msg.ID,
			&msg.RoomID,
			&msg.AuthorType,
			&msg.AuthorID,
			&msg.AuthorName,
			&msg.ActorType,
			&msg.ActorHandle,
			&msg.SourceTaskID,
			&msg.Content,
			&rawPromptChoices,
			&msg.ReplyToID,
			&msg.CreatedAt,
			&msg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project message: %w", err)
		}
		msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		list = append(list, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project messages: %w", err)
	}
	return list, nil
}

// ListRecentMessagesByRoomID returns at most limit newest messages in chronological order.
// The room/created_at/id index bounds the database read to the requested tail.
func (r *SQLProjectStudioRepository) ListRecentMessagesByRoomID(ctx context.Context, roomID string, limit int) ([]ProjectMessage, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	if limit <= 0 {
		return []ProjectMessage{}, nil
	}
	if limit > 500 {
		limit = 500
	}

	query := `
		SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		FROM project_messages
		WHERE room_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2
	`
	rows, err := r.db.QueryContext(ctx, query, roomID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent project messages in room: %w", err)
	}
	defer rows.Close()

	list := make([]ProjectMessage, 0, limit)
	for rows.Next() {
		var msg ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&msg.ID,
			&msg.RoomID,
			&msg.AuthorType,
			&msg.AuthorID,
			&msg.AuthorName,
			&msg.ActorType,
			&msg.ActorHandle,
			&msg.SourceTaskID,
			&msg.Content,
			&rawPromptChoices,
			&msg.ReplyToID,
			&msg.CreatedAt,
			&msg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan recent project message: %w", err)
		}
		msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		list = append(list, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent project messages: %w", err)
	}
	for left, right := 0, len(list)-1; left < right; left, right = left+1, right-1 {
		list[left], list[right] = list[right], list[left]
	}
	return list, nil
}

// ListAllMessages lists all messages grouped by room_id chronologically in a single query.
func (r *SQLProjectStudioRepository) ListAllMessages(ctx context.Context) (map[string][]ProjectMessage, error) {
	query := `
		SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		FROM project_messages
		ORDER BY created_at ASC
	`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list all project messages: %w", err)
	}
	defer rows.Close()

	list := make(map[string][]ProjectMessage)
	for rows.Next() {
		var msg ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&msg.ID,
			&msg.RoomID,
			&msg.AuthorType,
			&msg.AuthorID,
			&msg.AuthorName,
			&msg.ActorType,
			&msg.ActorHandle,
			&msg.SourceTaskID,
			&msg.Content,
			&rawPromptChoices,
			&msg.ReplyToID,
			&msg.CreatedAt,
			&msg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project message: %w", err)
		}
		msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		list[msg.RoomID] = append(list[msg.RoomID], msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project messages: %w", err)
	}
	return list, nil
}

// ListRecentMessages lists at most limitPerRoom messages grouped by room_id chronologically in a single query.
// It leverages idx_project_messages_room_created_at via CROSS JOIN LATERAL for sub-millisecond execution.
func (r *SQLProjectStudioRepository) ListRecentMessages(ctx context.Context, limitPerRoom int) (map[string][]ProjectMessage, error) {
	if limitPerRoom <= 0 {
		return r.ListAllMessages(ctx)
	}
	query := `
		SELECT m.id, m.room_id, m.author_type, m.author_id, m.author_name, m.actor_type, m.actor_handle, m.source_task_id, m.content, m.prompt_choices, m.reply_to_id, m.created_at, m.updated_at
		FROM project_rooms r
		CROSS JOIN LATERAL (
			SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
			FROM project_messages
			WHERE room_id = r.id
			ORDER BY created_at DESC
			LIMIT $1
		) m
		ORDER BY m.created_at ASC
	`
	rows, err := r.db.QueryContext(ctx, query, limitPerRoom)
	if err != nil {
		return nil, fmt.Errorf("list recent project messages: %w", err)
	}
	defer rows.Close()

	list := make(map[string][]ProjectMessage)
	for rows.Next() {
		var msg ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(
			&msg.ID,
			&msg.RoomID,
			&msg.AuthorType,
			&msg.AuthorID,
			&msg.AuthorName,
			&msg.ActorType,
			&msg.ActorHandle,
			&msg.SourceTaskID,
			&msg.Content,
			&rawPromptChoices,
			&msg.ReplyToID,
			&msg.CreatedAt,
			&msg.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project message: %w", err)
		}
		msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		list[msg.RoomID] = append(list[msg.RoomID], msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project messages: %w", err)
	}
	return list, nil
}

// SearchMessagesByContent returns newest-first visible messages whose content
// contains the query (case-insensitive substring, no pattern interpretation),
// capped at limitPerRoom matches per room. The per-room cap replaces a global
// newest-first LIMIT: with a global cap, more than `limit` newer matches in
// busy rooms would silently hide every older matching room. Hidden messages
// (internal review inputs and transient system notices) are excluded in the
// same WHERE clause, before ROW_NUMBER ranks the visible matches, so they
// never consume the per-room bound.
func (r *SQLProjectStudioRepository) SearchMessagesByContent(ctx context.Context, query string, limitPerRoom int) ([]ProjectMessage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []ProjectMessage{}, nil
	}
	if limitPerRoom <= 0 {
		limitPerRoom = 1
	}
	visibleCondition, visibleArgs := visibleInboxSearchCondition(2)
	limitParam := 2 + len(visibleArgs)
	args := make([]interface{}, 0, len(visibleArgs)+2)
	args = append(args, query)
	args = append(args, visibleArgs...)
	args = append(args, limitPerRoom)
	searchQuery := `
		SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at
		FROM (
			SELECT id, room_id, author_type, author_id, author_name, actor_type, actor_handle, source_task_id, content, prompt_choices, reply_to_id, created_at, updated_at,
				ROW_NUMBER() OVER (PARTITION BY room_id ORDER BY created_at DESC, id DESC) AS room_rank
			FROM project_messages
			WHERE strpos(lower(content), lower($1)) > 0 AND ` + visibleCondition + `
		) ranked
		WHERE room_rank <= $` + fmt.Sprintf("%d", limitParam) + `
		ORDER BY created_at DESC, id DESC
	`
	rows, err := r.db.QueryContext(ctx, searchQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search project messages: %w", err)
	}
	defer rows.Close()
	list := []ProjectMessage{}
	for rows.Next() {
		var msg ProjectMessage
		var rawPromptChoices sql.NullString
		if err := rows.Scan(&msg.ID, &msg.RoomID, &msg.AuthorType, &msg.AuthorID, &msg.AuthorName, &msg.ActorType, &msg.ActorHandle, &msg.SourceTaskID, &msg.Content, &rawPromptChoices, &msg.ReplyToID, &msg.CreatedAt, &msg.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan searched project message: %w", err)
		}
		msg.PromptChoices = scanRawJSONBytes(rawPromptChoices)
		list = append(list, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate searched project messages: %w", err)
	}
	return list, nil
}

// UpdateMessage updates a message's content.
func (r *SQLProjectStudioRepository) UpdateMessage(ctx context.Context, msg *ProjectMessage) error {
	if msg == nil {
		return errors.New("project message cannot be nil")
	}
	if !IsValidUUID(msg.ID) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, msg.ID)
	}
	if strings.TrimSpace(msg.Content) == "" {
		return ErrEmptyMessageContent
	}

	now := time.Now().UTC()
	msg.UpdatedAt = now

	query := `
		UPDATE project_messages
		SET content = $2, updated_at = $3
		WHERE id = $1
		RETURNING room_id, created_at
	`
	var roomID string
	var createdAt time.Time
	err := r.db.QueryRowContext(ctx, query, msg.ID, msg.Content, msg.UpdatedAt).Scan(&roomID, &createdAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMessageNotFound
		}
		return fmt.Errorf("update project message: %w", err)
	}
	if err := replaceMessageAttachmentLinks(ctx, r.db, msg.ID, roomID, msg.Content, createdAt); err != nil {
		return fmt.Errorf("reindex message attachment links: %w", err)
	}
	return nil
}

// DeleteMessage deletes a message by ID.
func (r *SQLProjectStudioRepository) DeleteMessage(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, id)
	}

	query := `DELETE FROM project_messages WHERE id = $1`
	res, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("delete project message: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete project message rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrMessageNotFound
	}
	return nil
}

// CreateTask inserts a new project task.
func (r *SQLProjectStudioRepository) CreateTask(ctx context.Context, task *ProjectTask) error {
	if task == nil {
		return errors.New("project task cannot be nil")
	}
	if strings.TrimSpace(task.ProjectID) == "" {
		return ErrEmptyProjectID
	}
	if strings.TrimSpace(task.Title) == "" {
		return ErrEmptyTaskTitle
	}

	normStatus, err := NormalizeTaskStatus(task.Status)
	if err != nil {
		if strings.TrimSpace(task.Status) == "" {
			normStatus = "backlog"
		} else {
			return err
		}
	}
	task.Status = normStatus

	normPriority, err := NormalizeTaskPriority(task.Priority)
	if err != nil {
		if strings.TrimSpace(task.Priority) == "" {
			normPriority = "normal"
		} else {
			return err
		}
	}
	task.Priority = normPriority

	if strings.TrimSpace(task.ID) == "" {
		task.ID = GenerateUUID()
	} else if !IsValidUUID(task.ID) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, task.ID)
	}

	if task.RoomID != nil && strings.TrimSpace(*task.RoomID) != "" {
		if !IsValidUUID(*task.RoomID) {
			return fmt.Errorf("%w: room id %s", ErrInvalidUUID, *task.RoomID)
		}
	} else {
		task.RoomID = nil
	}

	if task.ParentTaskID != nil && strings.TrimSpace(*task.ParentTaskID) != "" {
		if !IsValidUUID(*task.ParentTaskID) {
			return fmt.Errorf("%w: parent_task_id %s", ErrInvalidUUID, *task.ParentTaskID)
		}
	} else {
		task.ParentTaskID = nil
	}

	if task.DoDChecklist == nil {
		task.DoDChecklist = []DoDItem{}
	}
	dodBytes, err := json.Marshal(task.DoDChecklist)
	if err != nil {
		return fmt.Errorf("marshal dod_checklist: %w", err)
	}

	if task.Tags == nil {
		task.Tags = []string{}
	}
	tagsBytes, err := json.Marshal(task.Tags)
	if err != nil {
		return fmt.Errorf("marshal tags: %w", err)
	}

	normExecution, err := NormalizeTaskExecutionStatus(task.ExecutionStatus)
	if err != nil {
		return err
	}
	task.ExecutionStatus = normExecution

	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now

	query := `
		INSERT INTO project_tasks (
			id, project_id, room_id, title, description, status, priority,
			dod_checklist, assignee_id, parent_task_id, batch_id, tags,
			agent_output, execution_status,
			scheduled_at, published_at, publication_url,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
	`
	_, err = r.db.ExecContext(ctx, query,
		task.ID,
		task.ProjectID,
		task.RoomID,
		task.Title,
		task.Description,
		task.Status,
		task.Priority,
		dodBytes,
		task.AssigneeID,
		task.ParentTaskID,
		task.BatchID,
		tagsBytes,
		task.AgentOutput,
		task.ExecutionStatus,
		task.ScheduledAt,
		task.PublishedAt,
		task.PublicationURL,
		task.CreatedAt,
		task.UpdatedAt,
	)
	if err != nil {
		if IsUniqueConstraintError(err) {
			return ErrDuplicateTask
		}
		return fmt.Errorf("create project task: %w", err)
	}
	return nil
}

// GetTaskByID retrieves a project task by its UUID.
func (r *SQLProjectStudioRepository) GetTaskByID(ctx context.Context, id string) (*ProjectTask, error) {
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}

	query := `
		SELECT id, project_id, room_id, title, description, status, priority,
		       dod_checklist, assignee_id, parent_task_id, batch_id, tags,
		       COALESCE(agent_output, ''), COALESCE(execution_status, 'idle'),
		       scheduled_at, published_at, COALESCE(publication_url, ''),
		       created_at, updated_at
		FROM project_tasks
		WHERE id = $1
	`
	var task ProjectTask
	var dodBytes, tagsBytes []byte
	var scheduledAt, publishedAt sql.NullTime

	row := r.db.QueryRowContext(ctx, query, id)
	err := row.Scan(
		&task.ID,
		&task.ProjectID,
		&task.RoomID,
		&task.Title,
		&task.Description,
		&task.Status,
		&task.Priority,
		&dodBytes,
		&task.AssigneeID,
		&task.ParentTaskID,
		&task.BatchID,
		&tagsBytes,
		&task.AgentOutput,
		&task.ExecutionStatus,
		&scheduledAt,
		&publishedAt,
		&task.PublicationURL,
		&task.CreatedAt,
		&task.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, fmt.Errorf("get project task by id: %w", err)
	}

	if scheduledAt.Valid {
		task.ScheduledAt = &scheduledAt.Time
	}
	if publishedAt.Valid {
		task.PublishedAt = &publishedAt.Time
	}

	task.DoDChecklist = []DoDItem{}
	if len(dodBytes) > 0 {
		_ = json.Unmarshal(dodBytes, &task.DoDChecklist)
	}
	task.Tags = []string{}
	if len(tagsBytes) > 0 {
		_ = json.Unmarshal(tagsBytes, &task.Tags)
	}

	return &task, nil
}

// ListTasksByProjectID retrieves tasks belonging to a project.
func (r *SQLProjectStudioRepository) ListTasksByProjectID(ctx context.Context, projectID string) ([]ProjectTask, error) {
	return r.ListTasks(ctx, ProjectTaskFilter{ProjectID: projectID})
}

// ListTasksByRoomID retrieves tasks linked to a specific room.
func (r *SQLProjectStudioRepository) ListTasksByRoomID(ctx context.Context, roomID string) ([]ProjectTask, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	return r.ListTasks(ctx, ProjectTaskFilter{RoomID: &roomID})
}

// ListTasksByParentID retrieves child tasks for a parent task (fan-out hierarchy).
func (r *SQLProjectStudioRepository) ListTasksByParentID(ctx context.Context, parentTaskID string) ([]ProjectTask, error) {
	if !IsValidUUID(parentTaskID) {
		return nil, fmt.Errorf("%w: parent_task_id %s", ErrInvalidUUID, parentTaskID)
	}
	return r.ListTasks(ctx, ProjectTaskFilter{ParentTaskID: &parentTaskID})
}

// ListTasksByBatchID retrieves tasks grouped by a batch identifier.
func (r *SQLProjectStudioRepository) ListTasksByBatchID(ctx context.Context, batchID string) ([]ProjectTask, error) {
	if strings.TrimSpace(batchID) == "" {
		return nil, errors.New("batch_id cannot be empty")
	}
	return r.ListTasks(ctx, ProjectTaskFilter{BatchID: &batchID})
}

// ListTasksByTag retrieves tasks containing a specific tag in their tags array.
func (r *SQLProjectStudioRepository) ListTasksByTag(ctx context.Context, tag string) ([]ProjectTask, error) {
	if strings.TrimSpace(tag) == "" {
		return nil, errors.New("tag cannot be empty")
	}
	return r.ListTasks(ctx, ProjectTaskFilter{Tag: tag})
}

// ListTasks retrieves tasks matching the specified filter criteria.
func (r *SQLProjectStudioRepository) ListTasks(ctx context.Context, filter ProjectTaskFilter) ([]ProjectTask, error) {
	var conditions []string
	var args []interface{}
	argIdx := 1

	if strings.TrimSpace(filter.ProjectID) != "" {
		conditions = append(conditions, fmt.Sprintf("project_id = $%d", argIdx))
		args = append(args, filter.ProjectID)
		argIdx++
	}
	if filter.RoomID != nil {
		conditions = append(conditions, fmt.Sprintf("room_id = $%d", argIdx))
		args = append(args, *filter.RoomID)
		argIdx++
	}
	if strings.TrimSpace(filter.Status) != "" {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, strings.ToLower(strings.TrimSpace(filter.Status)))
		argIdx++
	}
	if strings.TrimSpace(filter.Priority) != "" {
		conditions = append(conditions, fmt.Sprintf("priority = $%d", argIdx))
		args = append(args, strings.ToLower(strings.TrimSpace(filter.Priority)))
		argIdx++
	}
	if filter.ParentTaskID != nil {
		conditions = append(conditions, fmt.Sprintf("parent_task_id = $%d", argIdx))
		args = append(args, *filter.ParentTaskID)
		argIdx++
	}
	if filter.BatchID != nil {
		conditions = append(conditions, fmt.Sprintf("batch_id = $%d", argIdx))
		args = append(args, *filter.BatchID)
		argIdx++
	}
	if strings.TrimSpace(filter.Tag) != "" {
		conditions = append(conditions, fmt.Sprintf("tags @> $%d::jsonb", argIdx))
		tagJSON, _ := json.Marshal([]string{strings.TrimSpace(filter.Tag)})
		args = append(args, string(tagJSON))
		argIdx++
	}
	if filter.AssigneeID != nil {
		conditions = append(conditions, fmt.Sprintf("assignee_id = $%d", argIdx))
		args = append(args, *filter.AssigneeID)
		argIdx++
	}
	if strings.TrimSpace(filter.ExecutionStatus) != "" {
		conditions = append(conditions, fmt.Sprintf("execution_status = $%d", argIdx))
		args = append(args, strings.ToLower(strings.TrimSpace(filter.ExecutionStatus)))
		argIdx++
	}

	query := `
		SELECT id, project_id, room_id, title, description, status, priority,
		       dod_checklist, assignee_id, parent_task_id, batch_id, tags,
		       COALESCE(agent_output, ''), COALESCE(execution_status, 'idle'),
		       scheduled_at, published_at, COALESCE(publication_url, ''),
		       created_at, updated_at
		FROM project_tasks
	`
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY created_at ASC"

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list project tasks: %w", err)
	}
	defer rows.Close()

	var list []ProjectTask
	for rows.Next() {
		var task ProjectTask
		var dodBytes, tagsBytes []byte
		var scheduledAt, publishedAt sql.NullTime

		if err := rows.Scan(
			&task.ID,
			&task.ProjectID,
			&task.RoomID,
			&task.Title,
			&task.Description,
			&task.Status,
			&task.Priority,
			&dodBytes,
			&task.AssigneeID,
			&task.ParentTaskID,
			&task.BatchID,
			&tagsBytes,
			&task.AgentOutput,
			&task.ExecutionStatus,
			&scheduledAt,
			&publishedAt,
			&task.PublicationURL,
			&task.CreatedAt,
			&task.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan project task: %w", err)
		}

		if scheduledAt.Valid {
			task.ScheduledAt = &scheduledAt.Time
		}
		if publishedAt.Valid {
			task.PublishedAt = &publishedAt.Time
		}

		task.DoDChecklist = []DoDItem{}
		if len(dodBytes) > 0 {
			_ = json.Unmarshal(dodBytes, &task.DoDChecklist)
		}
		task.Tags = []string{}
		if len(tagsBytes) > 0 {
			_ = json.Unmarshal(tagsBytes, &task.Tags)
		}

		list = append(list, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project tasks: %w", err)
	}
	return list, nil
}

// UpdateTask updates task details.
func (r *SQLProjectStudioRepository) UpdateTask(ctx context.Context, task *ProjectTask) error {
	if task == nil {
		return errors.New("project task cannot be nil")
	}
	if !IsValidUUID(task.ID) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, task.ID)
	}
	if strings.TrimSpace(task.Title) == "" {
		return ErrEmptyTaskTitle
	}

	normStatus, err := NormalizeTaskStatus(task.Status)
	if err != nil {
		return err
	}
	task.Status = normStatus

	normPriority, err := NormalizeTaskPriority(task.Priority)
	if err != nil {
		return err
	}
	task.Priority = normPriority

	normExecution, err := NormalizeTaskExecutionStatus(task.ExecutionStatus)
	if err != nil {
		return err
	}
	task.ExecutionStatus = normExecution

	if task.RoomID != nil && strings.TrimSpace(*task.RoomID) != "" {
		if !IsValidUUID(*task.RoomID) {
			return fmt.Errorf("%w: room id %s", ErrInvalidUUID, *task.RoomID)
		}
	} else {
		task.RoomID = nil
	}

	if task.ParentTaskID != nil && strings.TrimSpace(*task.ParentTaskID) != "" {
		if !IsValidUUID(*task.ParentTaskID) {
			return fmt.Errorf("%w: parent_task_id %s", ErrInvalidUUID, *task.ParentTaskID)
		}
	} else {
		task.ParentTaskID = nil
	}

	if task.DoDChecklist == nil {
		task.DoDChecklist = []DoDItem{}
	}
	dodBytes, err := json.Marshal(task.DoDChecklist)
	if err != nil {
		return fmt.Errorf("marshal dod_checklist: %w", err)
	}

	if task.Tags == nil {
		task.Tags = []string{}
	}
	tagsBytes, err := json.Marshal(task.Tags)
	if err != nil {
		return fmt.Errorf("marshal tags: %w", err)
	}

	now := time.Now().UTC()
	task.UpdatedAt = now

	query := `
		UPDATE project_tasks
		SET room_id = $2, title = $3, description = $4, status = $5, priority = $6,
		    dod_checklist = $7, assignee_id = $8, parent_task_id = $9, batch_id = $10,
		    tags = $11, agent_output = $12, execution_status = $13,
		    scheduled_at = $14, published_at = $15, publication_url = $16,
		    updated_at = $17
		WHERE id = $1
	`
	res, err := r.db.ExecContext(ctx, query,
		task.ID,
		task.RoomID,
		task.Title,
		task.Description,
		task.Status,
		task.Priority,
		dodBytes,
		task.AssigneeID,
		task.ParentTaskID,
		task.BatchID,
		tagsBytes,
		task.AgentOutput,
		task.ExecutionStatus,
		task.ScheduledAt,
		task.PublishedAt,
		task.PublicationURL,
		task.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("update project task: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update project task rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// UpdateTaskStatus updates just the task's status.
func (r *SQLProjectStudioRepository) UpdateTaskStatus(ctx context.Context, id string, status string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}
	normStatus, err := NormalizeTaskStatus(status)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	query := `
		UPDATE project_tasks
		SET status = $2, updated_at = $3
		WHERE id = $1
	`
	res, err := r.db.ExecContext(ctx, query, id, normStatus, now)
	if err != nil {
		return fmt.Errorf("update project task status: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update project task status rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// UpdateTaskExecution updates execution status and agent output for a task.
func (r *SQLProjectStudioRepository) UpdateTaskExecution(ctx context.Context, id string, executionStatus string, agentOutput string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}
	normExecution, err := NormalizeTaskExecutionStatus(executionStatus)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	query := `
		UPDATE project_tasks
		SET execution_status = $2, agent_output = $3, updated_at = $4
		WHERE id = $1
	`
	res, err := r.db.ExecContext(ctx, query, id, normExecution, agentOutput, now)
	if err != nil {
		return fmt.Errorf("update project task execution: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update project task execution rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// DeleteTask deletes a task by ID.
func (r *SQLProjectStudioRepository) DeleteTask(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}

	query := `DELETE FROM project_tasks WHERE id = $1`
	res, err := r.db.ExecContext(ctx, query, id)
	if err != nil {
		return fmt.Errorf("delete project task: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete project task rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return ErrTaskNotFound
	}
	return nil
}

// UpdateRoomDisplayTitle changes only a display label, with a compare-and-swap
// guard. It never changes message activity time, topic binding or project.
func (r *SQLProjectStudioRepository) UpdateRoomDisplayTitle(ctx context.Context, id, topic, previous, title string) (bool, error) {
	if !IsValidUUID(id) || strings.TrimSpace(title) == "" {
		return false, ErrEmptyRoomTitle
	}
	result, err := r.db.ExecContext(ctx, "UPDATE project_rooms SET title=$4 WHERE id=$1 AND topic=$2 AND title=$3", id, topic, previous, title)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}
