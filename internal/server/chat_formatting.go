package server

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// customerAttachmentBaseURL is the public origin widget visitors should use to
// fetch their own attachments. It follows the configured public app URL, then
// the configured base domain, so no retired host is baked into responses.
func customerAttachmentBaseURL(s *Server) string {
	if value := strings.TrimSpace(os.Getenv("CUAN_PUBLIC_APP_URL")); value != "" {
		return strings.TrimRight(value, "/")
	}
	if s != nil && s.cfg != nil {
		if domain := strings.TrimSpace(s.cfg.BaseDomain); domain != "" && domain != "localhost" && !strings.Contains(domain, "dojo.cc") {
			return "https://" + domain
		}
	}
	return ""
}

// isCustomerRoom returns true if the given room represents a visitor/customer session.
func (s *Server) isCustomerRoom(ctx context.Context, roomID string) bool {
	if roomID == "" {
		return false
	}
	if sess, err := s.crmSession(ctx, roomID); err == nil && sess != nil {
		return true
	}
	if s.projectStudioRepo != nil {
		if rm, err := s.projectStudioRepo.GetRoomByID(ctx, roomID); err == nil && rm != nil {
			if strings.HasPrefix(rm.Topic, "agent:") || strings.HasPrefix(rm.Topic, "agent-topic:") || rm.ID == defaultScrumMasterRoomID || rm.ID == defaultAntigravityRoomID {
				return false
			}
			return true
		}
	}
	return false
}

// extractCustomerReplyDraft parses a ready-to-use customer response draft from agent content.
func extractCustomerReplyDraft(content string) string {
	_, draft := splitCustomerReplyDraft(content)
	return draft
}

var internalDraftLink = regexp.MustCompile(`\[[^\]]*\]\(/(?:tasks|inbox|projects)/[^)]*\)`)

type customerReplyPayload struct {
	Draft string `json:"draft"`
}

func splitCustomerReplyDraft(content string) (string, string) {
	const marker = "```cuan-customer-reply\n"
	if start := strings.Index(content, marker); start >= 0 {
		body := start + len(marker)
		if end := strings.Index(content[body:], "```"); end >= 0 {
			var payload customerReplyPayload
			if strictCoordinatorJSON([]byte(content[body:body+end]), &payload) == nil {
				draft := strings.TrimSpace(internalDraftLink.ReplaceAllString(payload.Draft, ""))
				if draft != "" && len(draft) <= 6000 && !strings.Contains(draft, "```cuan-") {
					return strings.TrimSpace(content[:start] + content[body+end+3:]), draft
				}
			}
		}
		return content, ""
	}
	lower := strings.ToLower(content)
	markers := []string{
		"**draf balasan untuk pengunjung:**",
		"**draft balasan untuk pengunjung:**",
		"**draf balasan pengunjung:**",
		"**draft balasan pengunjung:**",
		"**draf balasan:**",
		"**draft balasan:**",
		"**customer reply draft:**",
		"draf balasan untuk pengunjung:",
		"draft balasan untuk pengunjung:",
		"draf balasan pengunjung:",
		"draft balasan pengunjung:",
		"balasan siap pakai:",
	}
	for _, marker := range markers {
		idx := strings.Index(lower, marker)
		if idx < 0 {
			continue
		}
		start := idx + len(marker)
		lines := strings.SplitAfter(content[start:], "\n")
		consumed := 0
		var draftLines []string
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" && len(draftLines) == 0 {
				consumed += len(line)
				continue
			}
			if trimmed == "" || strings.HasPrefix(trimmed, "**") || strings.HasPrefix(trimmed, "##") || strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "[View work]") || strings.HasPrefix(trimmed, "[Tinjau rincian") {
				break
			}
			clean := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, ">")), "\"")
			clean = strings.TrimSpace(internalDraftLink.ReplaceAllString(clean, ""))
			if clean != "" {
				draftLines = append(draftLines, clean)
			}
			consumed += len(line)
		}
		if len(draftLines) > 0 {
			return strings.TrimSpace(content[:idx] + "\n\n" + content[start+consumed:]), strings.Join(draftLines, "\n")
		}
	}
	return content, ""
}

func (s *Server) getFormattedMessages(ctx context.Context, roomID string, product string, isCustomerOpt ...bool) []ChatMessageDTO {
	messages, _ := s.getFormattedMessagesResult(ctx, roomID, product, isCustomerOpt...)
	return messages
}

