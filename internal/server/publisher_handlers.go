package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/publisherapi"
)

type (
	SetupWordPressIntegrationPayload = publisherapi.SetupWordPressIntegrationPayload
	PublishTaskPayload               = publisherapi.PublishTaskPayload
)

func (s *Server) publisherAPI() *publisherapi.Handler {
	var broadcast func(string, string, any)
	if s.roomEventBroker != nil {
		broadcast = s.roomEventBroker.Broadcast
	}
	return &publisherapi.Handler{
		Engine:             s.publisherEngine,
		ProjectStudioRepo:  s.projectStudioRepo,
		BroadcastRoomEvent: broadcast,
	}
}

func (s *Server) handleSetupWordPressIntegration(w http.ResponseWriter, r *http.Request) {
	s.publisherAPI().SetupWordPressIntegration(w, r)
}
func (s *Server) handleGetWordPressIntegration(w http.ResponseWriter, r *http.Request) {
	s.publisherAPI().GetWordPressIntegration(w, r)
}
func (s *Server) handlePublishTask(w http.ResponseWriter, r *http.Request) {
	s.publisherAPI().PublishTask(w, r)
}
func (s *Server) handleExportTask(w http.ResponseWriter, r *http.Request) {
	s.publisherAPI().ExportTask(w, r)
}
