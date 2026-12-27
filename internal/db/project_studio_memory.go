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

// MemoryProjectStudioRepository provides a thread-safe in-memory implementation of ProjectStudioRepository.
type MemoryProjectStudioRepository struct {
	mu          sync.RWMutex
	rooms       map[string]*ProjectRoom
	messages    map[string]*ProjectMessage
	tasks       map[string]*ProjectTask
	requests    map[string]InboxRequest
	stepJournal map[string][]InboxStep
	receipts    map[string]MessageReceipt
	brains      map[string]InboxRoomBrain
}

// NewMemoryProjectStudioRepository creates a new thread-safe in-memory ProjectStudioRepository.
func NewMemoryProjectStudioRepository() *MemoryProjectStudioRepository {
	return &MemoryProjectStudioRepository{
		rooms:    make(map[string]*ProjectRoom),
		messages: make(map[string]*ProjectMessage),
		tasks:    make(map[string]*ProjectTask),
		requests: make(map[string]InboxRequest),
		brains:   make(map[string]InboxRoomBrain),
	}
}

func cloneRoom(r *ProjectRoom) *ProjectRoom {
	if r == nil {
		return nil
	}
	cp := *r
	if r.ResolvedAt != nil {
		at := *r.ResolvedAt
		cp.ResolvedAt = &at
	}
	return &cp
}

func cloneMessage(m *ProjectMessage) *ProjectMessage {
	if m == nil {
		return nil
	}
	cp := *m
	if m.ReplyToID != nil {
		replyTo := *m.ReplyToID
		cp.ReplyToID = &replyTo
	}
	return &cp
}

func cloneTask(t *ProjectTask) *ProjectTask {
	if t == nil {
		return nil
	}
	cp := *t
	if t.RoomID != nil {
		roomID := *t.RoomID
		cp.RoomID = &roomID
	}
	if t.AssigneeID != nil {
		assigneeID := *t.AssigneeID
		cp.AssigneeID = &assigneeID
	}
	if t.ParentTaskID != nil {
		parentID := *t.ParentTaskID
		cp.ParentTaskID = &parentID
	}
	if t.BatchID != nil {
		batchID := *t.BatchID
		cp.BatchID = &batchID
	}
	if t.DoDChecklist != nil {
		cp.DoDChecklist = make([]DoDItem, len(t.DoDChecklist))
		copy(cp.DoDChecklist, t.DoDChecklist)
	} else {
		cp.DoDChecklist = []DoDItem{}
	}
	if t.Tags != nil {
		cp.Tags = make([]string, len(t.Tags))
		copy(cp.Tags, t.Tags)
	} else {
		cp.Tags = []string{}
	}
	if t.ScheduledAt != nil {
		st := *t.ScheduledAt
		cp.ScheduledAt = &st
	}
	if t.PublishedAt != nil {
		pt := *t.PublishedAt
		cp.PublishedAt = &pt
	}
	return &cp
}

// CreateRoom creates a new room in memory.
func (m *MemoryProjectStudioRepository) CreateRoom(ctx context.Context, room *ProjectRoom) error {
	if room == nil {
		return errors.New("project room cannot be nil")
	}
	if strings.TrimSpace(room.ProjectID) == "" {
		return ErrEmptyProjectID
	}
	if strings.TrimSpace(room.Title) == "" {
		return ErrEmptyRoomTitle
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(room.ID) == "" {
		room.ID = GenerateUUID()
	} else if !IsValidUUID(room.ID) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, room.ID)
	}

	if _, exists := m.rooms[room.ID]; exists {
		return ErrDuplicateRoom
	}

	now := time.Now().UTC()
	if room.CreatedAt.IsZero() {
		room.CreatedAt = now
	}
	room.UpdatedAt = now

	m.rooms[room.ID] = cloneRoom(room)
	return nil
}

// GetRoomByID retrieves a room by ID from memory.
func (m *MemoryProjectStudioRepository) GetRoomByID(ctx context.Context, id string) (*ProjectRoom, error) {
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, id)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	room, exists := m.rooms[id]
	if !exists {
		return nil, ErrRoomNotFound
	}
	return cloneRoom(room), nil
}

