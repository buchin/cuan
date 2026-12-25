package server

import (
	"time"

	"github.com/buchin/cuan/internal/server/workspacegc"
)

func diskUsedPercent(path string) (float64, bool) {
	return workspacegc.DiskUsedPercent(path)
}

func (s *Server) workspaceGC() *workspacegc.Runner {
	return &workspacegc.Runner{Cfg: s.cfg, ProjectSvc: s.projectSvc, TaskSvc: s.taskSvc}
}

func (s *Server) recoverTaskWorkspaceStorage(resources ServerTelemetry) bool {
	return s.workspaceGC().RecoverTaskWorkspaceStorage(taskStorageCritical(resources))
}

func (s *Server) runTaskWorkspaceGC() {
	s.workspaceGC().RunTaskWorkspaceGC()
}

func (s *Server) runAgentWorkspaceGC(maxAge time.Duration) {
	s.workspaceGC().RunAgentWorkspaceGC(maxAge)
}

func (s *Server) runReleaseGC() {
	s.workspaceGC().RunReleaseGC()
}

func (s *Server) runLogGC() {
	s.workspaceGC().RunLogGC()
}
