package projecttasksapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/discussionsapi"
	"github.com/buchin/cuan/internal/studio"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// Handler exposes project studio task CRUD, status patch, and runner state handlers.
type Handler struct {
	ProjectStudioRepo         db.ProjectStudioRepository
	TaskProjectRepo           db.TaskProjectRepository
	AgentExecutionHook        studio.AgentExecutionHook
	RoomEventBroker           *discussionsapi.RoomEventBroker
	TaskSvc                   *task.Service
	TerminalManager           *terminal.Manager
	IsProjectActive           func(ctx context.Context, projectID, excludeTaskID string) bool
	KickTaskLaunches          func()
	DispatchTaskCompletedPush func(ctx context.Context, t *task.Task)
	FormatAttemptLogs         func(ctx context.Context, attemptID string, maxLines int) string
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

func (h *Handler) projectActive(ctx context.Context, projectID, excludeTaskID string) bool {
	if h.IsProjectActive == nil {
		return false
	}
	return h.IsProjectActive(ctx, projectID, excludeTaskID)
}

// CreateProjectTaskPayload defines the request body for creating a task in a project.
type CreateProjectTaskPayload struct {
	ID              string       `json:"id,omitempty"`
	ProjectIDs      []string     `json:"project_ids,omitempty"`
	RoomID          *string      `json:"room_id,omitempty"`
	Title           string       `json:"title"`
	Description     string       `json:"description"`
	Status          string       `json:"status"`
	Priority        string       `json:"priority"`
	DoDChecklist    []db.DoDItem `json:"dod_checklist"`
	AssigneeID      *string      `json:"assignee_id,omitempty"`
	ParentTaskID    *string      `json:"parent_task_id,omitempty"`
	BatchID         *string      `json:"batch_id,omitempty"`
	Tags            []string     `json:"tags"`
	AgentOutput     string       `json:"agent_output,omitempty"`
	ExecutionStatus string       `json:"execution_status,omitempty"`
}

// UpdateProjectTaskPayload defines the request body for updating a project task.
type UpdateProjectTaskPayload struct {
	ProjectIDs      *[]string     `json:"project_ids,omitempty"`
	RoomID          *string       `json:"room_id,omitempty"`
	Title           *string       `json:"title,omitempty"`
	Description     *string       `json:"description,omitempty"`
	Status          *string       `json:"status,omitempty"`
	Priority        *string       `json:"priority,omitempty"`
	DoDChecklist    *[]db.DoDItem `json:"dod_checklist,omitempty"`
	AssigneeID      *string       `json:"assignee_id,omitempty"`
	ParentTaskID    *string       `json:"parent_task_id,omitempty"`
	BatchID         *string       `json:"batch_id,omitempty"`
	Tags            *[]string     `json:"tags,omitempty"`
	AgentOutput     *string       `json:"agent_output,omitempty"`
	ExecutionStatus *string       `json:"execution_status,omitempty"`
}

// PatchTaskStatusPayload defines the request body for updating only the status of a project task.
type PatchTaskStatusPayload struct {
	Status string `json:"status"`
}

// ProjectRunnerStateResponse represents real-time runner concurrency and queue state for a project.
type ProjectRunnerStateResponse struct {
	ProjectID    string                     `json:"project_id"`
	IsLocked     bool                       `json:"is_locked"`
	ActiveRunner *ProjectRunnerActiveDetail `json:"active_runner,omitempty"`
	QueuedTasks  []ProjectRunnerQueuedTask  `json:"queued_tasks"`
}

// ProjectRunnerActiveDetail represents the active lock-holder runner information.
type ProjectRunnerActiveDetail struct {
	TaskID          string    `json:"task_id"`
	Title           string    `json:"title"`
	AgentName       string    `json:"agent_name"`
	PID             int       `json:"pid,omitempty"`
	StartedAt       time.Time `json:"started_at"`
	DurationSeconds int       `json:"duration_seconds"`
	LiveActivity    string    `json:"live_activity,omitempty"`
	RecentOutput    string    `json:"recent_output,omitempty"`
}

// ProjectRunnerQueuedTask represents a task waiting in queue for the project lock.
type ProjectRunnerQueuedTask struct {
	QueuePosition   int       `json:"queue_position"`
	TaskID          string    `json:"task_id"`
	Title           string    `json:"title"`
	AgentName       string    `json:"agent_name"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	DurationSeconds int       `json:"duration_seconds"`
}

// CreateProjectTask creates a new project task with optional fan-out and batch attributes.
func (h *Handler) CreateProjectTask(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	var payload CreateProjectTaskPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		respondJSONError(w, http.StatusBadRequest, "task title cannot be empty")
		return
	}

	status := strings.TrimSpace(payload.Status)
	if status == "" {
		status = "backlog"
	}
	normStatus, err := db.NormalizeTaskStatus(status)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if normStatus == "doing" && h.projectActive(r.Context(), projectID, "") {
		normStatus = "queued"
	}

	priority := strings.TrimSpace(payload.Priority)
	if priority == "" {
		priority = "normal"
	}
	normPriority, err := db.NormalizeTaskPriority(priority)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if payload.RoomID != nil && strings.TrimSpace(*payload.RoomID) != "" {
		trimmedRoom := strings.TrimSpace(*payload.RoomID)
		if !db.IsValidUUID(trimmedRoom) {
			respondJSONError(w, http.StatusBadRequest, "invalid room_id uuid format")
			return
		}
		payload.RoomID = &trimmedRoom
	} else {
		payload.RoomID = nil
	}

	if payload.ParentTaskID != nil && strings.TrimSpace(*payload.ParentTaskID) != "" {
		trimmedParent := strings.TrimSpace(*payload.ParentTaskID)
		if !db.IsValidUUID(trimmedParent) {
			respondJSONError(w, http.StatusBadRequest, "invalid parent_task_id uuid format")
			return
		}
		payload.ParentTaskID = &trimmedParent
	} else {
		payload.ParentTaskID = nil
	}

	checklist := payload.DoDChecklist
	if checklist == nil {
		checklist = []db.DoDItem{}
	}

	tags := payload.Tags
	if tags == nil {
		tags = []string{}
	}

	normExec := "idle"
	if payload.ExecutionStatus != "" {
		ne, err := db.NormalizeTaskExecutionStatus(payload.ExecutionStatus)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		normExec = ne
	}

	pids := payload.ProjectIDs
	if len(pids) == 0 && projectID != "" {
		pids = []string{projectID}
	}

	pt := db.ProjectTask{
		ID:              payload.ID,
		ProjectID:       projectID,
		ProjectIDs:      pids,
		RoomID:          payload.RoomID,
		Title:           title,
		Description:     strings.TrimSpace(payload.Description),
		Status:          normStatus,
		Priority:        normPriority,
		DoDChecklist:    checklist,
		AssigneeID:      payload.AssigneeID,
		ParentTaskID:    payload.ParentTaskID,
		BatchID:         payload.BatchID,
		Tags:            tags,
		AgentOutput:     payload.AgentOutput,
		ExecutionStatus: normExec,
	}

	if err := h.ProjectStudioRepo.CreateTask(r.Context(), &pt); err != nil {
		if errors.Is(err, db.ErrDuplicateTask) {
			respondJSONError(w, http.StatusConflict, "project task already exists")
			return
		}
		if errors.Is(err, db.ErrEmptyTaskTitle) || errors.Is(err, db.ErrEmptyProjectID) || errors.Is(err, db.ErrInvalidUUID) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create project task: "+err.Error())
		return
	}

	if h.TaskProjectRepo != nil && len(pids) > 0 {
		_ = h.TaskProjectRepo.SetTaskProjects(r.Context(), pt.ID, pids)
	}

	var dispatchRes *studio.ExecutionDispatchResult
	if h.AgentExecutionHook != nil && pt.Status == "doing" {
		dispatchRes, _ = h.AgentExecutionHook.OnTaskStatusChanged(r.Context(), &pt, "backlog", pt.Status)
	}

	if h.RoomEventBroker != nil && pt.RoomID != nil && *pt.RoomID != "" {
		h.RoomEventBroker.Broadcast(*pt.RoomID, "task.created", pt.ToDTO())
	}

	taskDTO := pt.ToDTO()
	taskDTO.ProjectIDs = pids
	resp := map[string]any{
		"task": taskDTO,
	}
	if dispatchRes != nil {
		resp["execution_dispatch"] = dispatchRes
	}

	respondJSON(w, http.StatusCreated, resp)
}

// ListProjectTasks retrieves project tasks matching query filters.
func (h *Handler) ListProjectTasks(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	q := r.URL.Query()
	filter := db.ProjectTaskFilter{
		ProjectID:       projectID,
		Status:          strings.TrimSpace(q.Get("status")),
		Priority:        strings.TrimSpace(q.Get("priority")),
		ExecutionStatus: strings.TrimSpace(q.Get("execution_status")),
	}

	if parentID := strings.TrimSpace(q.Get("parent_task_id")); parentID != "" {
		filter.ParentTaskID = &parentID
	}
	if batchID := strings.TrimSpace(q.Get("batch_id")); batchID != "" {
		filter.BatchID = &batchID
	}
	if roomID := strings.TrimSpace(q.Get("room_id")); roomID != "" {
		filter.RoomID = &roomID
	}
	if assigneeID := strings.TrimSpace(q.Get("assignee_id")); assigneeID != "" {
		filter.AssigneeID = &assigneeID
	}

	tag := strings.TrimSpace(q.Get("tag"))
	if tag == "" {
		tag = strings.TrimSpace(q.Get("tags"))
	}
	filter.Tag = tag

	tasks, err := h.ProjectStudioRepo.ListTasks(r.Context(), filter)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list project tasks: "+err.Error())
		return
	}

	dtos := make([]db.ProjectTaskDTO, len(tasks))
	for i, t := range tasks {
		dto := t.ToDTO()
		if h.TaskProjectRepo != nil {
			if linkedPids, pErr := h.TaskProjectRepo.GetProjectsByTask(r.Context(), t.ID); pErr == nil && len(linkedPids) > 0 {
				dto.ProjectIDs = linkedPids
			}
		}
		dtos[i] = dto
	}

	projectIDsParam := strings.TrimSpace(q.Get("project_ids"))
	if projectIDsParam != "" {
		reqPids := strings.Split(projectIDsParam, ",")
		var filteredDtos []db.ProjectTaskDTO
		for _, dto := range dtos {
			matched := false
			for _, pid := range reqPids {
				pid = strings.TrimSpace(pid)
				if pid == "" {
					continue
				}
				if dto.ProjectID == pid {
					matched = true
					break
				}
				for _, linked := range dto.ProjectIDs {
					if linked == pid {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if matched {
				filteredDtos = append(filteredDtos, dto)
			}
		}
		dtos = filteredDtos
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"tasks": dtos,
		"count": len(dtos),
	})
}

// GetProjectTask retrieves a single project task by its ID.
func (h *Handler) GetProjectTask(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	if !db.IsValidUUID(taskID) {
		respondJSONError(w, http.StatusBadRequest, "invalid task uuid format")
		return
	}

	pt, err := h.ProjectStudioRepo.GetTaskByID(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project task: "+err.Error())
		return
	}

	dto := pt.ToDTO()
	if h.TaskProjectRepo != nil {
		if linkedPids, pErr := h.TaskProjectRepo.GetProjectsByTask(r.Context(), pt.ID); pErr == nil && len(linkedPids) > 0 {
			dto.ProjectIDs = linkedPids
		}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"task": dto,
	})
}

// UpdateProjectTask updates details of a project task.
func (h *Handler) UpdateProjectTask(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	if !db.IsValidUUID(taskID) {
		respondJSONError(w, http.StatusBadRequest, "invalid task uuid format")
		return
	}

	pt, err := h.ProjectStudioRepo.GetTaskByID(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project task: "+err.Error())
		return
	}

	oldStatus := pt.Status

	var payload UpdateProjectTaskPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if payload.Title != nil {
		t := strings.TrimSpace(*payload.Title)
		if t == "" {
			respondJSONError(w, http.StatusBadRequest, "task title cannot be empty")
			return
		}
		pt.Title = t
	}

	if payload.Description != nil {
		pt.Description = strings.TrimSpace(*payload.Description)
	}

	if payload.Status != nil {
		normStatus, err := db.NormalizeTaskStatus(*payload.Status)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if normStatus == "doing" && oldStatus != "doing" && h.projectActive(r.Context(), pt.ProjectID, pt.ID) {
			normStatus = "queued"
		}
		pt.Status = normStatus
	}

	if payload.Priority != nil {
		normPriority, err := db.NormalizeTaskPriority(*payload.Priority)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		pt.Priority = normPriority
	}

	if payload.DoDChecklist != nil {
		pt.DoDChecklist = *payload.DoDChecklist
	}

	if payload.AssigneeID != nil {
		pt.AssigneeID = payload.AssigneeID
	}

	if payload.ParentTaskID != nil {
		pID := strings.TrimSpace(*payload.ParentTaskID)
		if pID != "" {
			if !db.IsValidUUID(pID) {
				respondJSONError(w, http.StatusBadRequest, "invalid parent_task_id uuid format")
				return
			}
			pt.ParentTaskID = &pID
		} else {
			pt.ParentTaskID = nil
		}
	}

	if payload.BatchID != nil {
		bID := strings.TrimSpace(*payload.BatchID)
		if bID != "" {
			pt.BatchID = &bID
		} else {
			pt.BatchID = nil
		}
	}

	if payload.Tags != nil {
		pt.Tags = *payload.Tags
	}

	if payload.RoomID != nil {
		rID := strings.TrimSpace(*payload.RoomID)
		if rID != "" {
			if !db.IsValidUUID(rID) {
				respondJSONError(w, http.StatusBadRequest, "invalid room_id uuid format")
				return
			}
			pt.RoomID = &rID
		} else {
			pt.RoomID = nil
		}
	}

	if payload.AgentOutput != nil {
		pt.AgentOutput = *payload.AgentOutput
	}

	if payload.ExecutionStatus != nil {
		normExec, err := db.NormalizeTaskExecutionStatus(*payload.ExecutionStatus)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		pt.ExecutionStatus = normExec
	}

	if payload.ProjectIDs != nil {
		pt.ProjectIDs = *payload.ProjectIDs
		if h.TaskProjectRepo != nil {
			_ = h.TaskProjectRepo.SetTaskProjects(r.Context(), pt.ID, *payload.ProjectIDs)
		}
	}

	if err := h.ProjectStudioRepo.UpdateTask(r.Context(), pt); err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to update project task: "+err.Error())
		return
	}

	if h.TaskSvc != nil && payload.Status != nil && oldStatus != pt.Status {
		if t, err := h.TaskSvc.Store().GetTask(r.Context(), pt.ID); err == nil && t != nil {
			t.Status = pt.Status
			_ = h.TaskSvc.Store().UpdateTask(r.Context(), t)
			if pt.Status == "done" && oldStatus != "done" && h.DispatchTaskCompletedPush != nil {
				h.DispatchTaskCompletedPush(r.Context(), t)
			}
		}
		if pt.Status == "done" || pt.Status == "review" || pt.Status == "blocked" || pt.Status == "cancelled" || pt.Status == "failed" {
			_ = h.TaskSvc.FinishTaskLaunches(r.Context(), pt.ID, "stopped")
			if h.KickTaskLaunches != nil {
				h.KickTaskLaunches()
			}
		}
	}

	var dispatchRes *studio.ExecutionDispatchResult
	if h.AgentExecutionHook != nil && pt.Status == "doing" && oldStatus != "doing" {
		dispatchRes, _ = h.AgentExecutionHook.OnTaskStatusChanged(r.Context(), pt, oldStatus, pt.Status)
	}

	taskDTO := pt.ToDTO()
	if payload.ProjectIDs != nil {
		taskDTO.ProjectIDs = *payload.ProjectIDs
	} else if h.TaskProjectRepo != nil {
		if linkedPids, err := h.TaskProjectRepo.GetProjectsByTask(r.Context(), pt.ID); err == nil && len(linkedPids) > 0 {
			taskDTO.ProjectIDs = linkedPids
		}
	}

	if h.RoomEventBroker != nil && pt.RoomID != nil && *pt.RoomID != "" {
		eventData := map[string]any{
			"task": taskDTO,
		}
		if dispatchRes != nil {
			eventData["execution_dispatch"] = dispatchRes
		}
		h.RoomEventBroker.Broadcast(*pt.RoomID, "task.updated", eventData)
	}

	resp := map[string]any{
		"task": taskDTO,
	}
	if dispatchRes != nil {
		resp["execution_dispatch"] = dispatchRes
	}

	respondJSON(w, http.StatusOK, resp)
}

// PatchProjectTaskStatus updates only the status of a project task.
func (h *Handler) PatchProjectTaskStatus(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	if !db.IsValidUUID(taskID) {
		respondJSONError(w, http.StatusBadRequest, "invalid task uuid format")
		return
	}

	var payload PatchTaskStatusPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	normStatus, err := db.NormalizeTaskStatus(payload.Status)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	oldTask, err := h.ProjectStudioRepo.GetTaskByID(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project task: "+err.Error())
		return
	}
	oldStatus := oldTask.Status

	if normStatus == "doing" && oldStatus != "doing" && h.projectActive(r.Context(), oldTask.ProjectID, taskID) {
		normStatus = "queued"
	}

	if err := h.ProjectStudioRepo.UpdateTaskStatus(r.Context(), taskID, normStatus); err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to update task status: "+err.Error())
		return
	}

	if h.TaskSvc != nil {
		if t, err := h.TaskSvc.Store().GetTask(r.Context(), taskID); err == nil && t != nil {
			t.Status = normStatus
			_ = h.TaskSvc.Store().UpdateTask(r.Context(), t)
			if normStatus == "done" && oldStatus != "done" && h.DispatchTaskCompletedPush != nil {
				h.DispatchTaskCompletedPush(r.Context(), t)
			}
		}
		if normStatus == "done" || normStatus == "review" || normStatus == "blocked" || normStatus == "cancelled" || normStatus == "failed" {
			_ = h.TaskSvc.FinishTaskLaunches(r.Context(), taskID, "stopped")
			if h.KickTaskLaunches != nil {
				h.KickTaskLaunches()
			}
		}
	}

	pt, err := h.ProjectStudioRepo.GetTaskByID(r.Context(), taskID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to get updated project task: "+err.Error())
		return
	}

	var dispatchRes *studio.ExecutionDispatchResult
	if h.AgentExecutionHook != nil && normStatus == "doing" && oldStatus != "doing" {
		dispatchRes, _ = h.AgentExecutionHook.OnTaskStatusChanged(r.Context(), pt, oldStatus, normStatus)
	}

	if h.RoomEventBroker != nil && pt.RoomID != nil && *pt.RoomID != "" {
		eventData := map[string]any{
			"id":     taskID,
			"status": normStatus,
			"task":   pt.ToDTO(),
		}
		if dispatchRes != nil {
			eventData["execution_dispatch"] = dispatchRes
		}
		h.RoomEventBroker.Broadcast(*pt.RoomID, "task.status_changed", eventData)
	}

	resp := map[string]any{
		"task": pt.ToDTO(),
	}
	if dispatchRes != nil {
		resp["execution_dispatch"] = dispatchRes
	}

	respondJSON(w, http.StatusOK, resp)
}

// DeleteProjectTask deletes a project task by its ID.
func (h *Handler) DeleteProjectTask(w http.ResponseWriter, r *http.Request) {
	if h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project studio repository is not configured")
		return
	}

	taskID := strings.TrimSpace(chi.URLParam(r, "id"))
	if taskID == "" {
		respondJSONError(w, http.StatusBadRequest, "task id is required")
		return
	}
	if !db.IsValidUUID(taskID) {
		respondJSONError(w, http.StatusBadRequest, "invalid task uuid format")
		return
	}

	pt, err := h.ProjectStudioRepo.GetTaskByID(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get project task: "+err.Error())
		return
	}

	if err := h.ProjectStudioRepo.DeleteTask(r.Context(), taskID); err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			respondJSONError(w, http.StatusNotFound, "project task not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete project task: "+err.Error())
		return
	}

	if h.TaskSvc != nil {
		_ = h.TaskSvc.FinishTaskLaunches(r.Context(), taskID, "stopped")
		if h.KickTaskLaunches != nil {
			h.KickTaskLaunches()
		}
	}

	if h.RoomEventBroker != nil && pt.RoomID != nil && *pt.RoomID != "" {
		h.RoomEventBroker.Broadcast(*pt.RoomID, "task.deleted", map[string]string{
			"id":         taskID,
			"project_id": pt.ProjectID,
		})
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"id":     taskID,
	})
}

// GetProjectRunnerState provides real-time runner and queue state visibility.
func (h *Handler) GetProjectRunnerState(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	isLocked := h.projectActive(r.Context(), projectID, "")

	var activeTaskID string
	var pid int
	var startedAt time.Time
	var recentOutput string

	if h.TerminalManager != nil {
		if active := h.TerminalManager.GetProjectActiveRunner(projectID); active != nil {
			activeTaskID = active.TaskID
			pid = active.PID
			startedAt = active.CreatedAt
			recentOutput = active.RecentOutput
		}
	}

	var tasks []*task.TaskItemResponse
	if h.TaskSvc != nil {
		tasks, _ = h.TaskSvc.ListTasks(r.Context(), task.TaskFilter{ProjectID: projectID})
	}
	var latestMap map[string]*task.TaskAttempt
	if h.TaskSvc != nil && len(tasks) > 0 {
		taskIDs := make([]string, len(tasks))
		for i, t := range tasks {
			taskIDs[i] = t.ID
		}
		latestMap = h.TaskSvc.LatestAttemptsMapForIDs(r.Context(), taskIDs)
	}

	if activeTaskID == "" && len(tasks) > 0 {
		for _, t := range tasks {
			if task.IsDedicatedTerminalTitle(t.Title) {
				continue
			}
			if t.Status == task.TaskStatusDoing || t.Status == "working" {
				activeTaskID = t.ID
				startedAt = t.UpdatedAt
				break
			}
			if latest := latestMap[t.ID]; latest != nil && latest.Status == task.AttemptStatusRunning {
				activeTaskID = t.ID
				if latest.StartedAt != nil {
					startedAt = *latest.StartedAt
				}
				break
			}
		}
	}

	var activeRunner *ProjectRunnerActiveDetail
	if activeTaskID != "" {
		taskTitle := activeTaskID
		taskAgent := "agy"
		var liveActivity string
		if h.TaskSvc != nil {
			if detail, err := h.TaskSvc.GetTaskDetail(r.Context(), activeTaskID); err == nil && detail != nil {
				taskTitle = detail.Title
				if detail.AssignedAgent != "" {
					taskAgent = detail.AssignedAgent
				} else if detail.LatestAttempt != nil && detail.LatestAttempt.AgentName != "" {
					taskAgent = detail.LatestAttempt.AgentName
				}
				for i := len(detail.Activities) - 1; i >= 0; i-- {
					act := detail.Activities[i]
					if act != nil && strings.TrimSpace(act.Message) != "" {
						liveActivity = act.Message
						break
					}
				}
				if liveActivity == "" && detail.LatestAttempt != nil && h.FormatAttemptLogs != nil {
					liveActivity = h.FormatAttemptLogs(r.Context(), detail.LatestAttempt.ID, 15)
				}
			}
		}
		var durSec int
		if !startedAt.IsZero() {
			durSec = int(time.Since(startedAt).Seconds())
		}
		activeRunner = &ProjectRunnerActiveDetail{
			TaskID:          activeTaskID,
			Title:           taskTitle,
			AgentName:       taskAgent,
			PID:             pid,
			StartedAt:       startedAt,
			DurationSeconds: durSec,
			LiveActivity:    liveActivity,
			RecentOutput:    recentOutput,
		}
	}

	queuedTasks := []ProjectRunnerQueuedTask{}
	if len(tasks) > 0 {
		var qTasks []*task.TaskItemResponse
		for _, t := range tasks {
			if t.ID == activeTaskID {
				continue
			}
			if t.Status == task.TaskStatusQueued || t.Status == "pending" {
				qTasks = append(qTasks, t)
			} else if latest := latestMap[t.ID]; latest != nil && latest.Status == task.AttemptStatusQueued {
				qTasks = append(qTasks, t)
			}
		}
		sort.Slice(qTasks, func(i, j int) bool {
			return qTasks[i].CreatedAt.Before(qTasks[j].CreatedAt)
		})
		for idx, qt := range qTasks {
			agentName := qt.AssignedAgent
			if agentName == "" {
				agentName = "agy"
			}
			durSec := int(time.Since(qt.CreatedAt).Seconds())
			queuedTasks = append(queuedTasks, ProjectRunnerQueuedTask{
				QueuePosition:   idx + 1,
				TaskID:          qt.ID,
				Title:           qt.Title,
				AgentName:       agentName,
				Status:          string(qt.Status),
				CreatedAt:       qt.CreatedAt,
				DurationSeconds: durSec,
			})
		}
	}

	respondJSON(w, http.StatusOK, ProjectRunnerStateResponse{
		ProjectID:    projectID,
		IsLocked:     isLocked,
		ActiveRunner: activeRunner,
		QueuedTasks:  queuedTasks,
	})
}