// ListRoomsByProjectID lists rooms for a project from memory.
func (m *MemoryProjectStudioRepository) ListRoomsByProjectID(ctx context.Context, projectID string) ([]ProjectRoom, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, ErrEmptyProjectID
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProjectRoom
	for _, room := range m.rooms {
		if room.ProjectID == projectID {
			list = append(list, *cloneRoom(room))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list, nil
}

// ListAllRooms lists all rooms across all projects from memory, ordered by updated_at desc.
func (m *MemoryProjectStudioRepository) ListAllRooms(ctx context.Context) ([]ProjectRoom, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProjectRoom
	for _, room := range m.rooms {
		list = append(list, *cloneRoom(room))
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	return list, nil
}

// UpdateRoom updates a room in memory.
func (m *MemoryProjectStudioRepository) UpdateRoom(ctx context.Context, room *ProjectRoom) error {
	if room == nil {
		return errors.New("project room cannot be nil")
	}
	if !IsValidUUID(room.ID) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, room.ID)
	}
	if strings.TrimSpace(room.Title) == "" {
		return ErrEmptyRoomTitle
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.rooms[room.ID]
	if !exists {
		return ErrRoomNotFound
	}

	existing.Title = room.Title
	existing.Topic = room.Topic
	if strings.TrimSpace(room.ProjectID) != "" {
		existing.ProjectID = room.ProjectID
	}
	existing.UpdatedAt = time.Now().UTC()
	room.UpdatedAt = existing.UpdatedAt
	return nil
}

// DeleteRoom removes a room and cascades to messages, setting room_id to null on tasks.
func (m *MemoryProjectStudioRepository) DeleteRoom(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: room id %s", ErrInvalidUUID, id)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.rooms[id]; !exists {
		return ErrRoomNotFound
	}
	delete(m.rooms, id)

	// Cascade delete messages in this room
	for msgID, msg := range m.messages {
		if msg.RoomID == id {
			delete(m.messages, msgID)
		}
	}

	// Set room_id to nil on tasks
	for _, task := range m.tasks {
		if task.RoomID != nil && *task.RoomID == id {
			task.RoomID = nil
			task.UpdatedAt = time.Now().UTC()
		}
	}

	return nil
}

// CreateMessage inserts a message into memory.
func (m *MemoryProjectStudioRepository) CreateMessage(ctx context.Context, msg *ProjectMessage) error {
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

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(msg.ID) == "" {
		msg.ID = GenerateUUID()
	} else if !IsValidUUID(msg.ID) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, msg.ID)
	}

	if _, exists := m.messages[msg.ID]; exists {
		return ErrDuplicateMessage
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

	m.messages[msg.ID] = cloneMessage(msg)
	return nil
}

// GetMessageByID retrieves a message by ID from memory.
func (m *MemoryProjectStudioRepository) GetMessageByID(ctx context.Context, id string) (*ProjectMessage, error) {
	id = strings.TrimPrefix(strings.TrimSpace(id), "msg_")
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: message id %s", ErrInvalidUUID, id)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	msg, exists := m.messages[id]
	if !exists {
		return nil, ErrMessageNotFound
	}
	return cloneMessage(msg), nil
}

