package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/creatorapi"
)

func (s *Server) creatorapiAPI() *creatorapi.Handler {
	return &creatorapi.Handler{BlueprintEngine: s.blueprintEngine, TaskExecutionEngine: s.taskExecutionEngine}
}

func (s *Server) handleListCreatorTemplates(w http.ResponseWriter, r *http.Request) {
	s.creatorapiAPI().ListCreatorTemplates(w, r)
}
func (s *Server) handleGetCreatorTemplate(w http.ResponseWriter, r *http.Request) {
	s.creatorapiAPI().GetCreatorTemplate(w, r)
}
func (s *Server) handleInstantiateCreatorProject(w http.ResponseWriter, r *http.Request) {
	s.creatorapiAPI().InstantiateCreatorProject(w, r)
}
func (s *Server) handleExecuteTaskAgent(w http.ResponseWriter, r *http.Request) {
	s.creatorapiAPI().ExecuteTaskAgent(w, r)
}
