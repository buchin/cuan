package task

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	sdk "github.com/buchin/cuan/pkg/extensions"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/project"
)

type ProjectFinder interface {
	Get(ctx context.Context, id string) (*project.ProjectResponse, error)
}

type ProjectGuidanceSnapshotter interface {
	SnapshotTaskGuidance(instructions string, p *project.ProjectResponse) (string, error)
}

type TaskCreationListener func(ctx context.Context, t *Task)
type TaskCompletionListener func(ctx context.Context, t *Task)

type Service struct {
	extensions                 *sdk.Registry
	taskMu                     sync.Mutex
	attemptMu                  sync.Mutex
	store                      Store
	projectFinder              ProjectFinder
	projectGuidanceSnapshotter ProjectGuidanceSnapshotter
	isLocalAttemptActive       func(taskID string) bool
	listenerMu                 sync.RWMutex
	taskCreationListeners      []TaskCreationListener
	completionMu               sync.RWMutex
	taskCompletionListeners    []TaskCompletionListener
}

func NewService(store Store, projectFinder ProjectFinder) *Service {
	svc := &Service{
		store:         store,
		projectFinder: projectFinder,
	}
	if snapshotter, ok := projectFinder.(ProjectGuidanceSnapshotter); ok {
		svc.projectGuidanceSnapshotter = snapshotter
	}
	return svc
}

func (s *Service) SetProjectGuidanceSnapshotter(snapshotter ProjectGuidanceSnapshotter) {
	s.projectGuidanceSnapshotter = snapshotter
}

func (s *Service) SetLocalAttemptActiveChecker(fn func(taskID string) bool) {
	s.isLocalAttemptActive = fn
}

func (s *Service) OnTaskCreated(fn TaskCreationListener) {
	if fn == nil {
		return
	}
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	s.taskCreationListeners = append(s.taskCreationListeners, fn)
}

func (s *Service) notifyTaskCreated(ctx context.Context, t *Task) {
	if t == nil {
		return
	}
	s.listenerMu.RLock()
	listeners := append([]TaskCreationListener{}, s.taskCreationListeners...)
	s.listenerMu.RUnlock()
	for _, fn := range listeners {
		fn(ctx, t)
	}
}

func (s *Service) OnTaskCompleted(fn TaskCompletionListener) {
	if fn == nil {
		return
	}
	s.completionMu.Lock()
	defer s.completionMu.Unlock()
	s.taskCompletionListeners = append(s.taskCompletionListeners, fn)
}

func (s *Service) notifyTaskCompleted(ctx context.Context, t *Task) {
	if t == nil {
		return
	}
	s.completionMu.RLock()
	listeners := append([]TaskCompletionListener{}, s.taskCompletionListeners...)
	s.completionMu.RUnlock()
	for _, fn := range listeners {
		fn(ctx, t)
	}
}

func (s *Service) Store() Store {
	return s.store
}

func (s *Service) SeedSprint1Tasks(ctx context.Context) error {
	existing, err := s.store.ListTasks(ctx, TaskFilter{})
	if err != nil || len(existing) > 0 {
		return nil
	}

	seeds := []struct {
		id           string
		title        string
		instructions string
		status       string
		priority     string
	}{
		{"T1", "Establish the monorepo foundation and agent adapter feasibility", "Prototype the agy adapter and Go + React Vite TypeScript monorepo under Apache-2.0", TaskStatusDone, PriorityHigh},
		{"T2", "Provide persistent installation and owner access", "Single-owner mode, bcrypt, takeover protection (403), and persistent PostgreSQL", TaskStatusDone, PriorityHigh},
		{"T3", "Connect an existing GitHub repository", "GitHub access with AES-256-GCM-protected PATs, 404/401 validation, and non-destructive deletion", TaskStatusDone, PriorityHigh},
		{"T4", "Build the task board and work history", "Task CRUD, separate task/attempt states, activity history, Kanban UI, and details", TaskStatusDoing, PriorityNormal},
		{"T5", "Execute tasks through a runner and one agent", "Authenticated runner, lease/heartbeat, cancellation/timeout, and CPU/RAM monitoring", TaskStatusBacklog, PriorityHigh},
		{"T6", "Produce Git changes and a pull request for review", "Per-task workspace, targeted validation, commit/push, and a PR in the Cuan repository", TaskStatusBacklog, PriorityHigh},
		{"T7", "Verify staging, updates, backup, and recovery", "Versioned deployment, isolated staging, backup/restore, health checks, and rollback drill", TaskStatusBacklog, PriorityNormal},
		{"T8", "Demonstrate dogfooding and prepare the OSS release", "Develop Cuan using Cuan, demo dogfooding, OSS readiness checklist", TaskStatusBacklog, PriorityNormal},
	}

	for _, seed := range seeds {
		t := &Task{
			ID:            seed.id,
			Title:         seed.title,
			Instructions:  seed.instructions,
			Status:        seed.status,
			Priority:      seed.priority,
			AssignedAgent: "agy",
			CreatedAt:     time.Now().UTC(),
			UpdatedAt:     time.Now().UTC(),
		}
		if err := s.store.CreateTask(ctx, t); err != nil {
			log.Printf("[task-service] seed task=%s create failed: %v", t.ID, err)
		}
		act := &TaskActivity{
			ID:           generateID("act"),
			TaskID:       t.ID,
			ActivityType: ActivityTypeCreated,
			Author:       "system",
			NewStatus:    t.Status,
			Message:      fmt.Sprintf("Sprint 1 task '%s' initialized with status '%s'.", t.ID, t.Status),
			CreatedAt:    t.CreatedAt,
		}
		if err := s.store.CreateActivity(ctx, act); err != nil {
			log.Printf("[task-service] seed task=%s create activity failed: %v", t.ID, err)
		}
	}

	return nil
}

