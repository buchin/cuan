package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/projectgitapi"
)

// ProjectCommitItem represents a single Git commit entry in project activity log.
type ProjectCommitItem = projectgitapi.ProjectCommitItem

// ProjectGitLogResponse is the JSON response for GET /api/v1/projects/{id}/git-log.
type ProjectGitLogResponse = projectgitapi.ProjectGitLogResponse

// CommitFileStat represents file modification stats in a single commit.
type CommitFileStat = projectgitapi.CommitFileStat

// ProjectCommitDetailResponse is the JSON response for GET /api/v1/projects/{id}/commits/{sha}.
type ProjectCommitDetailResponse = projectgitapi.ProjectCommitDetailResponse

func (s *Server) projectGitAPIHandler() *projectgitapi.Handler {
	return &projectgitapi.Handler{
		ProjectSvc:   s.projectSvc,
		TaskSvc:      s.taskSvc,
		RequireOwner: s.requireOwnerRole,
	}
}

func (s *Server) handleGetProjectGitLog(w http.ResponseWriter, r *http.Request) {
	s.projectGitAPIHandler().GetProjectGitLog(w, r)
}

func (s *Server) handleGetProjectCommitDetail(w http.ResponseWriter, r *http.Request) {
	s.projectGitAPIHandler().GetProjectCommitDetail(w, r)
}

func parseCommitTask(msg string) (string, string) {
	return projectgitapi.ParseCommitTask(msg)
}

func (s *Server) publishProjectTaskTerminalCommit(w http.ResponseWriter, r *http.Request, projectID, branch, commit, taskID, attemptID string, allowDefault bool) {
	s.projectGitAPIHandler().PublishProjectTaskTerminalCommit(w, r, projectID, branch, commit, taskID, attemptID, allowDefault)
}

func (s *Server) publishProjectTerminalCommit(w http.ResponseWriter, r *http.Request, id, branch, commit, scope string, allowDefault bool) {
	s.projectGitAPIHandler().PublishProjectTerminalCommit(w, r, id, branch, commit, scope, allowDefault)
}

func (s *Server) handlePushProjectRepo(w http.ResponseWriter, r *http.Request) {
	s.projectGitAPIHandler().PushProjectRepo(w, r)
}