// ListMessagesByRoomID lists messages for a room from memory.
func (m *MemoryProjectStudioRepository) ListMessagesByRoomID(ctx context.Context, roomID string) ([]ProjectMessage, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProjectMessage
	for _, msg := range m.messages {
		if msg.RoomID == roomID {
			list = append(list, *cloneMessage(msg))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list, nil
}

// ListRecentMessagesByRoomID returns at most limit newest messages in chronological order.
func (m *MemoryProjectStudioRepository) ListRecentMessagesByRoomID(ctx context.Context, roomID string, limit int) ([]ProjectMessage, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	if limit <= 0 {
		return []ProjectMessage{}, nil
	}
	if limit > 500 {
		limit = 500
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]ProjectMessage, 0, limit)
	for _, msg := range m.messages {
		if msg.RoomID == roomID {
			list = append(list, *cloneMessage(msg))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	if len(list) > limit {
		list = append([]ProjectMessage(nil), list[len(list)-limit:]...)
	}
	return list, nil
}

// ListAllMessages lists all messages grouped by room_id from memory.
func (m *MemoryProjectStudioRepository) ListAllMessages(ctx context.Context) (map[string][]ProjectMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make(map[string][]ProjectMessage)
	for _, msg := range m.messages {
		result[msg.RoomID] = append(result[msg.RoomID], *cloneMessage(msg))
	}
	for roomID := range result {
		sort.Slice(result[roomID], func(i, j int) bool {
			return result[roomID][i].CreatedAt.Before(result[roomID][j].CreatedAt)
		})
	}
	return result, nil
}

// ListRecentMessages lists at most limitPerRoom messages grouped by room_id from memory.
func (m *MemoryProjectStudioRepository) ListRecentMessages(ctx context.Context, limitPerRoom int) (map[string][]ProjectMessage, error) {
	if limitPerRoom <= 0 {
		return m.ListAllMessages(ctx)
	}
	all, err := m.ListAllMessages(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string][]ProjectMessage, len(all))
	for roomID, msgs := range all {
		if len(msgs) > limitPerRoom {
			result[roomID] = msgs[len(msgs)-limitPerRoom:]
		} else {
			result[roomID] = msgs
		}
	}
	return result, nil
}

// SearchMessagesByContent returns newest-first visible messages containing
// the query, capped at limitPerRoom matches per room (see the SQL
// implementation). Hidden messages are excluded before the bound is applied.
func (m *MemoryProjectStudioRepository) SearchMessagesByContent(ctx context.Context, query string, limitPerRoom int) ([]ProjectMessage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []ProjectMessage{}, nil
	}
	if limitPerRoom <= 0 {
		limitPerRoom = 1
	}
	needle := strings.ToLower(query)
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := []ProjectMessage{}
	for _, msg := range m.messages {
		if IsHiddenFromInboxSearch(*msg) {
			continue
		}
		if strings.Contains(strings.ToLower(msg.Content), needle) {
			list = append(list, *cloneMessage(msg))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID > list[j].ID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	perRoom := make(map[string]int, len(list))
	bounded := make([]ProjectMessage, 0, len(list))
	for _, msg := range list {
		if perRoom[msg.RoomID] >= limitPerRoom {
			continue
		}
		perRoom[msg.RoomID]++
		bounded = append(bounded, msg)
	}
	return bounded, nil
}

// UpdateMessage updates a message's content in memory.
func (m *MemoryProjectStudioRepository) UpdateMessage(ctx context.Context, msg *ProjectMessage) error {
	if msg == nil {
		return errors.New("project message cannot be nil")
	}
	if !IsValidUUID(msg.ID) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, msg.ID)
	}
	if strings.TrimSpace(msg.Content) == "" {
		return ErrEmptyMessageContent
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.messages[msg.ID]
	if !exists {
		return ErrMessageNotFound
	}

	existing.Content = msg.Content
	existing.UpdatedAt = time.Now().UTC()
	msg.UpdatedAt = existing.UpdatedAt
	return nil
}

// DeleteMessage deletes a message from memory and unlinks replies.
func (m *MemoryProjectStudioRepository) DeleteMessage(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: message id %s", ErrInvalidUUID, id)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.messages[id]; !exists {
		return ErrMessageNotFound
	}
	delete(m.messages, id)

	// Set reply_to_id = nil for replies
	for _, msg := range m.messages {
		if msg.ReplyToID != nil && *msg.ReplyToID == id {
			msg.ReplyToID = nil
			msg.UpdatedAt = time.Now().UTC()
		}
	}
	return nil
}

// CreateTask inserts a task into memory.
func (m *MemoryProjectStudioRepository) CreateTask(ctx context.Context, task *ProjectTask) error {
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

	normExecution, err := NormalizeTaskExecutionStatus(task.ExecutionStatus)
	if err != nil {
		return err
	}
	task.ExecutionStatus = normExecution

	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(task.ID) == "" {
		task.ID = GenerateUUID()
	} else if !IsValidUUID(task.ID) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, task.ID)
	}

	if _, exists := m.tasks[task.ID]; exists {
		return ErrDuplicateTask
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

	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now

	m.tasks[task.ID] = cloneTask(task)
	return nil
}

