package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/serverapi"
)

type CreateServerPayload = serverapi.CreateServerPayload

func (s *Server) serverAPI() *serverapi.Handler {
	return &serverapi.Handler{ServerRepo: s.serverRepo, KeyVault: s.keyVault, SSHManager: s.sshManager}
}

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	s.serverAPI().ListServers(w, r)
}
func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	s.serverAPI().GetServer(w, r)
}
func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	s.serverAPI().CreateServer(w, r)
}
func (s *Server) handleTestServer(w http.ResponseWriter, r *http.Request) {
	s.serverAPI().TestServer(w, r)
}
func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	s.serverAPI().DeleteServer(w, r)
}
