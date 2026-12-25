package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/server/wordpressapi"
)

type (
	WordPressDeployRequestBody       = wordpressapi.WordPressDeployRequestBody
	WordPressAssetUploadRequestBody  = wordpressapi.WordPressAssetUploadRequestBody
	WordPressAssetStatusRequestBody  = wordpressapi.WordPressAssetStatusRequestBody
	WordPressScriptInjectRequestBody = wordpressapi.WordPressScriptInjectRequestBody
	WordPressScriptToggleRequestBody = wordpressapi.WordPressScriptToggleRequestBody
	WordPressConfigTweakRequestBody  = wordpressapi.WordPressConfigTweakRequestBody
)

func (s *Server) wordpressAPI() *wordpressapi.Handler {
	return &wordpressapi.Handler{
		Orchestrator: s.wordpressOrchestrator,
		Webmaster:    s.wordpressWebmaster,
	}
}

func (s *Server) handleWordPressDeploy(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().Deploy(w, r)
}
func (s *Server) handleGetWordPressDeployment(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().GetDeployment(w, r)
}
func (s *Server) handleRestartWordPressDeployment(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().RestartDeployment(w, r)
}
func (s *Server) handleHealthCheckWordPressDeployment(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().HealthCheckDeployment(w, r)
}
func (s *Server) handleStopWordPressDeployment(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().StopDeployment(w, r)
}
func (s *Server) handleDeleteWordPressDeployment(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().DeleteDeployment(w, r)
}
func (s *Server) handleUploadWordPressAsset(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().UploadAsset(w, r)
}
func (s *Server) handleListWordPressAssets(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().ListAssets(w, r)
}
func (s *Server) handleToggleWordPressAssetStatus(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().ToggleAssetStatus(w, r)
}
func (s *Server) handleDeleteWordPressAsset(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().DeleteAsset(w, r)
}
func (s *Server) handleInjectWordPressScript(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().InjectScript(w, r)
}
func (s *Server) handleListWordPressScripts(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().ListScripts(w, r)
}
func (s *Server) handleToggleWordPressScript(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().ToggleScript(w, r)
}
func (s *Server) handleDeleteWordPressScript(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().DeleteScript(w, r)
}
func (s *Server) handleTweakWordPressConfig(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().TweakConfig(w, r)
}
func (s *Server) handleGetWordPressConfig(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().GetConfig(w, r)
}
func (s *Server) handleListWordPressWebmasterActions(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().ListWebmasterActions(w, r)
}
func (s *Server) handleGetWordPressCredentials(w http.ResponseWriter, r *http.Request) {
	s.wordpressAPI().GetCredentials(w, r)
}