// GetTaskByID retrieves a task by ID from memory.
func (m *MemoryProjectStudioRepository) GetTaskByID(ctx context.Context, id string) (*ProjectTask, error) {
	if !IsValidUUID(id) {
		return nil, fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	task, exists := m.tasks[id]
	if !exists {
		return nil, ErrTaskNotFound
	}
	return cloneTask(task), nil
}

// ListTasksByProjectID lists tasks for a project from memory.
func (m *MemoryProjectStudioRepository) ListTasksByProjectID(ctx context.Context, projectID string) ([]ProjectTask, error) {
	return m.ListTasks(ctx, ProjectTaskFilter{ProjectID: projectID})
}

// ListTasksByRoomID lists tasks for a room from memory.
func (m *MemoryProjectStudioRepository) ListTasksByRoomID(ctx context.Context, roomID string) ([]ProjectTask, error) {
	if !IsValidUUID(roomID) {
		return nil, fmt.Errorf("%w: room id %s", ErrInvalidUUID, roomID)
	}
	return m.ListTasks(ctx, ProjectTaskFilter{RoomID: &roomID})
}

// ListTasksByParentID lists tasks for a parent task (fan-out hierarchy) from memory.
func (m *MemoryProjectStudioRepository) ListTasksByParentID(ctx context.Context, parentTaskID string) ([]ProjectTask, error) {
	if !IsValidUUID(parentTaskID) {
		return nil, fmt.Errorf("%w: parent_task_id %s", ErrInvalidUUID, parentTaskID)
	}
	return m.ListTasks(ctx, ProjectTaskFilter{ParentTaskID: &parentTaskID})
}

// ListTasksByBatchID lists tasks for a batch from memory.
func (m *MemoryProjectStudioRepository) ListTasksByBatchID(ctx context.Context, batchID string) ([]ProjectTask, error) {
	if strings.TrimSpace(batchID) == "" {
		return nil, errors.New("batch_id cannot be empty")
	}
	return m.ListTasks(ctx, ProjectTaskFilter{BatchID: &batchID})
}

// ListTasksByTag lists tasks containing a specific tag from memory.
func (m *MemoryProjectStudioRepository) ListTasksByTag(ctx context.Context, tag string) ([]ProjectTask, error) {
	if strings.TrimSpace(tag) == "" {
		return nil, errors.New("tag cannot be empty")
	}
	return m.ListTasks(ctx, ProjectTaskFilter{Tag: tag})
}

// ListTasks lists tasks based on filters from memory.
func (m *MemoryProjectStudioRepository) ListTasks(ctx context.Context, filter ProjectTaskFilter) ([]ProjectTask, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProjectTask
	for _, task := range m.tasks {
		if strings.TrimSpace(filter.ProjectID) != "" && task.ProjectID != filter.ProjectID {
			continue
		}
		if filter.RoomID != nil {
			if task.RoomID == nil || *task.RoomID != *filter.RoomID {
				continue
			}
		}
		if strings.TrimSpace(filter.Status) != "" && strings.ToLower(task.Status) != strings.ToLower(strings.TrimSpace(filter.Status)) {
			continue
		}
		if strings.TrimSpace(filter.Priority) != "" && strings.ToLower(task.Priority) != strings.ToLower(strings.TrimSpace(filter.Priority)) {
			continue
		}
		if filter.ParentTaskID != nil {
			if task.ParentTaskID == nil || *task.ParentTaskID != *filter.ParentTaskID {
				continue
			}
		}
		if filter.BatchID != nil {
			if task.BatchID == nil || *task.BatchID != *filter.BatchID {
				continue
			}
		}
		if strings.TrimSpace(filter.Tag) != "" {
			found := false
			targetTag := strings.ToLower(strings.TrimSpace(filter.Tag))
			for _, t := range task.Tags {
				if strings.ToLower(strings.TrimSpace(t)) == targetTag {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if filter.AssigneeID != nil {
			if task.AssigneeID == nil || *task.AssigneeID != *filter.AssigneeID {
				continue
			}
		}
		if strings.TrimSpace(filter.ExecutionStatus) != "" && !strings.EqualFold(task.ExecutionStatus, strings.TrimSpace(filter.ExecutionStatus)) {
			continue
		}

		list = append(list, *cloneTask(task))
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	return list, nil
}

// UpdateTask updates a task in memory.
func (m *MemoryProjectStudioRepository) UpdateTask(ctx context.Context, task *ProjectTask) error {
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

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.tasks[task.ID]
	if !exists {
		return ErrTaskNotFound
	}

	existing.RoomID = task.RoomID
	existing.Title = task.Title
	existing.Description = task.Description
	existing.Status = task.Status
	existing.Priority = task.Priority
	existing.AssigneeID = task.AssigneeID
	existing.ParentTaskID = task.ParentTaskID
	existing.BatchID = task.BatchID
	existing.AgentOutput = task.AgentOutput
	existing.ExecutionStatus = task.ExecutionStatus
	existing.PublicationURL = task.PublicationURL
	if task.ScheduledAt != nil {
		st := *task.ScheduledAt
		existing.ScheduledAt = &st
	} else {
		existing.ScheduledAt = nil
	}
	if task.PublishedAt != nil {
		pt := *task.PublishedAt
		existing.PublishedAt = &pt
	} else {
		existing.PublishedAt = nil
	}

	if task.DoDChecklist != nil {
		existing.DoDChecklist = make([]DoDItem, len(task.DoDChecklist))
		copy(existing.DoDChecklist, task.DoDChecklist)
	} else {
		existing.DoDChecklist = []DoDItem{}
	}

	if task.Tags != nil {
		existing.Tags = make([]string, len(task.Tags))
		copy(existing.Tags, task.Tags)
	} else {
		existing.Tags = []string{}
	}

	existing.UpdatedAt = time.Now().UTC()
	task.UpdatedAt = existing.UpdatedAt
	return nil
}

// UpdateTaskStatus updates a task status in memory.
func (m *MemoryProjectStudioRepository) UpdateTaskStatus(ctx context.Context, id string, status string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}
	normStatus, err := NormalizeTaskStatus(status)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.tasks[id]
	if !exists {
		return ErrTaskNotFound
	}

	existing.Status = normStatus
	existing.UpdatedAt = time.Now().UTC()
	return nil
}

// UpdateTaskExecution updates execution status and agent output for a task in memory.
func (m *MemoryProjectStudioRepository) UpdateTaskExecution(ctx context.Context, id string, executionStatus string, agentOutput string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}
	normExecution, err := NormalizeTaskExecutionStatus(executionStatus)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.tasks[id]
	if !exists {
		return ErrTaskNotFound
	}

	existing.ExecutionStatus = normExecution
	existing.AgentOutput = agentOutput
	existing.UpdatedAt = time.Now().UTC()
	return nil
}

// DeleteTask removes a task from memory and sets parent_task_id to null for child tasks.
func (m *MemoryProjectStudioRepository) DeleteTask(ctx context.Context, id string) error {
	if !IsValidUUID(id) {
		return fmt.Errorf("%w: task id %s", ErrInvalidUUID, id)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.tasks[id]; !exists {
		return ErrTaskNotFound
	}
	delete(m.tasks, id)

	// Set parent_task_id = nil for children
	for _, child := range m.tasks {
		if child.ParentTaskID != nil && *child.ParentTaskID == id {
			child.ParentTaskID = nil
			child.UpdatedAt = time.Now().UTC()
		}
	}
	return nil
}

func (m *MemoryProjectStudioRepository) UpdateRoomDisplayTitle(ctx context.Context, id, topic, previous, title string) (bool, error) {
	if !IsValidUUID(id) || strings.TrimSpace(title) == "" {
		return false, ErrEmptyRoomTitle
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	room := m.rooms[id]
	if room == nil || room.Topic != topic || room.Title != previous {
		return false, nil
	}
	room.Title = title
	return true, nil
}
