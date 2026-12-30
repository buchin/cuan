package server

import (
	"net/http"

	"github.com/buchin/cuan/internal/auth"
	"github.com/go-chi/chi/v5"
)

// registerVisitorChatRoutes mounts public Dojo-compatible live chat widget and visitor APIs.
func (s *Server) registerVisitorChatRoutes(r chi.Router) {
	r.Post("/api/webhooks/resend", s.handleResendReceiptWebhook)
	r.Get("/api/v1/contacts/broadcast/unsubscribe", s.handleBroadcastUnsubscribe)
	r.Post("/api/v1/contacts/broadcast/unsubscribe", s.handleBroadcastUnsubscribe)
	r.With(chatCORSMiddleware).Get("/chat/widget.js", s.handleChatWidgetJS)
	r.With(chatCORSMiddleware).Options("/chat/widget.js", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	r.Route("/api/chat", func(cr chi.Router) {
		cr.Use(chatCORSMiddleware)
		cr.Post("/session", s.handleVisitorChatSession)
		cr.Get("/messages", s.handleVisitorGetMessages)
		cr.Post("/messages", s.handleVisitorSendMessage)
		cr.Post("/attachments", s.handleVisitorUploadAttachment)
		cr.Get("/attachments/{id}", s.handleVisitorDownloadAttachment)
		cr.Post("/sessions/{uuid}/page", s.handleVisitorPageTelemetry)
		cr.Post("/receipts", s.handleVisitorReceipts)
		cr.Post("/idle/check", s.handleTriggerChatIdleCheck)

		// Internal inbox/operator endpoints must require owner authentication.
		cr.Group(func(ir chi.Router) {
			ir.Use(auth.Middleware(s.authSvc))
			ir.Get("/contacts", s.handleInternalListContacts)
			ir.Get("/conversations", s.handleInternalListContacts)
			ir.Get("/canned-responses", s.handleListCannedResponses)
			ir.Get("/conversations/{id}/messages", s.handleInternalGetConversationMessages)
			ir.Get("/conversations/{id}/grounding", s.handleGetConversationTasteGrounding)
			ir.Post("/conversations/{id}/messages", s.handleInternalSendConversationMessage)
			ir.Get("/conversations/{id}/events", s.handleInboxStream)
			ir.Post("/conversations/{id}/messages/{messageID}/task", s.handleInboxMessageTask)
			ir.Post("/conversations/{id}/messages/{messageID}/email", s.handleSendCustomerReplyEmail)
			ir.Post("/conversations/{id}/send-email", s.handleSendConversationEmail)
			ir.Patch("/conversations/{id}", s.handleUpdateConversation)
			ir.Patch("/conversations/{id}/resolution", s.handleConversationResolution)
			ir.Post("/conversations/{id}/requests/{requestID}/cancel", s.handleCancelInboxRequest)
			ir.Post("/conversations/{id}/requests/{requestID}/retry", s.handleRetryInboxRequest)
			ir.Get("/conversations/{id}/requests/{requestID}/steps", s.handleInboxRequestSteps)
		})
	})
}

// registerInboxRoutes mounts conversational inbox, chat messages, canned responses, attachments, and approvals.
func (s *Server) registerInboxRoutes(pr chi.Router) {
	// Conversational Inbox Engine & Thread Management (Sprint 17 S17.2 & S17.3)
	pr.Get("/inbox", s.handleListInboxThreads)
	pr.Post("/inbox", s.handleCreateInboxThread)
	pr.Get("/inbox/{id}", s.handleGetInboxThread)
	pr.Post("/inbox/{id}/messages", s.handleCreateInboxMessage)
	pr.Post("/inbox/{id}/approve", s.handleApproveInboxThread)
	pr.Post("/inbox/{id}/auto-continue/stop", s.handleStopInboxAutoContinue)

	// Direct Messenger Hub (Sprint 18)
	pr.Get("/extensions", s.handleExtensions)
	pr.Put("/extensions/{extensionID}", s.handleUpdateExtension)
	pr.Post("/extensions/{extensionID}/actions/{action}", s.handleExtensionAction)
	pr.Get("/search", s.handleUniversalSearch)
	pr.Get("/contacts/search", s.handleCRMSearch)
	pr.Get("/contacts/{id}/memory", s.handleContactMemory)
	pr.Post("/contacts/{id}/memory", s.handleContactMemory)
	pr.Patch("/contacts/{id}/memory/{memoryID}", s.handleContactMemoryChange)
	pr.Delete("/contacts/{id}/memory/{memoryID}", s.handleContactMemoryChange)
	pr.Get("/contacts", s.handleCRMList)
	pr.Post("/contacts", s.handleCRMCreate)
	pr.Patch("/contacts/{id}", s.handleCRMUpdate)
	pr.Get("/contacts/broadcast/tags", s.handleBroadcastTags)
	pr.Post("/contacts/broadcast/audience", s.handleBroadcastAudience)
	pr.Post("/contacts/broadcast/preview", s.handleBroadcastAudience)
	pr.Post("/contacts/broadcast/send", s.handleBroadcastSend)
	pr.Get("/contacts/broadcast/history", s.handleBroadcastHistory)
	pr.Get("/contacts/broadcast/history/{id}", s.handleBroadcastHistoryDetail)
	pr.Get("/chat/contacts", s.handleInternalListContacts)
	pr.Get("/chat/conversations", s.handleInternalListContacts)
	pr.Get("/inbox/conversations", s.handleInternalListContacts)
	pr.Get("/chat/canned-responses", s.handleListCannedResponses)
	pr.Post("/chat/canned-responses", s.handleCreateCannedResponse)
	pr.Get("/chat/canned-responses/{id}", s.handleGetCannedResponse)
	pr.Put("/chat/canned-responses/{id}", s.handleUpdateCannedResponse)
	pr.Patch("/chat/canned-responses/{id}", s.handleUpdateCannedResponse)
	pr.Delete("/chat/canned-responses/{id}", s.handleDeleteCannedResponse)
	pr.Post("/chat/conversations", s.handleCreateAgentTopic)
	pr.Post("/studio/goals", s.handleStudioGoal)
	pr.Post("/chat/attachments", s.handleUploadConversationAttachment)
	pr.Get("/chat/attachments/{id}", s.handleDownloadConversationAttachment)
	pr.Get("/media", s.handleListMedia)
	pr.Get("/chat/conversations/{id}/messages", s.handleInternalGetConversationMessages)
	pr.Post("/chat/conversations/{id}/receipts", s.handleOwnerChatReceipts)
	pr.Get("/chat/conversations/{id}/grounding", s.handleGetConversationTasteGrounding)
	pr.Post("/chat/conversations/{id}/messages", s.handleInternalSendConversationMessage)
	pr.Get("/chat/conversations/{id}/events", s.handleInboxStream)
	pr.Patch("/chat/conversations/{id}/messages/{messageID}", s.handleUpdateInboxMessage)
	pr.Delete("/chat/conversations/{id}/messages/{messageID}", s.handleDeleteInboxMessage)
	pr.Post("/chat/conversations/{id}/messages/{messageID}/task", s.handleInboxMessageTask)
	pr.Post("/chat/conversations/{id}/messages/{messageID}/email", s.handleSendCustomerReplyEmail)
	pr.Post("/chat/conversations/{id}/messages/{messageID}/secret", s.handleSubmitInboxSecret)
	pr.Post("/chat/conversations/{id}/messages/{messageID}/mcp-input", s.handleSubmitInboxMCPInput)
	pr.Post("/chat/conversations/{id}/messages/{messageID}/mcp-input/open-url", s.handleOpenInboxMCPInputURL)
	pr.Post("/chat/conversations/{id}/send-email", s.handleSendConversationEmail)
	pr.Patch("/chat/conversations/{id}", s.handleUpdateConversation)
	pr.Patch("/chat/conversations/{id}/resolution", s.handleConversationResolution)
	pr.Post("/chat/conversations/{id}/requests/{requestID}/cancel", s.handleCancelInboxRequest)
	pr.Post("/chat/conversations/{id}/requests/{requestID}/retry", s.handleRetryInboxRequest)
	pr.Get("/chat/conversations/{id}/requests/{requestID}/steps", s.handleInboxRequestSteps)
}