func generateID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

func (s *Service) CreateTask(ctx context.Context, author string, req CreateTaskRequest) (*Task, error) {
	s.taskMu.Lock()
	var createdEvent *Task
	defer func() {
		s.taskMu.Unlock()
		if createdEvent != nil {
			s.extensionEvent(ctx, "task.created", createdEvent)
			s.notifyTaskCreated(ctx, createdEvent)
		}
	}()
	id := generateID("task")
	if req.RequestID != "" {
		if !validRequestUUID(req.RequestID) {
			return nil, fmt.Errorf("%w: request_id must be a UUID", ErrInvalidTaskInput)
		}
		sum := sha256.Sum256([]byte(strings.ToLower(req.RequestID)))
		id = "task_" + hex.EncodeToString(sum[:16])
		if prior, err := s.store.GetTask(ctx, id); err == nil {
			if prior.CreationHash != taskCreationHash(req) {
				// Default is the new home for formerly unassigned work. Preserve
				// replay of a request accepted before that routing change.
				legacy := req
				legacy.ProjectID = ""
				legacy.ProjectIDs = nil
				if prior.ProjectID != "" || req.ProjectID != "default" || len(req.ProjectIDs) != 1 || req.ProjectIDs[0] != "default" || prior.CreationHash != taskCreationHash(legacy) {
					return nil, ErrRequestConflict
				}
			}
			return prior, nil
		} else if !errors.Is(err, ErrTaskNotFound) {
			return nil, err
		}
	}
	created, err := s.createTaskWithID(ctx, author, req, id)
	if err == nil {
		snapshot := *created
		createdEvent = &snapshot
	}
	return created, err
}

// CreateTaskFromMessage uses the source UUID as the idempotency key. A lost
// response or concurrent click cannot create a second task for the same message.
func (s *Service) CreateTaskFromMessage(ctx context.Context, author, source string, req CreateTaskRequest) (*Task, error) {
	id := "msg_" + source
	if strings.TrimSpace(req.SourceMessageID) == "" {
		req.SourceMessageID = source
	}
	if existing, err := s.store.GetTask(ctx, id); err == nil {
		return existing, nil
	}
	result, err := s.createTaskWithID(ctx, author, req, id)
	if err != nil {
		if existing, e := s.store.GetTask(ctx, id); e == nil {
			return existing, nil
		}
	}
	if err == nil {
		s.extensionEvent(ctx, "task.created", result)
		s.notifyTaskCreated(ctx, result)
	}
	return result, err
}
func maskTaskInstructions(raw string) string {
	if start, _ := project.FindSnapshotMarker(raw); start >= 0 {
		return agent.MaskSecrets(raw[:start], nil) + raw[start:]
	}
	return agent.MaskSecrets(raw, nil)
}

