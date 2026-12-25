package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/inspectorapi"
)

func (s *Server) inspectorapiAPI() *inspectorapi.Handler {
	return &inspectorapi.Handler{Engine: s.inspectorEngine}
}

func (s *Server) handleCreateProjectFromZip(w http.ResponseWriter, r *http.Request) {
	s.inspectorapiAPI().CreateProjectFromZip(w, r)
}
func (s *Server) handleInspectZip(w http.ResponseWriter, r *http.Request) {
	s.inspectorapiAPI().InspectZip(w, r)
}
