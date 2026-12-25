package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/discussionsapi"
)

// RoomEvent represents an event pushed over Server-Sent Events (SSE).
type RoomEvent = discussionsapi.RoomEvent

// RoomEventBroker manages SSE client subscriptions and event fan-out per project room.
type RoomEventBroker = discussionsapi.RoomEventBroker

// CreateRoomPayload defines the JSON body for creating a discussion room.
type CreateRoomPayload = discussionsapi.CreateRoomPayload

// UpdateRoomPayload defines the JSON body for updating a discussion room.
type UpdateRoomPayload = discussionsapi.UpdateRoomPayload

// CreateMessagePayload defines the JSON body for posting a message in a discussion room.
type CreateMessagePayload = discussionsapi.CreateMessagePayload

// DistillTaskPayload defines the JSON body for extracting tasks from room messages.
type DistillTaskPayload = discussionsapi.DistillTaskPayload

// NewRoomEventBroker initializes a new thread-safe RoomEventBroker.
func NewRoomEventBroker() *RoomEventBroker {
	return discussionsapi.NewRoomEventBroker()
}

func (s *Server) discussionsAPIHandler() *discussionsapi.Handler {
	return &discussionsapi.Handler{
		ProjectStudioRepo: s.projectStudioRepo,
		AuthSvc:           s.authSvc,
		RoomEventBroker:   s.roomEventBroker,
		DistillerEngine:   s.distillerEngine,
		EnsureBroker: func() *discussionsapi.RoomEventBroker {
			if s.roomEventBroker == nil {
				s.roomEventBroker = NewRoomEventBroker()
			}
			return s.roomEventBroker
		},
		MarkRoomTitleManual: s.markRoomTitleManual,
		PublishInbox:        s.publishInbox,
		DrainSignal:         s.streamDrainSignal,
	}
}

func (s *Server) handleCreateProjectRoom(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().CreateProjectRoom(w, r)
}

func (s *Server) handleListProjectRooms(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().ListProjectRooms(w, r)
}

func (s *Server) handleGetProjectRoom(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().GetProjectRoom(w, r)
}

func (s *Server) handleUpdateProjectRoom(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().UpdateProjectRoom(w, r)
}

func (s *Server) handleDeleteProjectRoom(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().DeleteProjectRoom(w, r)
}

func (s *Server) handleCreateProjectMessage(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().CreateProjectMessage(w, r)
}

func (s *Server) handleListProjectMessages(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().ListProjectMessages(w, r)
}

func (s *Server) handleDeleteProjectMessage(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().DeleteProjectMessage(w, r)
}

func (s *Server) handleStreamRoomEvents(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().StreamRoomEvents(w, r)
}

func (s *Server) handleDistillTaskFromRoom(w http.ResponseWriter, r *http.Request) {
	s.discussionsAPIHandler().DistillTaskFromRoom(w, r)
}

// DistillTaskFromMessages extracts structured task title, description, and DoD checklist items.
func DistillTaskFromMessages(room *db.ProjectRoom, messages []db.ProjectMessage, payload DistillTaskPayload) *db.ProjectTask {
	return discussionsapi.DistillTaskFromMessages(room, messages, payload)
}