func (s *Service) createTaskWithID(ctx context.Context, author string, req CreateTaskRequest, id string) (*Task, error) {
	title := strings.TrimSpace(req.Title)
	inferredTitle, inferredPriority := inferPrompt(req.Instructions)
	if title == "" {
		title = inferredTitle
	}
	if title == "" || len([]rune(title)) > 200 {
		return nil, fmt.Errorf("%w: task title must contain 1–200 characters", ErrInvalidTaskInput)
	}

	priority := strings.ToLower(strings.TrimSpace(req.Priority))
	if priority == "" {
		priority = inferredPriority
	}
	switch priority {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
	default:
		return nil, fmt.Errorf("%w: invalid priority ('%s')", ErrInvalidTaskInput, priority)
	}

	assignedAgent := strings.TrimSpace(req.AssignedAgent)
	if assignedAgent == "" {
		assignedAgent = ""
	}

	projectIDs := req.ProjectIDs
	projectID := strings.TrimSpace(req.ProjectID)
	if projectID == "" && len(projectIDs) > 0 {
		projectID = projectIDs[0]
	}
	if len(projectIDs) == 0 && projectID != "" {
		projectIDs = []string{projectID}
	}

	if len([]rune(req.Instructions)) > 200000 {
		return nil, fmt.Errorf("%w: instructions may contain up to 200000 characters", ErrInvalidTaskInput)
	}
	if err := validateChecklist(req.DoDChecklist); err != nil {
		return nil, err
	}
	initialStatus := TaskStatusBacklog
	if req.Status != "" {
		if req.Status != "backlog" && req.Status != "todo" && req.Status != TaskStatusQueued && req.Status != TaskStatusPending {
			return nil, fmt.Errorf("%w: new tasks must start in Backlog, Todo, or Queued", ErrInvalidTaskInput)
		}
		initialStatus = req.Status
	}
	instructions := strings.TrimSpace(req.Instructions)
	// Redact credential material from user input while preserving any pre-attached project guidance snapshot.
	instructions = maskTaskInstructions(instructions)
	if s.projectFinder != nil && projectID != "" {
		p, err := s.projectFinder.Get(ctx, projectID)
		if err != nil || p == nil {
			return nil, fmt.Errorf("%w: project is unavailable", ErrInvalidTaskInput)
		}
		snapshotter := s.projectGuidanceSnapshotter
		if snapshotter == nil {
			snapshotter, _ = s.projectFinder.(ProjectGuidanceSnapshotter)
		}
		if snapshotter != nil {
			instructions, err = snapshotter.SnapshotTaskGuidance(instructions, p)
			if err != nil {
				return nil, fmt.Errorf("%w: project context could not be protected", ErrInvalidTaskInput)
			}
		} else if !project.HasSnapshot(instructions) {
			instructions = project.SnapshotProjectGuidance(instructions, p)
		} else if project.HasPlaintextEnvironmentSnapshot(instructions) {
			return nil, fmt.Errorf("%w: project context contains unprotected environment values", ErrInvalidTaskInput)
		}
		if len([]rune(instructions)) > 200000 {
			return nil, fmt.Errorf("%w: instructions and project guidance exceed 200000 characters", ErrInvalidTaskInput)
		}
	}
	executionCategory := NormalizeExecutionCategory(req.ExecutionCategory)
	if executionCategory == "" {
		executionCategory = NormalizeExecutionCategory(req.TaskType)
	}
	if executionCategory == "" {
		executionCategory = NormalizeExecutionCategory(req.Category)
	}
	if executionCategory == "" {
		executionCategory = InferExecutionCategoryWithStages(title, instructions, req.RequiredStages)
	}
	for _, stage := range req.RequiredStages {
		if strings.EqualFold(stage, "implement") {
			if executionCategory == ExecutionCategoryReadOnly {
				executionCategory = ExecutionCategoryCode
			}
			break
		}
	}
	executionCategory = scopeConstrainedCategory(title, instructions, executionCategory)
	t := &Task{
		CreationHash:      taskCreationHash(req),
		DoDChecklist:      dedupeDoDChecklist(req.DoDChecklist),
		ID:                id,
		SourceRoomID:      req.SourceRoomID,
		SourceMessageID:   req.SourceMessageID,
		ProjectID:         projectID,
		ProjectIDs:        projectIDs,
		Title:             title,
		Instructions:      instructions,
		Status:            initialStatus,
		Priority:          priority,
		ExecutionCategory: executionCategory,
		RequiredStages:    NormalizeStages(req.RequiredStages),
		AssignedAgent:     assignedAgent,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}

	if err := s.store.CreateTask(ctx, t); err != nil {
		return nil, fmt.Errorf("create task: %w", err)
	}

	// Record task_created activity
	act := &TaskActivity{
		ID:           generateID("act"),
		TaskID:       t.ID,
		ActivityType: ActivityTypeCreated,
		Author:       author,
		NewStatus:    t.Status,
		Message:      fmt.Sprintf("Task created with priority '%s', agent '%s', category '%s'.", t.Priority, t.AssignedAgent, t.ExecutionCategory),
		CreatedAt:    t.CreatedAt,
	}
	if err := s.store.CreateActivity(ctx, act); err != nil {
		log.Printf("[task-service] task=%s create activity failed: %v", t.ID, err)
	}

	return t, nil
}

