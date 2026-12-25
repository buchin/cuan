package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/projecttasksapi"
)

// CreateProjectTaskPayload defines the request body for creating a task in a project.
type CreateProjectTaskPayload = projecttasksapi.CreateProjectTaskPayload

// UpdateProjectTaskPayload defines the request body for updating a project task.
type UpdateProjectTaskPayload = projecttasksapi.UpdateProjectTaskPayload

// PatchTaskStatusPayload defines the request body for updating only the status of a project task.
type PatchTaskStatusPayload = projecttasksapi.PatchTaskStatusPayload

// ProjectRunnerStateResponse represents real-time runner concurrency and queue state for a project.
type ProjectRunnerStateResponse = projecttasksapi.ProjectRunnerStateResponse

// ProjectRunnerActiveDetail represents the active lock-holder runner information.
type ProjectRunnerActiveDetail = projecttasksapi.ProjectRunnerActiveDetail

// ProjectRunnerQueuedTask represents a task waiting in queue for the project lock.
type ProjectRunnerQueuedTask = projecttasksapi.ProjectRunnerQueuedTask

func (s *Server) projectTasksAPIHandler() *projecttasksapi.Handler {
	return &projecttasksapi.Handler{
		ProjectStudioRepo:         s.projectStudioRepo,
		TaskProjectRepo:           s.taskProjectRepo,
		AgentExecutionHook:        s.agentExecutionHook,
		RoomEventBroker:           s.roomEventBroker,
		TaskSvc:                   s.taskSvc,
		TerminalManager:           s.terminalManager,
		IsProjectActive:           s.isProjectActive,
		KickTaskLaunches:          s.kickTaskLaunches,
		DispatchTaskCompletedPush: s.DispatchTaskCompletedPush,
		FormatAttemptLogs:         s.formatAttemptTerminalLogs,
	}
}

func (s *Server) handleCreateProjectTask(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().CreateProjectTask(w, r)
}

func (s *Server) handleListProjectTasks(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().ListProjectTasks(w, r)
}

func (s *Server) handleGetProjectTask(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().GetProjectTask(w, r)
}

func (s *Server) handleUpdateProjectTask(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().UpdateProjectTask(w, r)
}

func (s *Server) handlePatchProjectTaskStatus(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().PatchProjectTaskStatus(w, r)
}

func (s *Server) handleDeleteProjectTask(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().DeleteProjectTask(w, r)
}

func (s *Server) handleGetProjectRunnerState(w http.ResponseWriter, r *http.Request) {
	s.projectTasksAPIHandler().GetProjectRunnerState(w, r)
}