func (s *Server) getFormattedMessagesResult(ctx context.Context, roomID, product string, isCustomerOpt ...bool) ([]ChatMessageDTO, error) {
	dtos, _, err := s.getFormattedMessagesResultPaged(ctx, roomID, product, 0, "", isCustomerOpt...)
	return dtos, err
}

func (s *Server) getFormattedMessagesResultPaged(ctx context.Context, roomID, product string, limit int, beforeID string, isCustomerOpt ...bool) ([]ChatMessageDTO, bool, error) {
	if s.projectStudioRepo == nil {
		return []ChatMessageDTO{}, false, nil
	}

	type indexedMsg struct {
		msg   db.ProjectMessage
		dtoID int64
	}
	// File deliveries are hidden from search/preview by wording, but they are
	// native work updates: the client suppresses their bubble via work_update
	// while still needing the DTO (attachments + projection) to show the files.
	// Retain exactly the messages inboxWorkUpdates will project as "files";
	// every other internal review input stays filtered out.
	fileDeliveries := s.inboxFileDeliveryRefs(ctx, roomID)
	fileDeliveryReplyTo := make(map[string]string, len(fileDeliveries))
	for id, ref := range fileDeliveries {
		fileDeliveryReplyTo[id] = ref.SourceMessageID
	}
	isCustomer := false
	if len(isCustomerOpt) > 0 {
		isCustomer = isCustomerOpt[0]
	} else {
		isCustomer = s.isCustomerRoom(ctx, roomID)
	}
	redactCredentials := ctx.Value(customerCredentialProjectionKey{}) == true && s.isCustomerRoom(ctx, roomID)
	var err error
	rawMsgs := []db.ProjectMessage{}
	hasMore := false
	var target []indexedMsg
	pageOptimized := false
	var pageRepository db.ProjectStudioMessagePageRepository
	if limit > 0 && (beforeID == "" || db.IsValidUUID(beforeID)) {
		if repository, ok := s.projectStudioRepo.(db.ProjectStudioMessagePageRepository); ok {
			pageRepository = repository
			messages, visibleBefore, more, err := pageRepository.ListVisibleMessagesByRoomIDPage(ctx, roomID, limit, beforeID, fileDeliveryReplyTo)
			if err != nil {
				return nil, false, err
			}
			rawMsgs = messages
			if redactCredentials {
				rawMsgs = redactCustomerCredentialContext(rawMsgs)
			}
			hasMore = more
			pageOptimized = true
			firstDTOID := visibleBefore - int64(len(messages)) + 1
			target = make([]indexedMsg, len(messages))
			for i, message := range messages {
				target[i] = indexedMsg{msg: message, dtoID: firstDTOID + int64(i)}
			}
		}
	}
	if !pageOptimized {
		rawMsgs, err = s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
		if err != nil {
			return nil, false, err
		}
		if redactCredentials {
			rawMsgs = redactCustomerCredentialContext(rawMsgs)
		}
		filtered := make([]indexedMsg, 0, len(rawMsgs))
		for _, message := range rawMsgs {
			if internalInboxReviewInput(message) || isTransientSystemUpdateNotice(message) {
				ref, isDelivery := fileDeliveries[message.ID]
				if !isDelivery || message.AuthorType != "agent" || !matchesTaskSourceMessage(message.ReplyToID, ref.SourceMessageID) {
					continue
				}
			}
			filtered = append(filtered, indexedMsg{msg: message, dtoID: int64(len(filtered) + 1)})
		}
		if len(filtered) == 0 {
			return []ChatMessageDTO{}, false, nil
		}
		if limit > 0 && len(filtered) > limit {
			if beforeID != "" {
				idx := -1
				for i, item := range filtered {
					if item.msg.ID == beforeID || strconv.FormatInt(item.dtoID, 10) == beforeID {
						idx = i
						break
					}
				}
				if idx > 0 {
					start := idx - limit
					if start < 0 {
						start = 0
					}
					hasMore = start > 0
					target = filtered[start:idx]
				}
			} else {
				hasMore = true
				target = filtered[len(filtered)-limit:]
			}
		} else {
			target = filtered
		}
	}

	if len(target) == 0 {
		return []ChatMessageDTO{}, hasMore, nil
	}
	targetMsgs := make([]db.ProjectMessage, len(target))
	targetMessageIDs := make([]string, len(target))
	for i, item := range target {
		targetMsgs[i] = item.msg
		targetMessageIDs[i] = item.msg.ID
	}
	workUpdates := s.inboxWorkUpdates(ctx, roomID, targetMsgs)

	approved := map[string]bool{}
	deferred := map[string]bool{}
	secretSubmitted := map[string]bool{}
	mcpInputSubmitted := map[string]bool{}
	stateMessages := rawMsgs
	if pageOptimized {
		stateMessages, err = pageRepository.ListInboxMessageStateCandidates(ctx, roomID, targetMessageIDs, `"approval":`)
		if err != nil {
			return nil, false, err
		}
	}
	for _, m := range stateMessages {
		if m.AuthorType == "user" {
			if p := decodeInboxPlanDecision(m.Content); p != nil {
				if p.Action == "defer" {
					deferred[p.MessageID] = true
				} else {
					approved[p.MessageID] = true
				}
			}
		}
		if _, receiptMsgID := splitInboxSecretReceipt(m.Content); receiptMsgID != "" {
			secretSubmitted[receiptMsgID] = true
		}
		if _, receiptMsgID := splitInboxMCPInputReceipt(m.Content); receiptMsgID != "" {
			mcpInputSubmitted[receiptMsgID] = true
		}
	}
	dtos := make([]ChatMessageDTO, 0, len(target))
	emailDeliveries := map[string]*ChatEmailDelivery{}
	if isCustomer {
		emailDeliveries, err = s.chatEmailDeliveries(ctx, roomID)
		if err != nil {
			return nil, false, err
		}
	}
	receipts := map[string]db.MessageReceipt{}
	if store, ok := s.projectStudioRepo.(db.ChatReceiptRepository); ok && isCustomer {
		receipts, err = store.MessageReceipts(ctx, roomID)
		if err != nil {
			return nil, false, err
		}
	}
	var defaultGroundingTastes []GroundingTaste
	for _, item := range target {
		if item.msg.AuthorType == "agent" {
			defaultGroundingTastes = s.activeBrandGroundingTastesForRoom(ctx, roomID)
			break
		}
	}
	for _, item := range target {
		m := item.msg
		senderType := "visitor"
		if isCustomer {
			if m.AuthorID == "operator_user" || m.AuthorName == "You" || m.AuthorName == "Owner" || m.AuthorType == "agent" || m.AuthorType == "system" {
				senderType = "operator"
			}
		} else {
			// In agent/internal rooms there is no external visitor; owner messages
			// must be labeled "operator" rather than "visitor".
			if m.AuthorType == "user" || m.AuthorType == "agent" || m.AuthorType == "system" {
				senderType = "operator"
			}
		}

		regenerateID := ""
		if m.AuthorType == "user" && m.AuthorID == "operator_user" {
			regenerateID = decodeRegenerateReplyID(m.Content)
		}
		mention := ""
		if senderType == "operator" {
			mention = extractMentionHandle(m.Content)
		}
		isInternal := false
		if isCustomer {
			if senderType == "visitor" {
				isInternal = false
			} else {
				isInternal = customerMessageInternal(&m)
			}
		}
		messageContent, attachmentIDs := decodeAttachmentMessage(m.Content)
		replyDraft := ""
		if m.AuthorType == "agent" {
			messageContent, replyDraft = splitCustomerReplyDraft(messageContent)
		}

		var actionCard *AgentActionCard
		content, draft := splitInboxTaskDraft(m.AuthorType, messageContent)
		content, approvalTitle := splitInboxApproval(m.AuthorType, content)
		content, promptChoices := splitInboxPromptChoices(m.AuthorType, content)
		content, secretInput := splitInboxSecretInput(m.AuthorType, content)
		content, mcpInput, _ := splitInboxMCPInput(m.AuthorType, content)
		if secretInput != nil && secretSubmitted[m.ID] {
			secretInput.Submitted = true
		}
		if mcpInput != nil && mcpInputSubmitted[m.ID] {
			mcpInput.Submitted = true
		}
		content, _ = splitInboxSecretReceipt(content)
		var approvalPlan *inboxApprovalPlan
		approvalRequestID := ""
		if m.AuthorType == "agent" {
			approvalPlan = parseInboxApprovalPlan(messageContent)
			if approvalPlan == nil && approvalTitle != "" {
				approvalTitle = ""
				content = cleanStaleContinuationText(content)
			}
			if approvalPlan != nil {
				approvalRequestID = delegationMessageID("approve-plan:" + roomID + ":" + m.ID)
				content = presentContinuationText(content, approvalPlan)
				approvalPlan = presentContinuationPlan(approvalPlan)

				if approvalPlan != nil && approvalPlan.Continuation != nil && !approved[m.ID] {
					dismissed := false
					if s.taskSvc != nil {
						d, err := s.taskSvc.GetTaskDetail(ctx, approvalPlan.Continuation.TaskID)
						if err != nil || d == nil || d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" {
							dismissed = true
						} else if d.LatestAttempt != nil && d.LatestAttempt.ID != approvalPlan.Continuation.AttemptID {
							dismissed = true
						} else if d.Status == task.TaskStatusDoing || (d.LatestAttempt != nil && (d.LatestAttempt.Status == task.AttemptStatusRunning || d.LatestAttempt.Status == task.AttemptStatusQueued)) {
							dismissed = true
						} else if err := s.validateInboxContinuation(ctx, roomID, approvalPlan); err != nil {
							dismissed = true
						}
					}
					if dismissed {
						approvalPlan = nil
						approvalRequestID = ""
						approvalTitle = ""
						content = cleanStaleContinuationText(content)
					}
				}
			}
		}
		var attached []conversationAttachment
		if m.AuthorType == "user" || m.AuthorType == "agent" {
			for _, id := range attachmentIDs {
				// Owner-only APIs share the account context; files remain private.
				a, _, err := loadAttachmentForMessage(ctx, s, roomID, m.ID, id)
				if err != nil {
					a, _, err = loadAttachment("visitor", id)
				}
				if err != nil {
					a, _, err = findAttachmentAcrossOwners(id)
				}
				if err == nil {
					baseURL := customerAttachmentBaseURL(s)
					if isCustomer || strings.Contains(a.URL, "dojo.cc") || a.URL == "" {
						if baseURL != "" {
							a.URL = baseURL + "/api/chat/attachments/" + a.ID
						} else {
							a.URL = "/api/chat/attachments/" + a.ID
						}
					}
					attached = append(attached, a)
				}
			}
		}

		var attURL, attType, attName string
		var attSize int64
		var hasAtt bool
		if len(attached) > 0 {
			attURL = attached[0].URL
			attType = attached[0].Type
			attName = attached[0].Name
			attSize = attached[0].Size
			hasAtt = true
		}

		var groundingTastes []GroundingTaste
		if m.AuthorType == "agent" {
			if recorded, ok := s.GetMessageGrounding(m.ID); ok && len(recorded) > 0 {
				groundingTastes = recorded
			} else {
				groundingTastes = defaultGroundingTastes
			}
		}

		dtos = append(dtos, ChatMessageDTO{
			RegenerateReplyID: regenerateID,
			WorkUpdate:        workUpdates[m.ID],
			MessageReceipt:    receipts[m.ID],
			EmailDelivery:     emailDeliveries[m.ID],
			ID:                item.dtoID, // Monotonic numeric ID for Dojo widget
			UUID:              m.ID,
			ApprovalRequestID: approvalRequestID,
			ApprovalAccepted:  approved[m.ID],
			PlanDeferred:      deferred[m.ID],
			PlanDeferRequestID: func() string {
				if approvalPlan != nil {
					return delegationMessageID("defer-plan:" + roomID + ":" + m.ID)
				}
				return ""
			}(),
			ChatSessionUUID: roomID,
			RoomID:          roomID,
			SenderType:      senderType,
			AuthorType:      m.AuthorType,
			AuthorID:        m.AuthorID,
			AuthorName:      m.AuthorName,
			ActorType:       m.ActorType,
			ActorHandle:     m.ActorHandle,
			SourceTaskID:    m.SourceTaskID,
			Message:         content,
			Content:         content,
			Product:         product,
			AttachmentURL:   attURL,
			AttachmentType:  attType,
			AttachmentName:  attName,
			AttachmentSize:  attSize,
			HasAttachment:   hasAtt,
			ActionCard:      actionCard,
			TaskDraft:       draft,
			IsInternal:      isInternal,
			MentionHandle:   mention,
			ReplyDraft:      replyDraft,
			ApprovalTitle:   approvalTitle,
			ApprovalPlan:    approvalPlan,
			PromptChoices:   promptChoices,
			SecretInput:     secretInput,
			MCPInput:        mcpInput,
			Attachments:     attached,
			CreatedAt:       m.CreatedAt,
			UpdatedAt:       m.UpdatedAt,
			Edited:          m.AuthorType != "agent" && m.AuthorType != "system" && !m.UpdatedAt.IsZero() && m.UpdatedAt.After(m.CreatedAt),
			GroundingTastes: groundingTastes,
		})
	}

	return dtos, hasMore, nil
}