func (s *Service) GetTaskDetail(ctx context.Context, id string) (*TaskDetailResponse, error) {
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}

	latestAttempt, _ := s.store.GetLatestAttempt(ctx, id)
	attempts, _ := s.store.ListAttempts(ctx, id)
	if attempts == nil {
		attempts = []*TaskAttempt{}
	}
	if reader, ok := s.store.(attemptLaunchBatchReader); ok && len(attempts) > 0 {
		attemptIDs := make([]string, 0, len(attempts))
		for _, att := range attempts {
			if att != nil && att.ID != "" {
				attemptIDs = append(attemptIDs, att.ID)
			}
		}
		if launches, err := reader.LaunchesForAttempts(ctx, attemptIDs); err == nil {
			for _, att := range attempts {
				if att == nil {
					continue
				}
				if launch := launches[att.ID]; launch != nil {
					if kind := launchPresentationKind(launch.Revision); kind != "" {
						att.Kind = kind
					} else {
						att.Kind = "execution"
					}
					if latestAttempt != nil && latestAttempt.ID == att.ID {
						latestAttempt.Kind = att.Kind
					}
				}
			}
		}
	}
	activities, _ := s.store.ListActivities(ctx, id)
	if activities == nil {
		activities = []*TaskActivity{}
	}

	projectName := ""
	repoURL := ""
	if s.projectFinder != nil && t.ProjectID != "" {
		if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
			projectName = p.Name
			repoURL = p.RepoURL
		}
	}

	var projectNamesList []string
	for _, pid := range t.ProjectIDs {
		if s.projectFinder != nil {
			if p, err := s.projectFinder.Get(ctx, pid); err == nil && p != nil {
				projectNamesList = append(projectNamesList, p.Name)
			}
		}
	}

	latestProgress := ""
	// Detail and list share the same attempt-bound, bounded progress read model.
	if reader, ok := s.store.(interface {
		LatestProgresses(context.Context, []string) (map[string]string, error)
	}); ok {
		if progresses, err := reader.LatestProgresses(ctx, []string{id}); err == nil {
			latestProgress = progresses[id]
		}
	} else {
		var latestProgressTime time.Time
		for _, a := range activities {
			if latestAttempt != nil && a.AttemptID != nil && *a.AttemptID == latestAttempt.ID && a.ActivityType == "agent_report" && a.NewStatus == "progress" && !strings.HasPrefix(a.Message, StagedReportProgress) {
				if a.CreatedAt.After(latestProgressTime) {
					latestProgressTime = a.CreatedAt
					msg := a.Message
					if idx := strings.Index(msg, "\n"); idx != -1 {
						msg = msg[:idx]
					}
					cleaned := CleanTerminalStatusLine(msg)
					if cleaned != "" {
						latestProgress = cleaned
					}
				}
			}
		}
	}

	executionReview := s.executionReviewState(ctx, t, latestAttempt)
	if executionReview == "" && latestAttempt != nil && latestAttempt.Status == AttemptStatusRunning && t.Status != TaskStatusDone && t.Status != "cancelled" && t.Status != "canceled" && !latestAttempt.CancelRequested && latestAttempt.CanceledAt == nil {
		if reader, ok := s.store.(ActiveProjectVerificationReader); ok {
			if active, err := reader.ActiveProjectVerificationAttempts(ctx, []string{latestAttempt.ID}); err == nil && active[latestAttempt.ID] {
				executionReview = AttemptStatusRunning
			}
		}
	}
	resp := &TaskDetailResponse{
		CompletedAt:          completionTime(t, activities),
		ExecutionReviewState: executionReview,
		ReviewState:          executionReview,
		ResultKind:           resultKindForAttempt(classifyResult(activities), latestAttempt),
		Launch:               s.launchInfo(ctx, id),
		Task:                 *t,
		ProjectName:          projectName,
		ProjectNames:         projectNamesList,
		RepoURL:              repoURL,
		LatestAttempt:        latestAttempt,
		LatestProgress:       latestProgress,
		Attempts:             attempts,
		Activities:           activities,
	}
	resp.Deliverables = TaskDeliverables(resp)
	return resp, nil
}

func (s *Service) ListTasks(ctx context.Context, filter TaskFilter) ([]*TaskItemResponse, error) {
	tasks, err := s.store.ListTasks(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	completed := map[string]time.Time{}
	if reader, ok := s.store.(completionTimeReader); ok {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			if t.Status == TaskStatusDone {
				ids = append(ids, t.ID)
			}
		}
		if times, err := reader.CompletionTimes(ctx, ids); err == nil {
			completed = times
		}
	}

	classifications := map[string]ResultClassification{}
	if reader, ok := s.store.(interface {
		LatestResultClassifications(context.Context, []string) (map[string]ResultClassification, error)
	}); ok {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		classifications, err = reader.LatestResultClassifications(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("list task result classifications: %w", err)
		}
	}
	progresses := map[string]string{}
	if reader, ok := s.store.(interface {
		LatestProgresses(context.Context, []string) (map[string]string, error)
	}); ok {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		progresses, _ = reader.LatestProgresses(ctx, ids)
	}
	latestAttempts := map[string]*TaskAttempt{}
	batchAttempts := false
	if reader, ok := s.store.(interface {
		LatestAttempts(context.Context, []string) (map[string]*TaskAttempt, error)
	}); ok {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		latestAttempts, err = reader.LatestAttempts(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("list latest attempts: %w", err)
		}
		batchAttempts = true
	}

	// Cache project names to avoid duplicate lookups
	boundLaunches := map[string]*TaskLaunch{}
	if reader, ok := s.store.(attemptLaunchBatchReader); ok {
		ids := make([]string, 0, len(latestAttempts))
		for _, a := range latestAttempts {
			if a != nil && (a.Status == AttemptStatusRunning || a.Status == AttemptStatusQueued) {
				ids = append(ids, a.ID)
			}
		}
		boundLaunches, err = reader.LaunchesForAttempts(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("list execution review states: %w", err)
		}
	}
	activeProjectVerifications := map[string]bool{}
	if reader, ok := s.store.(ActiveProjectVerificationReader); ok {
		var runningIDs []string
		for _, a := range latestAttempts {
			if a != nil && a.Status == AttemptStatusRunning && !a.CancelRequested && a.CanceledAt == nil {
				runningIDs = append(runningIDs, a.ID)
			}
		}
		if len(runningIDs) > 0 {
			if active, activeErr := reader.ActiveProjectVerificationAttempts(ctx, runningIDs); activeErr == nil {
				activeProjectVerifications = active
			}
		}
	}
	projectNames := make(map[string]string)

	var items []*TaskItemResponse
	for _, t := range tasks {
		pName := ""
		if t.ProjectID != "" {
			if cached, ok := projectNames[t.ProjectID]; ok {
				pName = cached
			} else if s.projectFinder != nil {
				if p, err := s.projectFinder.Get(ctx, t.ProjectID); err == nil && p != nil {
					pName = p.Name
					projectNames[t.ProjectID] = pName
				}
			}
		}

		var pNames []string
		for _, pid := range t.ProjectIDs {
			if cached, ok := projectNames[pid]; ok {
				pNames = append(pNames, cached)
			} else if s.projectFinder != nil {
				if p, err := s.projectFinder.Get(ctx, pid); err == nil && p != nil {
					projectNames[pid] = p.Name
					pNames = append(pNames, p.Name)
				}
			}
		}

		latestAttempt := latestAttempts[t.ID]
		if !batchAttempts {
			latestAttempt, _ = s.store.GetLatestAttempt(ctx, t.ID)
		}
		executionReview := ""
		var launchInfo *LaunchInfo
		if latestAttempt != nil {
			boundLaunch := boundLaunches[latestAttempt.ID]
			executionReview = executionReviewState(t, latestAttempt, boundLaunch)
			if executionReview == "" && latestAttempt.Status == AttemptStatusRunning && t.Status != TaskStatusDone && t.Status != "cancelled" && t.Status != "canceled" && !latestAttempt.CancelRequested && latestAttempt.CanceledAt == nil && activeProjectVerifications[latestAttempt.ID] {
				executionReview = AttemptStatusRunning
			}
			if boundLaunch != nil {
				if kind := launchPresentationKind(boundLaunch.Revision); kind != "" {
					latestAttempt.Kind = kind
				} else if latestAttempt.Kind == "" {
					latestAttempt.Kind = "execution"
				}
				launchInfo = &LaunchInfo{State: boundLaunch.State, Kind: latestAttempt.Kind}
			}
		}
		items = append(items, &TaskItemResponse{
			CompletedAt:          validCompletionTime(t, completed[t.ID]),
			ExecutionReviewState: executionReview,
			ReviewState:          executionReview,
			ResultKind:           resultKindForAttempt(classifications[t.ID], latestAttempt),
			Task:                 *t,
			ProjectName:          pName,
			ProjectNames:         pNames,
			LatestAttempt:        latestAttempt,
			Launch:               launchInfo,
			LatestProgress:       progresses[t.ID],
		})
	}

	return items, nil
}

