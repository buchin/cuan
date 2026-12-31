package server

import (
	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
)

// registerDeployerRoutes mounts public deployer gatekeepers/webhooks and
// authenticated Owner-only legacy /api/* deployer endpoints on root router.
func (s *Server) registerDeployerRoutes(r chi.Router) {
	// Caddy On-Demand TLS Security Gatekeeper (Sprint 5 S05.2)
	r.Get("/api/caddy/ask", s.handleCaddyAsk)
	r.Get("/api/domains/check-ask", s.handleCaddyAsk)

	// Git push webhooks (authenticated via HMAC-SHA256 signature or per-project deploy secret)
	r.Post("/api/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)
	r.Post("/api/v1/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)
	r.Post("/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)

	// Legacy root /api/* deployment, server, domain, alert, provisioner, and script-deploy endpoints
	// MUST require valid session authentication and Owner role.
	r.Group(func(pr chi.Router) {
		pr.Use(auth.Middleware(s.authSvc))
		pr.Use(auth.RequireOwner())

		// Studio Deployments Engine Endpoints (Sprint 3)
		pr.Get("/api/deployments", s.handleListDeployments)
		pr.Post("/api/deployments/upload", s.handleUploadDeploymentZip)
		pr.Post("/api/deployments/git", s.handleCreateDeploymentGit)
		pr.Post("/api/deployments", s.handleCreateDeployment)
		pr.Get("/api/deployments/{id}", s.handleGetDeployment)
		pr.Post("/api/deployments/{id}/start", s.handleStartDeployment)
		pr.Post("/api/deployments/{id}/stop", s.handleStopDeployment)
		pr.Post("/api/deployments/{id}/restart", s.handleRestartDeployment)
		pr.Delete("/api/deployments/{id}", s.handleDeleteDeployment)
		pr.Get("/api/deployments/{id}/logs", s.handleGetDeploymentLogs)
		pr.Get("/api/deployments/{id}/health", s.handleGetDeploymentHealth)
		pr.Post("/api/deployments/{id}/health/check-now", s.handleCheckDeploymentHealthNow)

		// BYOS Server Management Endpoints (Sprint 4 S04.2 & Sprint 6 S06.2)
		pr.Get("/api/servers", s.handleListServers)
		pr.Post("/api/servers", s.handleCreateServer)
		pr.Get("/api/servers/{id}", s.handleGetServer)
		pr.Get("/api/servers/{id}/metrics", s.handleGetServerMetrics)
		pr.Post("/api/servers/{id}/test", s.handleTestServer)
		pr.Delete("/api/servers/{id}", s.handleDeleteServer)

		// Custom Domain & DNS Verification Endpoints (Sprint 5 S05.3)
		pr.Post("/api/deployments/{id}/domains", s.handleCreateDeploymentDomain)
		pr.Get("/api/deployments/{id}/domains", s.handleListDeploymentDomains)
		pr.Get("/api/domains", s.handleListDomains)
		pr.Get("/api/domains/{id}", s.handleGetDomain)
		pr.Post("/api/domains/{id}/verify", s.handleVerifyDomain)
		pr.Delete("/api/domains/{id}", s.handleDeleteDomain)

		// Incident Alert Dispatcher & Multi-Channel Notification Engine Endpoints (Sprint 6 S06.3)
		pr.Post("/api/projects/{id}/alert-channels", s.handleCreateAlertChannel)
		pr.Get("/api/projects/{id}/alert-channels", s.handleListAlertChannels)
		pr.Post("/api/alert-channels/{id}/test", s.handleTestAlertChannel)
		pr.Delete("/api/alert-channels/{id}", s.handleDeleteAlertChannel)
		pr.Get("/api/incidents", s.handleListIncidents)

		// Automated Database Provisioner & Environment Secrets Endpoints (Sprint 12 S12.2)
		pr.Post("/api/projects/{id}/provision-db", s.handleProvisionProjectDatabase)
		pr.Post("/api/projects/{id}/generate-env", s.handleGenerateProjectEnv)
		pr.Get("/api/projects/{id}/env", s.handleGetProjectEnv)

		// Script Build Runner & Process Supervisor Endpoints (Sprint 12 S12.3)
		pr.Post("/api/projects/{id}/script-deploy", s.handleScriptDeploy)
		pr.Get("/api/projects/{id}/script-deploy/logs", s.handleScriptDeployLogs)
		pr.Post("/api/projects/{id}/script-deploy/restart", s.handleScriptDeployRestart)
		pr.Get("/api/projects/{id}/script-deploy/status", s.handleScriptDeployStatus)
		pr.Get("/api/projects/{id}/deployments", s.handleGetProjectDeployments)
		pr.Post("/api/projects/{id}/deployments", s.handleTriggerProjectDeployment)
		pr.Get("/api/projects/{id}/deployments/{dep_id}", s.handleGetProjectDeploymentDetail)
		pr.Post("/api/projects/{id}/deployments/{dep_id}/cancel", s.handleCancelProjectDeployment)
		pr.Put("/api/projects/{id}/deployment-config", s.handleUpdateProjectDeploymentConfig)
	})
}

// registerDeployerV1Routes mounts public deployer gatekeepers/webhooks inside /api/v1 router.
func (s *Server) registerDeployerV1Routes(r chi.Router) {
	r.Get("/caddy/ask", s.handleCaddyAsk)
	r.Post("/projects/{id}/webhooks/deploy", s.handleProjectDeployWebhook)
}

// registerDeployerProtectedRoutes mounts authenticated Owner-only deployer, BYOS, domain,
// alert, provisioner, and script-deploy endpoints inside the /api/v1 protected router.
func (s *Server) registerDeployerProtectedRoutes(pr chi.Router) {
	pr.Group(func(or chi.Router) {
		or.Use(auth.RequireOwner())

		// Observability Alert Channels & Incidents in v1
		or.Post("/projects/{id}/alert-channels", s.handleCreateAlertChannel)
		or.Get("/projects/{id}/alert-channels", s.handleListAlertChannels)
		or.Post("/alert-channels/{id}/test", s.handleTestAlertChannel)
		or.Delete("/alert-channels/{id}", s.handleDeleteAlertChannel)
		or.Get("/incidents", s.handleListIncidents)

		// Automated Database Provisioner & Environment Secrets in v1 (Sprint 12 S12.2)
		or.Post("/projects/{id}/provision-db", s.handleProvisionProjectDatabase)
		or.Post("/projects/{id}/generate-env", s.handleGenerateProjectEnv)
		or.Get("/projects/{id}/env", s.handleGetProjectEnv)

		// Script Build Runner & Process Supervisor in v1 (Sprint 12 S12.3)
		or.Post("/projects/{id}/script-deploy", s.handleScriptDeploy)
		or.Get("/projects/{id}/script-deploy/logs", s.handleScriptDeployLogs)
		or.Post("/projects/{id}/script-deploy/restart", s.handleScriptDeployRestart)
		or.Get("/projects/{id}/script-deploy/status", s.handleScriptDeployStatus)
		or.Post("/projects/{id}/deployment-webhook-secret/reveal", s.handleRevealProjectDeployWebhookSecret)

		// Studio Deployments route group in /api/v1
		or.Route("/deployments", func(dr chi.Router) {
			dr.Get("/", s.handleListDeployments)
			dr.Post("/upload", s.handleUploadDeploymentZip)
			dr.Post("/git", s.handleCreateDeploymentGit)
			dr.Post("/", s.handleCreateDeployment)
			dr.Get("/{id}", s.handleGetDeployment)
			dr.Post("/{id}/start", s.handleStartDeployment)
			dr.Post("/{id}/stop", s.handleStopDeployment)
			dr.Post("/{id}/restart", s.handleRestartDeployment)
			dr.Delete("/{id}", s.handleDeleteDeployment)
			dr.Get("/{id}/logs", s.handleGetDeploymentLogs)
			dr.Get("/{id}/health", s.handleGetDeploymentHealth)
			dr.Post("/{id}/health/check-now", s.handleCheckDeploymentHealthNow)
			dr.Post("/{id}/domains", s.handleCreateDeploymentDomain)
			dr.Get("/{id}/domains", s.handleListDeploymentDomains)
		})

		// BYOS Server Management route group in /api/v1
		or.Route("/servers", func(sr chi.Router) {
			sr.Get("/", s.handleListServers)
			sr.Post("/", s.handleCreateServer)
			sr.Get("/{id}", s.handleGetServer)
			sr.Get("/{id}/metrics", s.handleGetServerMetrics)
			sr.Post("/{id}/test", s.handleTestServer)
			sr.Delete("/{id}", s.handleDeleteServer)
		})

		// Custom Domain & DNS Verification route group in /api/v1
		or.Route("/domains", func(dr chi.Router) {
			dr.Get("/", s.handleListDomains)
			dr.Get("/{id}", s.handleGetDomain)
			dr.Post("/{id}/verify", s.handleVerifyDomain)
			dr.Delete("/{id}", s.handleDeleteDomain)
		})
	})
}