// SMTriageResult holds distilled problem analysis and DoD.
type SMTriageResult struct {
	ProblemTitle string
	WorkerAgent  string
	DoDItems     []db.DoDItem
	Text         string
}

func generateSMTriageResponse(userMessage string) SMTriageResult {
	raw := strings.TrimSpace(userMessage)
	title := raw
	lower := strings.ToLower(raw)
	for _, prefix := range []string{
		"halo scrum master, tolong siapkan sprint backlog untuk ",
		"halo scrum master, tolong buatkan ",
		"halo scrum master, tolong perbaiki ",
		"halo scrum master, ",
		"scrum master, tolong ",
		"tolong siapkan sprint backlog untuk ",
		"tolong buatkan ",
		"tolong perbaiki ",
		"tolong ",
		"buatkan ",
		"perbaiki ",
	} {
		if strings.HasPrefix(lower, prefix) {
			title = strings.TrimSpace(raw[len(prefix):])
			break
		}
	}

	if len(title) > 60 {
		title = title[:57] + "..."
	}
	if title == "" {
		title = raw
		if len(title) > 60 {
			title = title[:57] + "..."
		}
	}

	worker := "antigravity-flash"

	// Dynamic DoD based on user prompt topic
	lowerPrompt := strings.ToLower(raw)
	var dodList []db.DoDItem

	if strings.Contains(lowerPrompt, "bug") || strings.Contains(lowerPrompt, "error") || strings.Contains(lowerPrompt, "perbaiki") || strings.Contains(lowerPrompt, "fix") {
		dodList = []db.DoDItem{
			{Text: "Investigate the root cause and isolate the affected module", Completed: false},
			{Text: "Implement the bug fix in the repository", Completed: false},
			{Text: "Targeted automated tests pass with no regressions", Completed: false},
		}
	} else if strings.Contains(lowerPrompt, "deploy") || strings.Contains(lowerPrompt, "vps") || strings.Contains(lowerPrompt, "rilis") || strings.Contains(lowerPrompt, "release") {
		dodList = []db.DoDItem{
			{Text: "Build the frontend bundle and production binary", Completed: false},
			{Text: "Sync the release to the target server and restart the service", Completed: false},
			{Text: "Public smoke test returns HTTP 200 and live verification passes", Completed: false},
		}
	} else {
		dodList = []db.DoDItem{
			{Text: "Write technical specifications and break down the repository tasks", Completed: false},
			{Text: "Implement the feature using the project architecture", Completed: false},
			{Text: "Targeted automated unit test PASS & audit evidence", Completed: false},
		}
	}

	draftReply := "Halo Kak, terima kasih sudah menghubungi kami. Tim kami sedang menindaklanjuti kendala ini dan segera memperbaikinya. Mohon ditunggu ya! 🙏"
	if strings.Contains(lowerPrompt, "fix") || strings.Contains(lowerPrompt, "perbaiki") || strings.Contains(lowerPrompt, "bug") || strings.Contains(lowerPrompt, "error") {
		draftReply = "Halo Kak, terima kasih laporannya. Tim kami sedang memeriksa dan memperbaiki kendala tersebut. Kami kabari segera setelah selesai ya!"
	}

	respText := fmt.Sprintf(`Here is a proposed plan for your request:

**Problem Statement:**
%s

**Execution plan & definition of done:**
1. %s
2. %s
3. %s

**Draf Balasan untuk Pengunjung:**
> "%s"

**Recommended worker agent:** %s (check quota before starting).
Select **Approve and start task** below to begin execution.`, title, dodList[0].Text, dodList[1].Text, dodList[2].Text, draftReply, worker)

	return SMTriageResult{
		ProblemTitle: title,
		WorkerAgent:  worker,
		DoDItems:     dodList,
		Text:         respText,
	}
}

// Only executing work belongs in the working count.
func inboxTaskIsWorking(status string) bool {
	switch status {
	case "doing", "in_progress", "running":
		return true
	}
	return false
}