// RefreshState returns a small change token for task detail polling. Native
// stores answer with a single narrow query; custom stores retain a compatible
// fallback through their existing detail readers.
func (s *Service) RefreshState(ctx context.Context, id string) (*TaskRefreshState, error) {
	if reader, ok := s.store.(TaskRefreshStateReader); ok {
		return reader.TaskRefreshState(ctx, id)
	}
	item, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	state := &TaskRefreshState{TaskID: id, UpdatedAt: item.UpdatedAt, Status: item.Status}
	if attempt, err := s.store.GetLatestAttempt(ctx, id); err == nil && attempt != nil {
		state.LatestAttemptID = attempt.ID
		state.LatestAttemptStatus = attempt.Status
	} else if err != nil && !errors.Is(err, ErrAttemptNotFound) {
		return nil, fmt.Errorf("get task refresh attempt: %w", err)
	}
	activities, err := s.store.ListActivities(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get task refresh activities: %w", err)
	}
	state.ActivityCount = len(activities)
	return state, nil
}

func (s *Service) CountTasks(ctx context.Context, filter TaskFilter) (int, error) {
	filter.Limit = 0
	filter.Offset = 0
	if counter, ok := s.store.(TaskCounter); ok {
		count, err := counter.CountTasks(ctx, filter)
		if err != nil {
			return 0, fmt.Errorf("count tasks: %w", err)
		}
		return count, nil
	}
	tasks, err := s.store.ListTasks(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("count tasks: %w", err)
	}
	return len(tasks), nil
}

func (s *Service) UpdateTask(ctx context.Context, id string, author string, req UpdateTaskRequest) (*Task, error) {
	return s.updateTask(ctx, id, author, req, false)
}

func (s *Service) updateTask(ctx context.Context, id string, author string, req UpdateTaskRequest, archiveVerified bool) (*Task, error) {
	s.taskMu.Lock()
	var transitionEvent *Task
	var previousStatus string
	defer func() {
		s.taskMu.Unlock()
		if transitionEvent != nil {
			s.extensionTransition(ctx, previousStatus, transitionEvent)
		}
	}()
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}

	if req.ExpectedUpdatedAt != nil && !t.UpdatedAt.Equal(*req.ExpectedUpdatedAt) {
		return nil, ErrRequestConflict
	}

	statusChanged := false
	oldStatus := t.Status
	newStatus := oldStatus
	before := *t
	beforeDoD := append([]DoDItem(nil), t.DoDChecklist...)
	beforeProjectIDs := append([]string(nil), t.ProjectIDs...)
	var beforeRequiredStages []string
	if t.RequiredStages != nil {
		beforeRequiredStages = append([]string{}, t.RequiredStages...)
	}

	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || len([]rune(title)) > 200 {
			return nil, fmt.Errorf("%w: task title must contain 1–200 characters", ErrInvalidTaskInput)
		}
		t.Title = title
	}

	if req.Instructions != nil {
		if len([]rune(*req.Instructions)) > 200000 {
			return nil, fmt.Errorf("%w: instructions may contain up to 200000 characters", ErrInvalidTaskInput)
		}
		t.Instructions = project.PreserveProjectGuidance(t.Instructions, *req.Instructions)
		if len([]rune(t.Instructions)) > 200000 {
			return nil, fmt.Errorf("%w: instructions and saved project guidance exceed 200000 characters", ErrInvalidTaskInput)
		}
	}

	if req.Summary != nil {
		if len([]rune(*req.Summary)) > 12000 {
			return nil, fmt.Errorf("%w: summary may contain up to 12000 characters", ErrInvalidTaskInput)
		}
		t.Summary = strings.TrimSpace(*req.Summary)
	}
	if req.CompleteNote != nil {
		if len([]rune(*req.CompleteNote)) > 16000 {
			return nil, fmt.Errorf("%w: completion notes may contain up to 16000 characters", ErrInvalidTaskInput)
		}
		t.CompleteNote = strings.TrimSpace(*req.CompleteNote)
	}
	if req.DoDChecklist != nil {
		if err := validateChecklist(*req.DoDChecklist); err != nil {
			return nil, err
		}
		t.DoDChecklist = dedupeDoDChecklist(*req.DoDChecklist)
	}
	if req.SourceRoomID != nil {
		t.SourceRoomID = strings.TrimSpace(*req.SourceRoomID)
	}
	if req.ProjectIDs != nil {
		projectIDs := append([]string(nil), (*req.ProjectIDs)...)
		newProjectID := ""
		if len(projectIDs) > 0 {
			newProjectID = strings.TrimSpace(projectIDs[0])
			projectIDs[0] = newProjectID
		}
		if newProjectID != strings.TrimSpace(t.ProjectID) {
			if newProjectID == "" {
				return nil, fmt.Errorf("%w: choose an active destination project", ErrInvalidTaskInput)
			}
			if oldStatus != TaskStatusBacklog && oldStatus != TaskStatusBlocked {
				return nil, fmt.Errorf("%w: only backlog or blocked tasks can change projects", ErrInvalidTaskInput)
			}
			if s.isLocalAttemptActive != nil && s.isLocalAttemptActive(id) {
				return nil, ErrTaskActive
			}
			latest, latestErr := s.store.GetLatestAttempt(ctx, id)
			if latestErr != nil && !errors.Is(latestErr, ErrAttemptNotFound) {
				return nil, latestErr
			}
			if latest != nil && (latest.Status == AttemptStatusRunning || latest.Status == AttemptStatusQueued) {
				return nil, ErrTaskActive
			}
			if newProjectID != "" {
				if s.projectFinder == nil {
					return nil, fmt.Errorf("%w: project guidance is unavailable", ErrInvalidTaskInput)
				}
				newProject, projectErr := s.projectFinder.Get(ctx, newProjectID)
				if projectErr != nil || newProject == nil || newProject.IsArchived {
					return nil, fmt.Errorf("%w: destination project is unavailable or archived", ErrInvalidTaskInput)
				}
				scope := project.TaskScopeInstructions(t.Instructions)
				if s.projectGuidanceSnapshotter != nil {
					scope, projectErr = s.projectGuidanceSnapshotter.SnapshotTaskGuidance(scope, newProject)
					if projectErr != nil {
						return nil, fmt.Errorf("%w: destination project guidance could not be protected", ErrInvalidTaskInput)
					}
				} else {
					if project.SettingsFromMetadata(newProject.Metadata).Environment != "" {
						return nil, fmt.Errorf("%w: destination project environment cannot be protected", ErrInvalidTaskInput)
					}
					scope = project.SnapshotProjectGuidance(scope, newProject)
				}
				t.Instructions = scope
			}
		}
		t.ProjectIDs = projectIDs
		t.ProjectID = ""
		if len(t.ProjectIDs) > 0 {
			t.ProjectID = t.ProjectIDs[0]
		}
	}

	if req.Priority != nil {
		p := strings.ToLower(strings.TrimSpace(*req.Priority))
		switch p {
		case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
			t.Priority = p
		default:
			return nil, fmt.Errorf("%w: invalid priority ('%s')", ErrInvalidTaskInput, p)
		}
	}

	if req.AssignedAgent != nil {
		agent := strings.TrimSpace(*req.AssignedAgent)
		t.AssignedAgent = agent
	}

	if req.Status != nil {
		st := NormalizeStatus(*req.Status)
		switch st {
		case TaskStatusBacklog, TaskStatusQueued, TaskStatusPending, TaskStatusDoing, TaskStatusReview, TaskStatusDone, TaskStatusBlocked, "cancelled":
			if st != oldStatus {
				latest, e := s.store.GetLatestAttempt(ctx, id)
				if e != nil && !errors.Is(e, ErrAttemptNotFound) {
					return nil, e
				}
				if latest != nil {
					if latest.Status == AttemptStatusRunning && st != TaskStatusDoing {
						return nil, ErrTaskActive
					}
					if latest.Status == AttemptStatusQueued && st != TaskStatusDoing && st != TaskStatusQueued {
						return nil, ErrTaskActive
					}
				}
				if st == TaskStatusDone {
					if oldStatus != TaskStatusReview && !(archiveVerified && oldStatus == TaskStatusBlocked) {
						return nil, fmt.Errorf("%w: move the task to Review before approving it", ErrInvalidTaskInput)
					}
					if t.CompleteNote == "" {
						return nil, fmt.Errorf("%w: add completion notes and verification evidence before approval", ErrInvalidTaskInput)
					}
					var unverified []string
					for _, item := range t.DoDChecklist {
						if item.Completed && item.NotApplicable {
							return nil, fmt.Errorf("%w: an acceptance criterion cannot be both completed and not applicable", ErrInvalidTaskInput)
						}
						if !item.Completed && !item.NotApplicable {
							label := strings.TrimSpace(item.Text)
							if label == "" {
								label = strings.TrimSpace(item.ID)
							}
							if label == "" {
								label = "unnamed criterion"
							}
							unverified = append(unverified, label)
						}
						if item.NotApplicable && strings.TrimSpace(item.Evidence) == "" {
							return nil, fmt.Errorf("%w: a not-applicable criterion requires a reason", ErrInvalidTaskInput)
						}
					}
					if len(unverified) > 0 {
						preview := unverified
						suffix := ""
						if len(preview) > 3 {
							suffix = fmt.Sprintf(" (+%d more)", len(preview)-3)
							preview = preview[:3]
						}
						return nil, fmt.Errorf("%w: verify every acceptance criterion before approval (unverified: %s%s; if this task was superseded by a completed follow-up task, cancel it with a note referencing that task)", ErrInvalidTaskInput, strings.Join(preview, ", "), suffix)
					}
					if archiveVerified && latest != nil && (latest.CancelRequested || latest.CanceledAt != nil || latest.Status == AttemptStatusCanceled) {
						return nil, fmt.Errorf("%w: the Inbox task was cancelled", ErrInvalidTaskInput)
					}
					if latest != nil && latest.Status != AttemptStatusSucceeded && !archiveVerified {
						attempts, err := s.store.ListAttempts(ctx, id)
						if err != nil || !hasApprovableAttempt(t, attempts) {
							return nil, fmt.Errorf("%w: this execution has no successful result to approve", ErrInvalidTaskInput)
						}
					}
				}
				statusChanged = true
				newStatus = st
				t.Status = st
			}
		default:
			return nil, fmt.Errorf("%w: invalid task status '%s'", ErrInvalidTaskInput, st)
		}
	}

	if req.ExecutionCategory != nil {
		cat := NormalizeExecutionCategory(*req.ExecutionCategory)
		if cat != "" {
			t.ExecutionCategory = scopeConstrainedCategory(t.Title, t.Instructions, cat)
		}
	}
	if req.RequiredStages != nil {
		if invalid := InvalidStages(*req.RequiredStages); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: invalid required stages: %s", ErrInvalidTaskInput, strings.Join(invalid, ", "))
		}
		t.RequiredStages = NormalizeStages(*req.RequiredStages)
	}
	if req.BranchName != nil {
		t.BranchName = strings.TrimSpace(*req.BranchName)
	}
	if req.PRURL != nil {
		t.PRURL = strings.TrimSpace(*req.PRURL)
	}
	if req.PRNumber != nil {
		t.PRNumber = *req.PRNumber
	}
	if req.CommitSHA != nil {
		t.CommitSHA = strings.TrimSpace(*req.CommitSHA)
	}
	if req.DiffSummary != nil {
		t.DiffSummary = strings.TrimSpace(*req.DiffSummary)
	}
	if req.TestSummary != nil {
		t.TestSummary = strings.TrimSpace(*req.TestSummary)
	}

	if !statusChanged && taskNonStatusFieldsEqual(&before, beforeDoD, beforeProjectIDs, beforeRequiredStages, t) {
		return t, nil
	}

	t.UpdatedAt = time.Now().UTC()
	if err := s.store.UpdateTask(ctx, t); err != nil {
		return nil, fmt.Errorf("update task: %w", err)
	}

	if statusChanged {
		if newStatus == "cancelled" {
			_ = s.FinishTaskLaunches(ctx, t.ID, "cancelled")
		} else if newStatus == TaskStatusDone || newStatus == TaskStatusBlocked || newStatus == TaskStatusReview || newStatus == "failed" {
			_ = s.FinishTaskLaunches(ctx, t.ID, "stopped")
		}
		actMsg := fmt.Sprintf("Task status changed from '%s' to '%s'.", oldStatus, newStatus)
		if oldStatus == TaskStatusReview && newStatus == TaskStatusDoing {
			actMsg = "Task returned from Review to Doing. Execution is tracked separately; changing status does not launch an agent."
		}
		act := &TaskActivity{
			ID:           generateID("act"),
			TaskID:       t.ID,
			ActivityType: ActivityTypeStatusChange,
			Author:       author,
			OldStatus:    oldStatus,
			NewStatus:    newStatus,
			Message:      actMsg,
			CreatedAt:    t.UpdatedAt,
		}
		if err := s.store.CreateActivity(ctx, act); err != nil {
			log.Printf("[task-service] task=%s status_change activity failed: %v", t.ID, err)
		}
	} else {
		act := &TaskActivity{
			ID:           generateID("act"),
			TaskID:       t.ID,
			ActivityType: ActivityTypeUpdated,
			Author:       author,
			Message:      "Task details updated by the owner.",
			CreatedAt:    t.UpdatedAt,
		}
		if err := s.store.CreateActivity(ctx, act); err != nil {
			log.Printf("[task-service] task=%s updated activity failed: %v", t.ID, err)
		}
	}

	snapshot := *t
	transitionEvent, previousStatus = &snapshot, oldStatus
	return t, nil
}

func (s *Service) DeleteTask(ctx context.Context, id string) error {
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	latest, err := s.store.GetLatestAttempt(ctx, id)
	if err != nil && !errors.Is(err, ErrAttemptNotFound) {
		return err
	}
	if latest != nil && (latest.Status == AttemptStatusRunning || latest.Status == AttemptStatusQueued) {
		return ErrTaskActive
	}
	_ = s.FinishTaskLaunches(ctx, id, "stopped")
	return s.store.DeleteTask(ctx, id)
}

func (s *Service) AddComment(ctx context.Context, taskID string, author string, message string) (*TaskActivity, error) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return nil, fmt.Errorf("%w: comment cannot be empty", ErrInvalidTaskInput)
	}

	// Verify task exists
	if _, err := s.store.GetTask(ctx, taskID); err != nil {
		return nil, err
	}

	act := &TaskActivity{
		ID:           generateID("act"),
		TaskID:       taskID,
		ActivityType: ActivityTypeComment,
		Author:       author,
		Message:      msg,
		CreatedAt:    time.Now().UTC(),
	}

	if err := s.store.CreateActivity(ctx, act); err != nil {
		return nil, fmt.Errorf("create comment activity: %w", err)
	}

	return act, nil
}

func dedupeDoDChecklist(items []DoDItem) []DoDItem {
	if len(items) <= 1 {
		return append([]DoDItem(nil), items...)
	}
	seen := make(map[string]int, len(items))
	out := make([]DoDItem, 0, len(items))
	for _, item := range items {
		key := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(item.Text)), " "))
		if key == "" {
			out = append(out, item)
			continue
		}
		if idx, exists := seen[key]; exists {
			prev := out[idx]
			prevResolved := prev.Completed || prev.NotApplicable
			currResolved := item.Completed || item.NotApplicable
			if (currResolved && !prevResolved) || (currResolved == prevResolved && len(strings.TrimSpace(item.Evidence)) > len(strings.TrimSpace(prev.Evidence))) {
				out[idx] = item
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, item)
	}
	return out
}

func validateChecklist(items []DoDItem) error {
	if len(items) > 50 {
		return fmt.Errorf("%w: use up to 50 acceptance criteria", ErrInvalidTaskInput)
	}
	for i := range items {
		items[i].Text = strings.TrimSpace(items[i].Text)
		if len([]rune(items[i].Evidence)) > 4000 {
			return fmt.Errorf("%w: criterion evidence must be at most 4000 characters", ErrInvalidTaskInput)
		}
		if items[i].Completed && items[i].NotApplicable {
			return fmt.Errorf("%w: an acceptance criterion cannot be both completed and not applicable", ErrInvalidTaskInput)
		}
		if items[i].NotApplicable && strings.TrimSpace(items[i].Evidence) == "" {
			return fmt.Errorf("%w: a not-applicable criterion requires a reason", ErrInvalidTaskInput)
		}
		if items[i].Text == "" || len([]rune(items[i].Text)) > 4000 {
			return fmt.Errorf("%w: acceptance criteria must contain 1–4000 characters", ErrInvalidTaskInput)
		}
	}
	return nil
}

func taskCreationHash(req CreateTaskRequest) string {
	req.RequestID = ""
	req.Title = strings.TrimSpace(req.Title)
	req.Instructions = strings.TrimSpace(req.Instructions)
	if req.Status == "" {
		req.Status = TaskStatusBacklog
	}
	if req.Priority == "" {
		req.Priority = PriorityNormal
	}
	data, _ := json.Marshal(req)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func taskNonStatusFieldsEqual(before *Task, beforeDoD []DoDItem, beforeProjectIDs, beforeRequiredStages []string, after *Task) bool {
	if before == nil || after == nil {
		return false
	}
	if before.Title != after.Title ||
		before.Instructions != after.Instructions ||
		before.Summary != after.Summary ||
		before.CompleteNote != after.CompleteNote ||
		before.SourceRoomID != after.SourceRoomID ||
		before.ProjectID != after.ProjectID ||
		before.Priority != after.Priority ||
		before.AssignedAgent != after.AssignedAgent ||
		before.ExecutionCategory != after.ExecutionCategory ||
		before.BranchName != after.BranchName ||
		before.PRURL != after.PRURL ||
		before.PRNumber != after.PRNumber ||
		before.CommitSHA != after.CommitSHA ||
		before.DiffSummary != after.DiffSummary ||
		before.TestSummary != after.TestSummary {
		return false
	}
	if len(beforeDoD) != len(after.DoDChecklist) {
		return false
	}
	for i := range beforeDoD {
		if beforeDoD[i] != after.DoDChecklist[i] {
			return false
		}
	}
	if len(beforeProjectIDs) != len(after.ProjectIDs) {
		return false
	}
	for i := range beforeProjectIDs {
		if beforeProjectIDs[i] != after.ProjectIDs[i] {
			return false
		}
	}
	if (beforeRequiredStages == nil) != (after.RequiredStages == nil) || len(beforeRequiredStages) != len(after.RequiredStages) {
		return false
	}
	for i := range beforeRequiredStages {
		if beforeRequiredStages[i] != after.RequiredStages[i] {
			return false
		}
	}
	return true
}
